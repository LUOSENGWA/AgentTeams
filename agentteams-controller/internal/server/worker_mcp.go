// The worker MCP registry proxy exposes a read-only view of the MCP
// servers a worker registered ITSELF in its qwenpaw app (the app-level MCP
// store: builtin plugin servers such as teamharness/workerflow, plus
// anything the worker added at runtime). The deployment-level catalog
// (GET /api/v1/mcp-servers) cannot see this half — it merges only the
// shared registry and the worker's spec.mcpServers — so the workbench had
// no way to show "what MCP servers does this worker actually run". The
// controller resolves the worker, enforces the same read boundary as the
// worker channels proxy (W8: 404, never 403, so worker existence cannot be
// probed), and forwards to the worker's own qwenpaw app over loopback.
//
// The response is the upstream JSON array passed through verbatim (no
// re-wrapping): the workbench renders whatever the worker's qwenpaw app
// reports (server key + enabled state, and the fields the app adds in
// future releases — the proxy is version-agnostic, like the channels
// proxy). L1 (admin/manager) is the only reader that sees it raw: every
// other caller (L2 team leaders and humans, L3 worker-scoped humans, and
// the worker's own service account) gets a copy sanitized server-side
// (per-server env/headers dropped, URL userinfo removed) before the
// response is written. Nothing is lost by the mask for the "what is
// declared" question — the declared catalog (spec.mcpServers) is already
// readable verbatim through the existing worker GET — but this endpoint
// exposes the RUNTIME-injected infrastructure credentials (e.g.
// AGENTTEAMS_WORKER_MATRIX_TOKEN, AGENTTEAMS_FS_ACCESS_KEY/SECRET_KEY in
// env), which no reader below L1 may see.
//
// Embedded mode only: the proxy targets the per-worker console app, which
// the Kubernetes deployment model does not expose per worker, so the route
// 503s uniformly there (same rationale as the channels/checkpoint
// proxies).
package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	v1beta1 "github.com/agentscope-ai/AgentTeams/agentteams-controller/api/v1beta1"
	authpkg "github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/auth"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/httputil"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/service"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// workerMCPProxyTimeout bounds each upstream call to the worker's
	// qwenpaw app (same bound as the channels/checkpoint proxies).
	workerMCPProxyTimeout = 5 * time.Second

	// workerMCPBodyCap bounds the proxied response body — the qwenpaw
	// /api/mcp list is a small array of server entries; the cap guards
	// against a misbehaving upstream.
	workerMCPBodyCap = 64 << 10
)

// workerMCPProxy carries the per-deployment state of the worker-level MCP
// registry proxy (the embedded-mode gate, the upstream dial client, and
// the address resolution). Worker/team resolution reuses the
// ResourceHandler's client and namespace, so no state is duplicated.
type workerMCPProxy struct {
	rh              *ResourceHandler
	kubeMode        string
	containerPrefix string
	http            *http.Client
	// workerBaseURL resolves a worker name to its qwenpaw app base URL
	// from the effective prefix and the worker's env. Injectable for tests.
	workerBaseURL func(name string, env map[string]string) string
}

// WorkerMCP returns the read-only handler for
//
//	GET /api/v1/workers/{name}/mcp
//
// which forwards to the worker's own qwenpaw app GET /api/mcp and passes
// the JSON array through verbatim to L1 (admin/manager); every other
// reader's copy is sanitized server-side (see the package doc).
//
// kubeMode and containerPrefix come from the ServerDeps at route
// registration time: the ResourceHandler is mode-agnostic (unlike the
// dedicated worker-proxy handler structs), so the proxy state lives in
// the closure-bound workerMCPProxy instead of new handler fields.
//
// The pipeline mirrors the worker channels proxy: worker-name
// validation, the embedded-mode gate (uniform 503 in kube mode, before
// any worker lookup, so worker existence cannot be probed), worker
// resolution (404 when unknown), the W8 team boundary (404, never 403;
// L3 humans may read exactly their assigned workers), the qwenpaw
// runtime guard (400), the bounded dial, and the bounded body.
func (h *ResourceHandler) WorkerMCP(kubeMode, containerPrefix string) http.HandlerFunc {
	p := &workerMCPProxy{
		rh:              h,
		kubeMode:        kubeMode,
		containerPrefix: containerPrefix,
		http:            &http.Client{Timeout: workerMCPProxyTimeout},
	}
	p.workerBaseURL = p.defaultWorkerBaseURL
	return p.serve
}

