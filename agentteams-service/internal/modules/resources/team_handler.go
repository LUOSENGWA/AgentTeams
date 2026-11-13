package resources

import (
	"net/http"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/httputil"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/identity"
)

// TeamListResponse mirrors the controller TeamListResponse.
type TeamListResponse struct {
	Teams []TeamResponse `json:"teams"`
	Total int            `json:"total"`
}

// CanListTeams mirrors the controller team list/get authorization: admin and
// manager see everything, human and team-leader are scoped, worker is denied.
func CanListTeams(c *identity.Identity) bool {
	if c == nil {
		return false
	}
	switch c.Role {
	case identity.RoleAdmin, identity.RoleManager, identity.RoleHuman, identity.RoleTeamLeader:
		return true
	default:
		return false
	}
}

func teamScoped(c *identity.Identity) bool {
	return c != nil && (c.Role == identity.RoleHuman || c.Role == identity.RoleTeamLeader)
}

// ListTeamsHTTP is the exported mount point used by cmd wiring (the R1
// handler exposes CreateHTTP/ListHTTP/GetHTTP the same way).
func (h *Handler) ListTeamsHTTP() http.Handler { return http.HandlerFunc(h.listTeams) }

// GetTeamHTTP is the exported mount point for GET /api/v1/teams/{name}.
func (h *Handler) GetTeamHTTP() http.Handler { return http.HandlerFunc(h.getTeam) }

func (h *Handler) listTeams(w http.ResponseWriter, r *http.Request) {
	caller := identity.FromContext(r.Context())
	if caller == nil {
		h.fail(w, r, nil, "team.list", http.StatusUnauthorized, httputil.CodeUnauthenticated, "invalid or missing bearer token")
		return
	}
	if !CanListTeams(caller) {
		h.fail(w, r, caller, "team.list", http.StatusForbidden, httputil.CodeForbidden,
			"authorization denied: "+string(caller.Role)+" cannot list teams")
		return
	}
	records, err := h.Teams.ListTeams(r.Context())
	if err != nil {
		h.fail(w, r, caller, "team.list", http.StatusInternalServerError, httputil.CodeInternal, "list teams: internal error")
		return
	}
	teams := make([]TeamResponse, 0, len(records))
	for _, rec := range records {
		if teamScoped(caller) && !caller.TeamMatches(rec.Slug) {
			continue
		}
		teams = append(teams, rec.Response())
	}
	httputil.WriteJSON(w, http.StatusOK, TeamListResponse{Teams: teams, Total: len(teams)})
}

func (h *Handler) getTeam(w http.ResponseWriter, r *http.Request) {
	caller := identity.FromContext(r.Context())
	if caller == nil {
		h.fail(w, r, nil, "team.get", http.StatusUnauthorized, httputil.CodeUnauthenticated, "invalid or missing bearer token")
		return
	}
	if !CanListTeams(caller) {
		h.fail(w, r, caller, "team.get", http.StatusForbidden, httputil.CodeForbidden,
			"authorization denied: "+string(caller.Role)+" cannot read teams")
		return
	}
	name := r.PathValue("name")
	if name == "" {
		h.fail(w, r, caller, "team.get", http.StatusBadRequest, httputil.CodeInvalidName, "team name is required")
		return
	}
	rec, err := h.Teams.GetTeam(r.Context(), name)
	if err != nil {
		h.fail(w, r, caller, "team.get", http.StatusNotFound, httputil.CodeNotFound, "get team: not found")
		return
	}
	// W8-style hiding: a scoped caller cannot probe other teams by name.
	if teamScoped(caller) && !caller.TeamMatches(name) {
		h.fail(w, r, caller, "team.get", http.StatusNotFound, httputil.CodeNotFound, "get team: not found")
		return
	}
	httputil.WriteJSON(w, http.StatusOK, rec.Response())
}
