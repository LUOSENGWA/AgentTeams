// The worker plugin registry proxy exposes a read-only view of the plugins
// installed in a worker's qwenpaw app (the app-level plugin store: builtin
// plugin servers such as teamharness/workerflow, plus anything the worker
// added at runtime). The deployment-level views (the worker CR, the skill
// catalog) cannot see this half — the workbench has no way to show "which
// plugins does this worker actually have installed, at what version". The
// controller resolves the worker, enforces the same read boundary as the
// worker channels proxy (W8: 404, never 403, so worker existence cannot be
// probed), and forwards to the worker's own qwenpaw app over loopback.
//
// The response is the upstream JSON array passed through verbatim (no
// re-wrapping): the workbench renders whatever the worker's qwenpaw app
// reports (id / name / version / enabled / loaded / plugin_type /
// frontend_entry, and the fields the app adds in future releases — the
// proxy is version-agnostic, like the channels proxy).
//
// No sanitization is required here, unlike the worker MCP registry proxy:
// the plugin list carries metadata only (identities, versions, enablement
// state) — no credentials, no runtime-injected secrets, no URL userinfo —
// so every scoped reader (L1 admin/manager, L2 team leader/human, L3
// worker-scoped human, and the worker's own service account) receives the
// same verbatim array.
//
// Embedded mode only: the proxy targets the per-worker console app, which
// the Kubernetes deployment model does not expose per worker, so the route
// 503s uniformly there (same rationale as the channels/checkpoint
// proxies).
package server

import (
	"fmt"
	"io"
	"net/http"
	"time"

	v1beta1 "github.com/agentscope-ai/AgentTeams/agentteams-controller/api/v1beta1"
	authpkg "github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/auth"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/httputil"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/service"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	// workerPluginsProxyTimeout bounds each upstream call to the worker's
	// qwenpaw app (same bound as the channels/checkpoint proxies).
	workerPluginsProxyTimeout = 5 * time.Second

	// workerPluginsBodyCap bounds the proxied response body — the qwenpaw
	// /api/plugins list is a small array of plugin entries; the cap guards
	// against a misbehaving upstream.
	workerPluginsBodyCap = 64 << 10
)

// workerPluginsProxy carries the per-deployment state of the worker-level
// plugin registry proxy (the embedded-mode gate, the upstream dial client,
// and the address resolution). Worker/team resolution reuses the
// ResourceHandler's client and namespace, so no state is duplicated.
type workerPluginsProxy struct {
	rh              *ResourceHandler
	kubeMode        string
	containerPrefix string
	http            *http.Client
	// workerBaseURL resolves a worker name to its qwenpaw app base URL
	// from the effective prefix and the worker's env. Injectable for tests.
	workerBaseURL func(name string, env map[string]string) string
}

// WorkerPlugins returns the read-only handler for
//
//	GET /api/v1/workers/{name}/plugins
//
// which forwards to the worker's own qwenpaw app GET /api/plugins and
// passes the installed-plugin JSON array through verbatim to every scoped
// reader (the list carries metadata only — no credentials — so unlike the
// MCP registry proxy there is no L1-only raw leg).
//
// kubeMode and containerPrefix come from the ServerDeps at route
// registration time: the ResourceHandler is mode-agnostic (unlike the
// dedicated worker-proxy handler structs), so the proxy state lives in
// the closure-bound workerPluginsProxy instead of new handler fields.
//
// The pipeline mirrors the worker channels proxy: worker-name
// validation, the embedded-mode gate (uniform 503 in kube mode, before
// any worker lookup, so worker existence cannot be probed), worker
// resolution (404 when unknown), the W8 team boundary (404, never 403;
// L3 humans may read exactly their assigned workers), the qwenpaw
// runtime guard (400), the bounded dial, and the bounded body.
func (h *ResourceHandler) WorkerPlugins(kubeMode, containerPrefix string) http.HandlerFunc {
	p := &workerPluginsProxy{
		rh:              h,
		kubeMode:        kubeMode,
		containerPrefix: containerPrefix,
		http:            &http.Client{Timeout: workerPluginsProxyTimeout},
	}
	p.workerBaseURL = p.defaultWorkerBaseURL
	return p.serve
}