// defaultWorkerBaseURL resolves the worker's qwenpaw app base URL via the
// effective container prefix and the system-wins console port — identical
// to the channels/checkpoint proxies, so the dial always targets the port
// the container listens on (a conflicting spec.env value is discarded at
// creation time).
func (p *workerMCPProxy) defaultWorkerBaseURL(name string, env map[string]string) string {
	port := service.EffectiveWorkerConsolePort(env)
	return fmt.Sprintf("http://%s%s:%s", p.containerPrefix, name, port)
}

// serve performs the shared request pipeline for the MCP registry route:
// scope checks, the upstream dial, and the status mapping (see the
// package doc for the contract).
func (p *workerMCPProxy) serve(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == "" || !workerNamePattern.MatchString(name) {
		httputil.WriteError(w, http.StatusBadRequest, "worker name is required and must be a valid DNS label")
		return
	}
	// Kube-mode check runs before any worker lookup: uniform 503 (rather
	// than a per-worker 404 vs 503 split) so worker existence cannot be
	// probed — same discipline as the channels proxy.
	if p.kubeMode != "embedded" {
		httputil.WriteError(w, http.StatusServiceUnavailable, "worker MCP registry requires embedded mode")
		return
	}

	var worker v1beta1.Worker
	if err := p.rh.client.Get(r.Context(), client.ObjectKey{Name: name, Namespace: p.rh.namespace}, &worker); err != nil {
		if apierrors.IsNotFound(err) {
			httputil.WriteError(w, http.StatusNotFound, "worker not found")
			return
		}
		writeK8sError(w, "get worker mcp registry", err)
		return
	}
	// findTeamMember's second return value is the member (worker) name, not
	// the team name — the scope check compares against the Team CR name.
	// Standalone workers (no team) resolve to "" which TeamMatches rejects,
	// hiding them from team-scoped callers as 404 (L3 humans with the
	// worker in their accessibleWorkers are the exception — the read leg
	// below).
	teamObj, _, _, err := findTeamMember(r.Context(), p.rh.client, p.rh.namespace, name)
	if err != nil {
		writeK8sError(w, "get worker mcp registry", err)
		return
	}
	teamName := ""
	if teamObj != nil {
		teamName = teamObj.Name
	}
	if caller := authpkg.CallerFromContext(r.Context()); caller != nil &&
		(caller.Role == authpkg.RoleTeamLeader || caller.Role == authpkg.RoleHuman) {
		allowed := caller.TeamMatches(teamName)
		if !allowed {
			// Read leg: L3 (worker-scoped) humans may read exactly their
			// assigned workers (the channels proxy's read boundary).
			allowed = caller.WorkerReadable(teamName, name)
		}
		if !allowed {
			httputil.WriteError(w, http.StatusNotFound, "worker not found")
			return
		}
	}

	// runtime-aware: the MCP registry is qwenpaw-specific. This runs
	// after the team-scope check above so an out-of-scope caller sees 404
	// (existence hidden) regardless of the worker's runtime.
	if rt := worker.Spec.Runtime; rt != "" && rt != "qwenpaw" {
		httputil.WriteError(w, http.StatusBadRequest, "worker MCP registry is only supported for qwenpaw workers")
		return
	}

	// The container identity is the effective runtime name (spec.workerName
	// when set, the CR name otherwise) — dialing by the CR name would miss
	// the container for imported/renamed workers. The authorization checks
	// above deliberately stay on the original resource/team identity.
	base := p.workerBaseURL(worker.Spec.EffectiveWorkerName(worker.Name), worker.Spec.Env)

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, base+"/api/mcp", nil)
	if err != nil {
		httputil.WriteError(w, http.StatusInternalServerError, "build worker MCP request: "+err.Error())
		return
	}
	resp, err := p.http.Do(req)
	if err != nil {
		// Connection refused (worker stopped), DNS failure, timeout.
		httputil.WriteError(w, http.StatusBadGateway, "worker MCP API unreachable")
		return
	}
	defer resp.Body.Close()

	upstreamBody, err := io.ReadAll(io.LimitReader(resp.Body, workerMCPBodyCap))
	if err != nil {
		httputil.WriteError(w, http.StatusBadGateway, "read worker MCP response: "+err.Error())
		return
	}
	switch resp.StatusCode {
	case http.StatusOK:
		// The upstream JSON array is the contract — except that every
		// reader below L1 (L2 team readers, L3 worker-scoped, and the
		// worker's own SA) gets credentials stripped server-side
		// (frontend-only masking is not a boundary, the raw response is
		// the contract — same discipline as the channels proxy).
		if caller := authpkg.CallerFromContext(r.Context()); caller != nil && !isMCPProxyL1(caller) {
			upstreamBody = sanitizeMCPCredentials(upstreamBody)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(upstreamBody)
	case http.StatusBadRequest, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity:
		// Passed through verbatim: 404 = a QwenPaw build without the
		// route (version gate); 400/409/422 = upstream validation with an
		// actionable detail. The upstream detail is the contract here.
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(upstreamBody)
	default:
		httputil.WriteError(w, http.StatusBadGateway,
			fmt.Sprintf("worker MCP API error (status %d): %s", resp.StatusCode, truncateForMessage(string(upstreamBody))))
	}
}

