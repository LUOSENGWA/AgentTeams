package taskforge

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"runtime/debug"
	"strings"
	"time"
)

type claimsKey struct{}

func WithClaims(ctx context.Context, c Claims) context.Context {
	return context.WithValue(ctx, claimsKey{}, c)
}

func ClaimsFromContext(ctx context.Context) (Claims, bool) {
	c, ok := ctx.Value(claimsKey{}).(Claims)
	return c, ok
}

type Gateway struct {
	Client *Client
	Health *HealthCache
	Now    func() time.Time
}

func NewGateway(client *Client) *Gateway {
	if client == nil {
		return nil
	}
	return &Gateway{Client: client, Health: &HealthCache{Client: client, TTL: 5 * time.Second}}
}

var resourceID = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$")

var queryWhitelist = map[string]bool{
	"limit": true, "before": true, "after": true, "status": true, "include": true,
	"project_uid": true, "subject_type": true, "subject_id": true,
	"owner_scope": true, "owner_team_id": true, "kind": true, "module": true,
}

func (g *Gateway) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/taskforge/tasks", g.forward("GET", "/internal/v1/tasks"))
	mux.HandleFunc("GET /api/v1/tasks", g.forward("GET", "/internal/v1/tasks"))
	mux.HandleFunc("GET /api/v1/tasks/{id}", g.forward("GET", "/internal/v1/tasks/%s"))
	mux.HandleFunc("POST /api/v1/tasks/{id}/claim", g.forward("POST", "/internal/v1/tasks/%s/claim"))
	mux.HandleFunc("POST /api/v1/tasks/{id}/submit", g.forward("POST", "/internal/v1/tasks/%s/submit"))
	mux.HandleFunc("POST /api/v1/tasks/{id}/accept", g.forward("POST", "/internal/v1/tasks/%s/accept"))
	mux.HandleFunc("POST /api/v1/tasks/{id}/reject", g.forward("POST", "/internal/v1/tasks/%s/reject"))
	mux.HandleFunc("POST /api/v1/tasks/{id}/cancel", g.forward("POST", "/internal/v1/tasks/%s/cancel"))
	mux.HandleFunc("POST /api/v1/tasks/{id}/block", g.forward("POST", "/internal/v1/tasks/%s/block"))
	mux.HandleFunc("POST /api/v1/tasks/{id}/unblock", g.forward("POST", "/internal/v1/tasks/%s/unblock"))
	mux.HandleFunc("POST /api/v1/tasks/{id}/approvals", g.forward("POST", "/internal/v1/tasks/%s/approvals"))
	mux.HandleFunc("POST /api/v1/tasks/{id}/checkpoints", g.forward("POST", "/internal/v1/tasks/%s/checkpoints"))
	mux.HandleFunc("POST /api/v1/tasks/{id}/checklist", g.forward("POST", "/internal/v1/tasks/%s/checklist"))
	mux.HandleFunc("GET /api/v1/tasks/{id}/checklist", g.forward("GET", "/internal/v1/tasks/%s/checklist"))
	mux.HandleFunc("GET /api/v1/tasks/{id}/checkpoints/{cid}", g.checkpoint)
	mux.HandleFunc("POST /api/v1/tasks/{id}/checkpoints/{cid}", g.checkpoint)

	mux.HandleFunc("POST /api/v1/tasks/{id}/renew", g.forward("POST", "/internal/v1/tasks/%s/renew"))
	mux.HandleFunc("POST /api/v1/tasks/{id}/attention", g.forward("POST", "/internal/v1/tasks/%s/attention"))
	mux.HandleFunc("GET /api/v1/tasks/{id}/attention", g.forward("GET", "/internal/v1/tasks/%s/attention"))
	// TH-4 resolve, task-scoped face: the TaskForge task module owns the
	// work.attention_records row when the controller routes tasks through
	// the service (the project-scoped dashboard route above writes the
	// TeamHarness task meta instead).
	mux.HandleFunc("POST /api/v1/tasks/{id}/attention/resolve", g.forward("POST", "/internal/v1/tasks/%s/attention/resolve"))
	mux.HandleFunc("POST /api/v1/tasks/{id}/reviews", g.forward("POST", "/internal/v1/tasks/%s/reviews"))
	mux.HandleFunc("GET /api/v1/tasks/{id}/reviews", g.forward("GET", "/internal/v1/tasks/%s/reviews"))
	mux.HandleFunc("POST /api/v1/tasks/{id}/restore", g.forward("POST", "/internal/v1/tasks/%s/restore"))
	mux.HandleFunc("GET /api/v1/tasks/{id}/timeline", g.forward("GET", "/internal/v1/tasks/%s/timeline"))
	mux.HandleFunc("GET /api/v1/tasks/{id}/checkpoints", g.forward("GET", "/internal/v1/tasks/%s/checkpoints"))
	mux.HandleFunc("GET /api/v1/tasks/{id}/artifacts", g.forward("GET", "/internal/v1/tasks/%s/artifacts"))
	mux.HandleFunc("POST /api/v1/tasks/{id}/progress", g.forward("POST", "/internal/v1/tasks/%s/progress"))
	mux.HandleFunc("POST /api/v1/tasks/{id}/artifacts", g.forward("POST", "/internal/v1/tasks/%s/artifacts"))
	mux.HandleFunc("GET /api/v1/loops", g.forward("GET", "/internal/v1/loops"))
	mux.HandleFunc("GET /api/v1/loops/{name}", g.forward("GET", "/internal/v1/loops/%s"))
	mux.HandleFunc("GET /api/v1/events", g.forward("GET", "/internal/v1/events"))
	mux.HandleFunc("GET /api/v1/approvals", g.forward("GET", "/internal/v1/approvals"))
	mux.HandleFunc("GET /api/v1/approvals/{id}", g.forward("GET", "/internal/v1/approvals/%s"))
	mux.HandleFunc("GET /api/v1/config/providers", g.forward("GET", "/internal/v1/config/providers"))
	mux.HandleFunc("POST /api/v1/config/providers", g.forward("POST", "/internal/v1/config/providers"))
	mux.HandleFunc("GET /api/v1/config/routes", g.forward("GET", "/internal/v1/config/routes"))
	mux.HandleFunc("POST /api/v1/config/routes", g.forward("POST", "/internal/v1/config/routes"))
	mux.HandleFunc("GET /api/v1/config/grants", g.forward("GET", "/internal/v1/config/grants"))
	mux.HandleFunc("POST /api/v1/config/grants", g.forward("POST", "/internal/v1/config/grants"))
	mux.HandleFunc("GET /api/v1/config/mcp-servers", g.forward("GET", "/internal/v1/config/mcp-servers"))
	mux.HandleFunc("POST /api/v1/config/mcp-servers", g.forward("POST", "/internal/v1/config/mcp-servers"))
	mux.HandleFunc("GET /api/v1/config/module-pins", g.forward("GET", "/internal/v1/config/module-pins"))
	mux.HandleFunc("GET /api/v1/config/runtime/surfaces", g.forward("GET", "/internal/v1/config/runtime/surfaces"))
	mux.HandleFunc("POST /api/v1/config/runtime/surfaces", g.forward("POST", "/internal/v1/config/runtime/surfaces"))
	mux.HandleFunc("GET /api/v1/config/runtime/defaults", g.forward("GET", "/internal/v1/config/runtime/defaults"))
	mux.HandleFunc("POST /api/v1/config/runtime/defaults", g.forward("POST", "/internal/v1/config/runtime/defaults"))
	mux.HandleFunc("GET /api/v1/config/policies", g.forward("GET", "/internal/v1/config/policies"))
	mux.HandleFunc("POST /api/v1/config/policies", g.forward("POST", "/internal/v1/config/policies"))
	mux.HandleFunc("GET /api/v1/config/channels", g.forward("GET", "/internal/v1/config/channels"))
	mux.HandleFunc("POST /api/v1/config/channels", g.forward("POST", "/internal/v1/config/channels"))
	mux.HandleFunc("GET /api/v1/config/features", g.forward("GET", "/internal/v1/config/features"))
	mux.HandleFunc("POST /api/v1/config/features", g.forward("POST", "/internal/v1/config/features"))
	mux.HandleFunc("GET /api/v1/operations", g.forward("GET", "/internal/v1/operations"))
	mux.HandleFunc("POST /api/v1/approvals/{id}", g.decideApproval)
	// T4b cutover routes: registered here so the double-mux path can reach
	// the task module; the outer router only exposes them when the cutover
	// flag is on.
	mux.HandleFunc("GET /api/v1/projects", g.forward("GET", "/internal/v1/projects"))
	mux.HandleFunc("POST /api/v1/projects", g.forward("POST", "/internal/v1/projects"))
	mux.HandleFunc("GET /api/v1/projects/{id}", g.forward("GET", "/internal/v1/projects/%s"))
	mux.HandleFunc("GET /api/v1/projects/{id}/acl", g.forward("GET", "/internal/v1/projects/%s/acl"))
	mux.HandleFunc("PUT /api/v1/projects/{id}/acl", g.forward("PUT", "/internal/v1/projects/%s/acl"))
	mux.HandleFunc("POST /api/v1/projects/{id}/pause", g.forward("POST", "/internal/v1/projects/%s/pause"))
	mux.HandleFunc("POST /api/v1/projects/{id}/resume", g.forward("POST", "/internal/v1/projects/%s/resume"))
	mux.HandleFunc("POST /api/v1/projects/{id}/complete", g.forward("POST", "/internal/v1/projects/%s/complete"))
	mux.HandleFunc("POST /api/v1/projects/{id}/replan", g.forward("POST", "/internal/v1/projects/%s/replan"))
	mux.HandleFunc("POST /api/v1/projects/{id}/cancel", g.forward("POST", "/internal/v1/projects/%s/cancel"))
	// D7 (S4): project meta commit (If-Match CAS at the service).
	mux.HandleFunc("PUT /api/v1/projects/{id}/meta", g.forward("PUT", "/internal/v1/projects/%s/meta"))
	// D4 (S4 a): task meta commit — the task-side mirror of the project
	// meta forward above. If-Match passes through verbatim (decimal row
	// version or document ETag; the service's dual-mode CAS resolves it).
	// Without this route the external PUT /tasks/{id}/meta has no
	// service-forward branch on the cutover stack (BUG-②: every write
	// 404'd for service-first tasks).
	mux.HandleFunc("PUT /api/v1/tasks/{id}/meta", g.forward("PUT", "/internal/v1/tasks/%s/meta"))
	mux.HandleFunc("POST /api/v1/tasks", g.forward("POST", "/internal/v1/tasks"))
	mux.HandleFunc("POST /api/v1/tasks/{id}/prepare", g.forward("POST", "/internal/v1/tasks/%s/prepare"))
	mux.HandleFunc("POST /api/v1/tasks/{id}/assign", g.forward("POST", "/internal/v1/tasks/%s/assign"))
	mux.HandleFunc("POST /api/v1/tasks/{id}/start", g.forward("POST", "/internal/v1/tasks/%s/start"))
	mux.HandleFunc("POST /api/v1/tasks/{id}/reassign", g.forward("POST", "/internal/v1/tasks/%s/reassign"))
	// B26: workflow/workstream surface (89-op catalog parity). The service
	// enforces the project ACL and team partition end to end; the controller
	// gate stays team-level.
	mux.HandleFunc("GET /api/v1/workflows/{id}", g.forward("GET", "/internal/v1/workflows/%s"))
	mux.HandleFunc("GET /api/v1/workflows/{id}/events", g.forward("GET", "/internal/v1/workflows/%s/events"))
	mux.HandleFunc("GET /api/v1/workflows/{id}/workstreams", g.forward("GET", "/internal/v1/workflows/%s/workstreams"))
	mux.HandleFunc("GET /api/v1/workflows/{id}/workstreams/{name}", g.workstreamGet)
	mux.HandleFunc("GET /api/v1/workstreams/{id}/{name}/events", g.workstreamEvents)
	mux.HandleFunc("GET /api/v1/workflows/{id}/approvals", g.forward("GET", "/internal/v1/workflows/%s/approvals"))
	mux.HandleFunc("POST /api/v1/workflows/{id}/approvals", g.forward("POST", "/internal/v1/workflows/%s/approvals"))
	mux.HandleFunc("GET /api/v1/workflows/{id}/checkpoints", g.forward("GET", "/internal/v1/workflows/%s/checkpoints"))
	mux.HandleFunc("POST /api/v1/workflows/{id}/checkpoints", g.forward("POST", "/internal/v1/workflows/%s/checkpoints"))
	mux.HandleFunc("POST /api/v1/workflows/{id}/sync", g.forward("POST", "/internal/v1/workflows/%s/sync"))
	mux.HandleFunc("POST /api/v1/workflows/{id}/instantiate", g.forward("POST", "/internal/v1/workflows/%s/instantiate"))
	mux.HandleFunc("POST /api/v1/workflows/{id}/upgrade-template", g.forward("POST", "/internal/v1/workflows/%s/upgrade-template"))
	mux.HandleFunc("GET /api/v1/workflows/templates", g.forward("GET", "/internal/v1/workflows/templates"))
	mux.HandleFunc("POST /api/v1/workflows/templates", g.forward("POST", "/internal/v1/workflows/templates"))
	mux.HandleFunc("GET /api/v1/workflows/templates/{id}/versions/{name}", g.templateVersion)
	mux.HandleFunc("POST /api/v1/workflows/templates/{id}/publish", g.forward("POST", "/internal/v1/workflows/templates/%s/publish"))
	// B26: loop write surface + occurrences (B25 CreateLoop parity).
	mux.HandleFunc("POST /api/v1/loops", g.forward("POST", "/internal/v1/loops"))
	mux.HandleFunc("POST /api/v1/loops/{name}/pause", g.forward("POST", "/internal/v1/loops/%s/pause"))
	mux.HandleFunc("POST /api/v1/loops/{name}/resume", g.forward("POST", "/internal/v1/loops/%s/resume"))
	mux.HandleFunc("POST /api/v1/loops/{name}/trigger", g.forward("POST", "/internal/v1/loops/%s/trigger"))
	mux.HandleFunc("GET /api/v1/loops/{name}/occurrences", g.forward("GET", "/internal/v1/loops/%s/occurrences"))
	mux.HandleFunc("POST /api/v1/loops/{name}/occurrences/{oid}/status", g.loopOccurrenceStatus)
	mux.HandleFunc("GET /api/v1/loops/{name}/iterations", g.forward("GET", "/internal/v1/loops/%s/iterations"))
	mux.HandleFunc("GET /api/v1/occurrences/{oid}", g.forward("GET", "/internal/v1/occurrences/%s"))
	// B26: event publish + legacy import surface.
	mux.HandleFunc("POST /api/v1/events", g.forward("POST", "/internal/v1/events"))
	mux.HandleFunc("POST /api/v1/imports/legacy", g.forward("POST", "/internal/v1/imports/legacy"))
	mux.HandleFunc("GET /api/v1/imports", g.forward("GET", "/internal/v1/imports"))
	mux.HandleFunc("GET /api/v1/imports/{id}", g.forward("GET", "/internal/v1/imports/%s"))
	mux.HandleFunc("POST /api/v1/imports/{id}/rollback", g.forward("POST", "/internal/v1/imports/%s/rollback"))
	mux.HandleFunc("GET /api/v1/imports/{id}/conflicts", g.forward("GET", "/internal/v1/imports/%s/conflicts"))
	// B26: review-gate surface + reopen (W2/W3 parity).
	mux.HandleFunc("PUT /api/v1/tasks/{id}/review-gate", g.forward("PUT", "/internal/v1/tasks/%s/review-gate"))
	mux.HandleFunc("POST /api/v1/tasks/{id}/review-gate/start", g.forward("POST", "/internal/v1/tasks/%s/review-gate/start"))
	mux.HandleFunc("POST /api/v1/tasks/{id}/review-gate/votes", g.forward("POST", "/internal/v1/tasks/%s/review-gate/votes"))
	mux.HandleFunc("POST /api/v1/tasks/{id}/review-gate/decide", g.forward("POST", "/internal/v1/tasks/%s/review-gate/decide"))
	mux.HandleFunc("GET /api/v1/tasks/{id}/review-gate", g.forward("GET", "/internal/v1/tasks/%s/review-gate"))
	mux.HandleFunc("POST /api/v1/tasks/{id}/reopen", g.forward("POST", "/internal/v1/tasks/%s/reopen"))
	// B27: MFGraph read surface (artifacts: project tree / file list / file
	// content). The path remainder is the MFGraph backend API path (opaque);
	// the service-side module proxy applies the MFGraph authz end to end.
	// B28: module event history (artifacts discovery; exact path beats the
	// {rest...} wildcard in Go mux ranking).
	mux.HandleFunc("GET /api/v1/mfgraph/events", g.mfgraphEvents)
	mux.HandleFunc("GET /api/v1/mfgraph/{rest...}", g.mfgraph)
	mux.HandleFunc("GET /api/v1/runner-modules/taskforge/status", g.status)
	mux.HandleFunc("POST /api/v1/runner-modules/taskforge/update", g.forward("POST", "/internal/v1/self/update"))
	mux.HandleFunc("GET /api/v1/runner-modules/{name}/modules", g.runnerModules)
	mux.HandleFunc("POST /api/v1/runner-modules/{name}/rollback", g.forward("POST", "/internal/v1/self/rollback"))
	return mux
}

