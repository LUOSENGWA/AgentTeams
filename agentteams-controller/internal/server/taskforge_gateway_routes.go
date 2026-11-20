package server

import (
	"net/http"
	"time"

	authpkg "github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/auth"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/taskforge"
)

func taskForgeClaims(c *authpkg.CallerIdentity, r *http.Request, audience string) taskforge.Claims {
	actorType := taskforge.ActorHuman
	switch c.Role {
	case authpkg.RoleAdmin:
		actorType = taskforge.ActorSystem
	case authpkg.RoleManager:
		actorType = taskforge.ActorManager
	case authpkg.RoleTeamLeader:
		actorType = taskforge.ActorLeader
	case authpkg.RoleWorker:
		actorType = taskforge.ActorWorker
	}
	actorID := c.WorkerName
	if actorID == "" {
		actorID = c.Username
	}
	if actorID == "" {
		actorID = c.MatrixUserID
	}
	projectUID := r.URL.Query().Get("project_uid")
	if projectUID == "" {
		projectUID = r.Header.Get("X-Atf-Project")
	}
	return taskforge.Claims{
		ActorType: actorType, ActorID: actorID, TeamID: c.Team,
		ProjectUID: projectUID, Audience: audience,
		RequestID: r.Header.Get("X-Request-Id"), TraceID: r.Header.Get("X-Trace-Id"),
		IssuedAt: time.Now().Unix(),
		Human: c.HumanPermissionLevel > 0,
	}
}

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