// isMCPProxyL1 reports whether the caller is a full-access (L1)
// principal for this proxy — the only reader that receives the upstream
// array unsanitized. It is an allowlist (admin/manager), deliberately
// NOT the package-level isL1 in worker_runtime_config.go, whose negation
// form also treats the worker's own service account as L1: a worker SA
// reading its own registry must still be sanitized, because env carries
// the runtime-injected infrastructure credentials.
func isMCPProxyL1(caller *authpkg.CallerIdentity) bool {
	return caller != nil &&
		(caller.Role == authpkg.RoleAdmin || caller.Role == authpkg.RoleManager)
}

// sanitizeMCPCredentials strips the credential-bearing fields from the
// worker's MCP registry (the upstream JSON array of server entries) for
// every reader below L1 (L2 team readers, L3 worker-scoped readers, and
// the worker's own service account): they may read WHICH servers a
// worker runs but not its runtime-injected plaintext credentials, so per
// server the env (tokens / API keys) and headers (auth material) keys
// are deleted and any URL userinfo (scheme://user:pass@host) is reduced
// to scheme://host/... — the same server-side, raw-response boundary as
// the channels proxy's sanitizeChannelCredentials. All other fields
// (key/name/enabled/transport/command/args) pass through untouched.
//
// Residual risk (documented, not covered by this pass): `args` may carry
// literal credentials (e.g. --token=...) and is not scanned — this is a
// field-level strip of the documented credential locations, not a full
// redaction pass.
//
// Fail-closed: a 200 body that is not a valid JSON array is answered
// with an empty array rather than passed through — an unparseable
// upstream response cannot be proven credential-free (the channels
// proxy's analog answers {} for a non-object). A per-entry url that
// url.Parse cannot parse is dropped: it cannot be proven userinfo-free,
// and a URL the client cannot parse is unusable regardless. Non-object
// array entries pass through (they cannot carry the env/headers/url
// object fields).
func sanitizeMCPCredentials(raw []byte) []byte {
	var entries []any
	if err := json.Unmarshal(raw, &entries); err != nil {
		return []byte("[]")
	}
	out := make([]any, 0, len(entries))
	for _, entry := range entries {
		server, ok := entry.(map[string]any)
		if !ok {
			out = append(out, entry)
			continue
		}
		delete(server, "env")
		delete(server, "headers")
		if u, isStr := server["url"].(string); isStr && u != "" {
			parsed, err := url.Parse(u)
			switch {
			case err == nil && parsed.User != nil:
				parsed.User = nil
				server["url"] = parsed.String()
			case err != nil:
				// Unparseable: cannot be proven userinfo-free — drop the
				// field (fail-closed; see the doc comment).
				delete(server, "url")
			}
		}
		out = append(out, server)
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return []byte("[]")
	}
	return encoded
}