func (g *Gateway) decideApproval(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !strings.HasSuffix(id, ":decide") {
		writeGatewayError(w, http.StatusNotFound, "not_found", "use /api/v1/approvals/{id}:decide")
		return
	}
	id = strings.TrimSuffix(id, ":decide")
	if !resourceID.MatchString(id) {
		writeGatewayError(w, http.StatusBadRequest, "invalid_resource_id", "invalid approval id")
		return
	}
	g.proxy(w, r, "POST", "/internal/v1/approvals/"+id+":decide")
}

// checkpoint forwards task checkpoint create/list/get and restore. The
// external restore spelling is /checkpoints/{cid}:restore (21 contract); the
// suffix is stripped before calling the task module.
func (g *Gateway) checkpoint(w http.ResponseWriter, r *http.Request) {
	id, cid := r.PathValue("id"), r.PathValue("cid")
	cid = strings.TrimSuffix(cid, ":restore")
	if !resourceID.MatchString(id) || !resourceID.MatchString(cid) {
		writeGatewayError(w, http.StatusBadRequest, "invalid_resource_id", "invalid checkpoint id")
		return
	}
	g.proxy(w, r, r.Method, "/internal/v1/tasks/"+id+"/checkpoints/"+cid)
}

// workstreamGet forwards the team-scoped workstream read (workflow uid +
// team). Dedicated handler because the path carries two wildcards in
// forward's id-then-name collection order.
func (g *Gateway) workstreamGet(w http.ResponseWriter, r *http.Request) {
	id, name := r.PathValue("id"), r.PathValue("name")
	if !resourceID.MatchString(id) || !resourceID.MatchString(name) {
		writeGatewayError(w, http.StatusBadRequest, "invalid_resource_id", "invalid workflow id or team")
		return
	}
	g.proxy(w, r, r.Method, "/internal/v1/workflows/"+id+"/workstreams/"+name)
}