func registerTaskForgeGateway(mux *http.ServeMux, mw *authpkg.Middleware, gw *taskforge.Gateway, taskListCutover, routesCutover bool, claimsAudience string) {
	if gw == nil {
		return
	}
	h := withTaskForgeClaims(gw.Handler(), claimsAudience)
	id := func(r *http.Request) string { return r.PathValue("id") }
	name := func(r *http.Request) string { return r.PathValue("name") }
	reg := func(pattern string, action authpkg.Action, kind string, nameFn authpkg.ResourceNameFunc) {
		mux.Handle(pattern, mw.RequireAuthz(action, kind, nameFn)(h))
	}
	reg("GET /api/v1/taskforge/tasks", authpkg.ActionList, "task", nil)
	if taskListCutover {
		reg("GET /api/v1/tasks", authpkg.ActionList, "task", nil)
	}
	reg("GET /api/v1/tasks/{id}", authpkg.ActionGet, "task", id)
	reg("POST /api/v1/tasks/{id}/claim", authpkg.ActionUpdate, "task", id)
	reg("POST /api/v1/tasks/{id}/submit", authpkg.ActionUpdate, "task", id)
	reg("POST /api/v1/tasks/{id}/accept", authpkg.ActionUpdate, "task", id)
	reg("POST /api/v1/tasks/{id}/reject", authpkg.ActionUpdate, "task", id)
	reg("POST /api/v1/tasks/{id}/cancel", authpkg.ActionUpdate, "task", id)
	reg("POST /api/v1/tasks/{id}/block", authpkg.ActionUpdate, "task", id)
	reg("POST /api/v1/tasks/{id}/unblock", authpkg.ActionUpdate, "task", id)
	reg("POST /api/v1/tasks/{id}/approvals", authpkg.ActionUpdate, "task", id)
	reg("POST /api/v1/tasks/{id}/checkpoints", authpkg.ActionUpdate, "checkpoint", id)
	reg("GET /api/v1/tasks/{id}/checkpoints/{cid}", authpkg.ActionGet, "checkpoint", id)
	reg("POST /api/v1/tasks/{id}/checkpoints/{cid}", authpkg.ActionUpdate, "checkpoint", id)

	reg("POST /api/v1/tasks/{id}/renew", authpkg.ActionUpdate, "task", id)
	reg("POST /api/v1/tasks/{id}/attention", authpkg.ActionUpdate, "task", id)
	reg("GET /api/v1/tasks/{id}/attention", authpkg.ActionGet, "task", id)
	// Task-scope attention resolve (U4-4): the human decision surface.
	// The gateway forward (taskforge.Gateway handler) targets the service
	// internal resolve endpoint and preserves the caller claims, so the
	// service-side human-actor requirement is enforced end to end.
	reg("POST /api/v1/tasks/{id}/attention/resolve", authpkg.ActionUpdate, "task", id)
	reg("POST /api/v1/tasks/{id}/reviews", authpkg.ActionUpdate, "task", id)
	reg("GET /api/v1/tasks/{id}/reviews", authpkg.ActionGet, "task", id)
	// restore is a sensitive action gated by the approvals surface; the
	// controller-side gate therefore maps it to the delete action so only
	// admins can call it directly.
	reg("POST /api/v1/tasks/{id}/restore", authpkg.ActionDelete, "task", id)
	reg("GET /api/v1/tasks/{id}/timeline", authpkg.ActionGet, "task", id)
	reg("GET /api/v1/tasks/{id}/checkpoints", authpkg.ActionGet, "checkpoint", id)
	reg("GET /api/v1/tasks/{id}/artifacts", authpkg.ActionGet, "task", id)
	reg("POST /api/v1/tasks/{id}/progress", authpkg.ActionUpdate, "task", id)
	reg("POST /api/v1/tasks/{id}/artifacts", authpkg.ActionUpdate, "task", id)
	reg("GET /api/v1/loops", authpkg.ActionList, "loop", nil)
	reg("GET /api/v1/loops/{name}", authpkg.ActionGet, "loop", name)
	reg("GET /api/v1/events", authpkg.ActionList, "task", nil)
	reg("GET /api/v1/approvals", authpkg.ActionList, "task", nil)
	reg("GET /api/v1/approvals/{id}", authpkg.ActionGet, "task", id)
	if routesCutover {
		reg("GET /api/v1/projects", authpkg.ActionList, "project", nil)
		reg("POST /api/v1/projects", authpkg.ActionCreate, "project", nil)
		reg("GET /api/v1/projects/{id}", authpkg.ActionGet, "project", id)
		reg("GET /api/v1/projects/{id}/acl", authpkg.ActionGet, "project", id)
		reg("PUT /api/v1/projects/{id}/acl", authpkg.ActionUpdate, "project", id)
		reg("POST /api/v1/projects/{id}/pause", authpkg.ActionUpdate, "project", id)
		reg("POST /api/v1/projects/{id}/resume", authpkg.ActionUpdate, "project", id)
		reg("POST /api/v1/projects/{id}/complete", authpkg.ActionUpdate, "project", id)
		reg("POST /api/v1/projects/{id}/replan", authpkg.ActionUpdate, "project", id)
		reg("POST /api/v1/projects/{id}/cancel", authpkg.ActionUpdate, "project", id)
		reg("POST /api/v1/tasks", authpkg.ActionCreate, "task", nil)
		reg("POST /api/v1/tasks/{id}/prepare", authpkg.ActionUpdate, "task", id)
		reg("POST /api/v1/tasks/{id}/assign", authpkg.ActionUpdate, "task", id)
		reg("POST /api/v1/tasks/{id}/start", authpkg.ActionUpdate, "task", id)
		reg("POST /api/v1/tasks/{id}/reassign", authpkg.ActionUpdate, "task", id)
	}
	reg("POST /api/v1/approvals/{id}", authpkg.ActionUpdate, "task", id)
	reg("GET /api/v1/runner-modules/taskforge/status", authpkg.ActionGet, "runner-module", nil)
	reg("POST /api/v1/runner-modules/taskforge/update", authpkg.ActionUpdate, "runner-module", nil)
	reg("GET /api/v1/config/providers", authpkg.ActionList, "config", nil)
	reg("POST /api/v1/config/providers", authpkg.ActionUpdate, "config", nil)
	reg("GET /api/v1/config/routes", authpkg.ActionList, "config", nil)
	reg("POST /api/v1/config/routes", authpkg.ActionUpdate, "config", nil)
	reg("GET /api/v1/config/grants", authpkg.ActionList, "config", nil)
	reg("POST /api/v1/config/grants", authpkg.ActionUpdate, "config", nil)
	reg("GET /api/v1/config/mcp-servers", authpkg.ActionList, "config", nil)
	reg("POST /api/v1/config/mcp-servers", authpkg.ActionUpdate, "config", nil)
	reg("GET /api/v1/config/module-pins", authpkg.ActionGet, "config", nil)
	reg("GET /api/v1/config/runtime/surfaces", authpkg.ActionList, "config", nil)
	reg("POST /api/v1/config/runtime/surfaces", authpkg.ActionUpdate, "config", nil)
	reg("GET /api/v1/config/runtime/defaults", authpkg.ActionList, "config", nil)
	reg("POST /api/v1/config/runtime/defaults", authpkg.ActionUpdate, "config", nil)
	reg("GET /api/v1/config/policies", authpkg.ActionList, "config", nil)
	reg("POST /api/v1/config/policies", authpkg.ActionUpdate, "config", nil)
	reg("GET /api/v1/config/channels", authpkg.ActionList, "config", nil)
	reg("POST /api/v1/config/channels", authpkg.ActionUpdate, "config", nil)
	reg("GET /api/v1/config/features", authpkg.ActionList, "config", nil)
	reg("POST /api/v1/config/features", authpkg.ActionUpdate, "config", nil)
	reg("GET /api/v1/operations", authpkg.ActionList, "task", nil)
	reg("GET /api/v1/runner-modules/{name}/modules", authpkg.ActionGet, "runner-module", name)
	reg("POST /api/v1/runner-modules/{name}/rollback", authpkg.ActionUpdate, "runner-module", name)
}