// defaultWorkerBaseURL resolves the worker's qwenpaw app base URL via the
// effective container prefix and the system-wins console port — identical
// to the channels/checkpoint proxies, so the dial always targets the port
// the container listens on (a conflicting spec.env value is discarded at
// creation time).
func (p *workerPluginsProxy) defaultWorkerBaseURL(name string, env map[string]string) string {
	port := service.EffectiveWorkerConsolePort(env)
	return fmt.Sprintf("http://%s%s:%s", p.containerPrefix, name, port)
}

// serve performs the shared request pipeline for the plugin registry
// route: scope checks, the upstream dial, and the status mapping (see the
// package doc for the contract).
func (p *workerPluginsProxy) serve(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == "" || !workerNamePattern.MatchString(name) {
		httputil.WriteError(w, http.StatusBadRequest, "worker name is required and must be a valid DNS label")
		return
	}
	// Kube-mode check runs before any worker lookup: uniform 503 (rather
	// than a per-worker 404 vs 503 split) so worker existence cannot be
	// probed — same discipline as the channels proxy.
	if p.kubeMode != "embedded" {
		httputil.WriteError(w, http.StatusServiceUnavailable, "worker plugin registry requires embedded mode")
		return
	}

	var worker v1beta1.Worker
	if err := p.rh.client.Get(r.Context(), client.ObjectKey{Name: name, Namespace: p.rh.namespace}, &worker); err != nil {
		if apierrors.IsNotFound(err) {
			httputil.WriteError(w, http.StatusNotFound, "worker not found")
			return
		}
		writeK8sError(w, "get worker plugins", err)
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
		writeK8sError(w, "get worker plugins", err)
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

	// runtime-aware: the plugin registry is qwenpaw-specific. This runs
	// after the team-scope check above so an out-of-scope caller sees 404
	// (existence hidden) regardless of the worker's runtime.
	if rt := worker.Spec.Runtime; rt != "" && rt != "qwenpaw" {
		httputil.WriteError(w, http.StatusBadRequest, "worker plugin registry is only supported for qwenpaw workers")
		return
	}

	// The container identity is the effective runtime name (spec.workerName
	// when set, the CR name otherwise) — dialing by the CR name would miss
	// the container for imported/renamed workers. The authorization checks
	// above deliberately stay on the original resource/team identity.
	base := p.workerBaseURL(worker.Spec.EffectiveWorkerName(worker.Name), worker.Spec.Env)

	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, base+"/api/plugins", nil)
	if err != nil {
		httputil.WriteError(w, http.StatusInternalServerError, "build worker plugins request: "+err.Error())
		return
	}
	resp, err := p.http.Do(req)
	if err != nil {
		// Connection refused (worker stopped), DNS failure, timeout.
		httputil.WriteError(w, http.StatusBadGateway, "worker plugins API unreachable")
		return
	}
	defer resp.Body.Close()

	upstreamBody, err := io.ReadAll(io.LimitReader(resp.Body, workerPluginsBodyCap))
	if err != nil {
		httputil.WriteError(w, http.StatusBadGateway, "read worker plugins response: "+err.Error())
		return
	}
	switch resp.StatusCode {
	case http.StatusOK:
		// The upstream JSON array is the contract — metadata only
		// (id/name/version/enabled/loaded/plugin_type/frontend_entry), no
		// credentials, so it passes through verbatim to every scoped
		// reader. (Contrast: the worker MCP registry proxy strips
		// runtime-injected credentials for every reader below L1 — this
		// list cannot carry them, so no sanitization leg exists here.)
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
			fmt.Sprintf("worker plugins API error (status %d): %s", resp.StatusCode, truncateForMessage(string(upstreamBody))))
	}
}