// workstreamEvents forwards the B25 workstream event timeline (top-level
// literal route; see the service-side ServeMux conflict note).
func (g *Gateway) workstreamEvents(w http.ResponseWriter, r *http.Request) {
	id, name := r.PathValue("id"), r.PathValue("name")
	if !resourceID.MatchString(id) || !resourceID.MatchString(name) {
		writeGatewayError(w, http.StatusBadRequest, "invalid_resource_id", "invalid workflow id or team")
		return
	}
	g.proxy(w, r, r.Method, "/internal/v1/workstreams/"+id+"/"+name+"/events")
}

// templateVersion forwards the template version read (template id + version).
func (g *Gateway) templateVersion(w http.ResponseWriter, r *http.Request) {
	id, name := r.PathValue("id"), r.PathValue("name")
	if !resourceID.MatchString(id) || !resourceID.MatchString(name) {
		writeGatewayError(w, http.StatusBadRequest, "invalid_resource_id", "invalid template id or version")
		return
	}
	g.proxy(w, r, r.Method, "/internal/v1/workflows/templates/"+id+"/versions/"+name)
}

// loopOccurrenceStatus forwards the occurrence status update. The loop name
// precedes the occurrence id in the path, which breaks forward's fixed
// id-then-name order, hence the dedicated handler.
// mfgraph forwards the MFGraph read surface (artifacts: project tree,
// file list, file content) to the service module proxy. The path
// remainder is the MFGraph backend API path and is opaque to the
// controller; the service-side module proxy applies the MFGraph authz
// end to end, so the controller gate stays team-level project read
// (outer reg) — same shape as the B26 workflow surface.
func (g *Gateway) mfgraph(w http.ResponseWriter, r *http.Request) {
	rest := r.PathValue("rest")
	claims, ok := ClaimsFromContext(r.Context())
	if !ok {
		writeGatewayError(w, http.StatusUnauthorized, "unauthenticated", "missing caller claims")
		return
	}
	// The MFGraph module is project-scoped: every request must carry the
	// project context (X-Atf-Project, set from the claim by the client).
	// The artifacts surface addresses the project in the path
	// (projects/{uid}/tree), so when the caller did not pass an explicit
	// context (?project_uid / X-Atf-Project), derive it from the first path
	// segment. Non-project paths (workspaces/…, snapshots/…) require the
	// caller to pass the context explicitly.
	if claims.ProjectUID == "" {
		segments := strings.Split(rest, "/")
		if len(segments) >= 2 && segments[0] == "projects" && segments[1] != "" {
			claims.ProjectUID = segments[1]
			r = r.WithContext(WithClaims(r.Context(), claims))
		}
	}
	// Module mode (M1.0a): business routes mount directly under the
	// /internal/v1/mfgraph prefix (the prefix replaces the standalone
	// /api/v1 prefix — MFGraph 对接备忘 §1.5 / 05-API 回补 W8), so no
	// /api/v1 sub-path is added.
	internalPath := "/internal/v1/mfgraph"
	if rest != "" {
		internalPath += "/" + rest
	}
	// Module-specific query parameters (file tree / file content / diff /
	// pagination) that the shared taskforge whitelist does not cover.
	extra := url.Values{}
	for _, k := range []string{"path", "base", "cursor"} {
		if v := r.URL.Query()[k]; len(v) > 0 {
			extra[k] = v
		}
	}
	g.proxyWithQuery(w, r, http.MethodGet, internalPath, extra)
}

