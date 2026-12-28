package server

import (
	"net/http"

	authpkg "github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/auth"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/taskforge"
)

// registerTaskForgeProjectCreate mounts the canonical POST /api/v1/projects
// on the TaskForge gateway when the project-create cutover owns it
// (taskForgeOwnsProjectCreate). The gateway forwards to the service create
// transaction (POST /internal/v1/projects); the legacy projh.CreateProject
// registration in http.go is skipped for the same combination, so the mux
// never sees two owners of the pattern.
//
// owns=false, a nil gateway, or a nil middleware means no registration:
// the legacy handler keeps owning the route.
func registerTaskForgeProjectCreate(mux *http.ServeMux, mw *authpkg.Middleware, gw *taskforge.Gateway, claimsAudience string, owns bool) {
	if !owns || gw == nil || mw == nil {
		return
	}
	h := withTaskForgeClaims(gw.Handler(), claimsAudience)
	mux.Handle("POST /api/v1/projects", mw.RequireAuthz(authpkg.ActionCreate, "project", nil)(h))
}
