package server

import (
	"net/http"

	authpkg "github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/auth"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/taskforge"
)

// withTaskForgeClaims injects signed taskforge claims derived from the
// authenticated caller (taskForgeClaims, project_files_handler.go) before
// the gateway forwards to the service. An unauthenticated caller never
// reaches the gateway: RequireAuthz has already run, so a nil caller here
// is a defensive 401, matching the pre-restack registration layer.
func withTaskForgeClaims(next http.Handler, audience string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		caller := authpkg.CallerFromContext(r.Context())
		if caller == nil {
			http.Error(w, "invalid or missing bearer token", http.StatusUnauthorized)
			return
		}
		ctx := taskforge.WithClaims(r.Context(), taskForgeClaims(caller, r, audience))
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// registerTaskForgeTemplateRoutes mounts the T-59 workflow-template routes
// on the TaskForge gateway. The full pre-restack registerTaskForgeGateway
// also owned the project/task/memory/config families, but those patterns
// are owned by legacy handlers in http.go on this stack (registering both
// would panic the mux) and its ExternalAgent guards have no upstream
// counterpart. The template family has no legacy owner, so it is restored
// here alone: every pattern below is served by taskforge.Gateway.Handler()
// (gateway.go) and forwarded to /internal/v1/workflows/templates/* or
// /internal/v1/templates/* on the service. Nil gateway = no registration.
//
// The per-human project-org document (GET/PUT /api/v1/project-org,
// gateway.go -> service /internal/v1/project-org) also has no legacy
// owner, so it is registered here too: without it the workbench falls
// back to localStorage-only groups ("saved on this device only").
func registerTaskForgeTemplateRoutes(mux *http.ServeMux, mw *authpkg.Middleware, gw *taskforge.Gateway, claimsAudience string) {
	if gw == nil || mw == nil {
		return
	}
	h := withTaskForgeClaims(gw.Handler(), claimsAudience)
	id := func(r *http.Request) string { return r.PathValue("id") }
	reg := func(pattern string, action authpkg.Action) {
		mux.Handle(pattern, mw.RequireAuthz(action, "project", id)(h))
	}
	// No {id} path segment: nil name extractor (empty ResourceTeam
	// short-circuits requireSameTeam, as for the template routes).
	regNoID := func(pattern string, action authpkg.Action) {
		mux.Handle(pattern, mw.RequireAuthz(action, "project", nil)(h))
	}
	reg("GET /api/v1/workflows/templates", authpkg.ActionList)
	reg("POST /api/v1/workflows/templates", authpkg.ActionUpdate)
	reg("GET /api/v1/workflows/templates/{id}/versions/{name}", authpkg.ActionGet)
	reg("POST /api/v1/workflows/templates/{id}/publish", authpkg.ActionUpdate)
	// T-59 instantiate: pin a published template version into a project
	// workflow instance. The gateway forward (gateway.go) already exists;
	// without this registration the external face 404s on the mux.
	reg("POST /api/v1/workflows/{id}/instantiate", authpkg.ActionUpdate)
	// T-59 template versions (short-prefix family used by the workbench
	// template-version panel): list, structural diff, restore-draft and
	// the single-version read alias.
	reg("GET /api/v1/templates/{id}/versions", authpkg.ActionList)
	reg("GET /api/v1/templates/{id}/versions/{v}/diff", authpkg.ActionGet)
	reg("POST /api/v1/templates/{id}/versions/{v}/restore-draft", authpkg.ActionUpdate)
	reg("GET /api/v1/templates/{id}/versions/{name}", authpkg.ActionGet)
	// Per-human workbench project organization (groups/assignments/
	// archive/sort, If-Match CAS on PUT). Owner is derived service-side
	// from the signed claims; the controller only forwards.
	regNoID("GET /api/v1/project-org", authpkg.ActionList)
	regNoID("PUT /api/v1/project-org", authpkg.ActionUpdate)
	// T-59 service project creation: the canonical POST /api/v1/projects
	// stays with the legacy handler (http.go: CreateProject, `title`
	// required, writes S3 meta.json), so service rows are created through
	// the distinct /taskforge/projects alias (gateway.go). Without this
	// registration there is no public API that creates a service project
	// row; the service body (project_key/name/owner_scope/...) is
	// forwarded verbatim.
	regNoID("POST /api/v1/taskforge/projects", authpkg.ActionCreate)
	// T-59 workflow read/sync + legacy import: gateway forwards already
	// exist (gateway.go) and neither pattern has a legacy owner in
	// http.go; unregistered they 404 on the controller mux.
	reg("GET /api/v1/workflows/{id}", authpkg.ActionGet)
	reg("POST /api/v1/workflows/{id}/sync", authpkg.ActionUpdate)
	regNoID("POST /api/v1/imports/legacy", authpkg.ActionCreate)
}