// mfgraphEvents forwards the MFGraph module event history (B28) — the
// artifacts discovery surface. The module has no list endpoints, so the
// workbench reconstructs a project's workspaces + head snapshots from the
// module's outbox events. The service-side handler scopes the query to the
// caller's verified project claim; the limit/before pagination parameters
// are already in the shared taskforge query whitelist.
func (g *Gateway) mfgraphEvents(w http.ResponseWriter, r *http.Request) {
	claims, ok := ClaimsFromContext(r.Context())
	if !ok {
		writeGatewayError(w, http.StatusUnauthorized, "unauthenticated", "missing caller claims")
		return
	}
	if claims.ProjectUID == "" {
		writeGatewayError(w, http.StatusBadRequest, "invalid_request", "project context required (?project_uid)")
		return
	}
	g.proxy(w, r, http.MethodGet, "/internal/v1/modules/mfgraph/events")
}

func (g *Gateway) loopOccurrenceStatus(w http.ResponseWriter, r *http.Request) {
	name, oid := r.PathValue("name"), r.PathValue("oid")
	if !resourceID.MatchString(name) || !resourceID.MatchString(oid) {
		writeGatewayError(w, http.StatusBadRequest, "invalid_resource_id", "invalid loop name or occurrence id")
		return
	}
	g.proxy(w, r, r.Method, "/internal/v1/loops/"+name+"/occurrences/"+oid+"/status")
}

func (g *Gateway) forward(method, pattern string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		args := make([]any, 0, 2)
		if !strings.Contains(pattern, "%s") {
			// Path values are not part of the internal path (e.g. the
			// runner-module rollback body carries the module id); still
			// validate them when present.
			if name := r.PathValue("name"); name != "" && !resourceID.MatchString(name) {
				writeGatewayError(w, http.StatusBadRequest, "invalid_resource_id", "invalid resource name")
				return
			}
			g.proxy(w, r, method, pattern)
			return
		}
		if id := r.PathValue("id"); id != "" {
			if !resourceID.MatchString(id) {
				writeGatewayError(w, http.StatusBadRequest, "invalid_resource_id", "invalid resource id")
				return
			}
			args = append(args, id)
		}
		if name := r.PathValue("name"); name != "" {
			if !resourceID.MatchString(name) {
				writeGatewayError(w, http.StatusBadRequest, "invalid_resource_id", "invalid resource name")
				return
			}
			args = append(args, name)
		}
		g.proxy(w, r, method, fmt.Sprintf(pattern, args...))
	}
}

// runnerModules forwards the module version list for the runner module
// named in the path (the service expects ?module=<id>).
func (g *Gateway) runnerModules(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !resourceID.MatchString(name) {
		writeGatewayError(w, http.StatusBadRequest, "invalid_resource_id", "invalid resource name")
		return
	}
	g.proxyWithQuery(w, r, http.MethodGet, "/internal/v1/self/modules", url.Values{"module": {name}})
}

func (g *Gateway) proxy(w http.ResponseWriter, r *http.Request, method, internalPath string) {
	g.proxyWithQuery(w, r, method, internalPath, nil)
}

func (g *Gateway) proxyWithQuery(w http.ResponseWriter, r *http.Request, method, internalPath string, extra url.Values) {
	claims, ok := ClaimsFromContext(r.Context())
	if !ok {
		writeGatewayError(w, http.StatusUnauthorized, "unauthenticated", "missing caller claims")
		return
	}
	if g.Healthy(r.Context(), claims) != nil {
		w.Header().Set("Retry-After", "5")
		writeGatewayError(w, http.StatusServiceUnavailable, "taskforge_unavailable", "task system unavailable")
		return
	}
	query := url.Values{}
	for k, values := range r.URL.Query() {
		if queryWhitelist[k] {
			query[k] = values
		}
	}
	for k, values := range extra {
		query[k] = values
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20+1))
	if err != nil || len(body) > 1<<20 {
		writeGatewayError(w, http.StatusRequestEntityTooLarge, "request_too_large", "request body exceeds 1 MiB")
		return
	}
	headers := http.Header{}
	for _, k := range []string{"Idempotency-Key", "If-Match"} {
		if v := r.Header.Get(k); v != "" {
			headers.Set(k, v)
		}
	}
	resp, err := g.Client.DoWithHeaders(r.Context(), claims, method, internalPath, query, body, headers)
	if err != nil {
		w.Header().Set("Retry-After", "5")
		writeGatewayError(w, http.StatusServiceUnavailable, "taskforge_unavailable", "task system unavailable")
		return
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20+1))
	if err != nil || len(raw) > 8<<20 {
		writeGatewayError(w, http.StatusBadGateway, "taskforge_response_too_large", "task system response too large")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	for k, values := range resp.Header {
		if skipForwardHeader(k) {
			continue
		}
		for _, v := range values {
			w.Header().Add(k, v)
		}
	}
	if resp.StatusCode >= 400 && !json.Valid(raw) {
		writeGatewayError(w, http.StatusBadGateway, "taskforge_bad_gateway", "task system returned an invalid error")
		return
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(raw)
}

func (g *Gateway) Healthy(ctx context.Context, claims Claims) error {
	if g.Health == nil {
		return fmt.Errorf("taskforge: health cache is not configured")
	}
	healthClaims := Claims{ActorType: ActorSystem, ActorID: "controller", IssuedAt: g.now().Unix()}
	status, err := g.Health.Check(ctx, healthClaims)
	if err != nil {
		return err
	}
	if status.Status != "ok" {
		return fmt.Errorf("taskforge: unhealthy")
	}
	return nil
}

func (g *Gateway) status(w http.ResponseWriter, r *http.Request) {
	healthy := g.Healthy(r.Context(), Claims{}) == nil
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"enabled": true, "healthy": healthy, "version": gatewayVersion(), "protocol": "v1",
		"checked_at": g.now().UTC().Format(time.RFC3339),
	})
}

// gatewayVersion reports the controller build version, or "devel" for an
// unversioned build (go run / test binaries).
func gatewayVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		if v := info.Main.Version; v != "" && v != "(devel)" {
			return v
		}
	}
	return "devel"
}

func (g *Gateway) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

// skipForwardHeader reports whether an upstream response header must not be
// copied to the caller-facing response. Besides the hop-by-hop headers it also
// drops headers that would otherwise apply to the controller origin (cookies,
// redirects, caching, framing and CORS policies): the gateway is a fixed-path
// API surface, not a transparent proxy.
func skipForwardHeader(k string) bool {
	k = http.CanonicalHeaderKey(k)
	// Keys are compared after Go's canonicalisation ("Www-Authenticate",
	// "P3p", "Te"), which is the form net/http stores them in.
	switch k {
	case "Connection", "Keep-Alive", "Transfer-Encoding", "Upgrade", "Trailer", "Te",
		"Content-Length", "Set-Cookie", "Location", "P3p", "Www-Authenticate", "Cache-Control",
		"Content-Security-Policy", "X-Frame-Options":
		return true
	}
	return strings.HasPrefix(k, "Proxy-") || strings.HasPrefix(k, "Access-Control-") ||
		strings.HasPrefix(k, "Cross-Origin-")
}

func writeGatewayError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": message}})
}
