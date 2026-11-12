// Package auth implements the service's identity layer (58 §3/§5):
// per-request token-review against the controller, a 60s jti-bound cache,
// and the R1 worker authorization matrix. Role constants and the
// TeamMatches / WorkerReadable / IsWorkerScoped semantics mirror
// agentteams-controller internal/auth (authenticator.go / authorizer.go)
// verbatim so the two layers stay behavior-compatible.
package auth

import (
	"context"
)

// Role constants (identical values to the controller's internal/auth).
const (
	RoleAdmin      = "admin"
	RoleManager    = "manager"
	RoleTeamLeader = "team-leader"
	RoleWorker     = "worker"
	RoleHuman      = "human"
)

type contextKey string

const identityKey contextKey = "agentteams-service.identity"

// Identity is the service-side mirror of the controller's CallerIdentity.
type Identity struct {
	Sub      string // token subject (42 号 claims.sub)
	Username string // canonical name (worker name / "admin" / human localpart)
	Role     string // admin | manager | team-leader | worker | human
	Team     string // SA single team (claims.teams[0]); empty for standalone
	// Teams is the L2 human multi-team scope (claims.accessibleTeams).
	Teams             []string
	Capabilities      []string
	AccessibleWorkers []string // L3 (worker-scoped) humans only
	TokenJTI          string   // 42 号 claims.token_jti
}

// IdentityFromContext extracts the Identity placed by the auth middleware.
func IdentityFromContext(ctx context.Context) *Identity {
	if v := ctx.Value(identityKey); v != nil {
		return v.(*Identity)
	}
	return nil
}

func ContextWithIdentity(ctx context.Context, id *Identity) context.Context {
	return context.WithValue(ctx, identityKey, id)
}

// TeamMatches reports whether the caller can access the given team. For L2
// humans the authoritative set is Teams (accessibleTeams); for SA-based
// team leaders the legacy single Team field is consulted.
func (id *Identity) TeamMatches(team string) bool {
	if team == "" {
		return false
	}
	if len(id.Teams) > 0 {
		for _, t := range id.Teams {
			if t == team {
				return true
			}
		}
		return false
	}
	return id.Team == team
}

// WorkerReadable reports whether the caller may READ the given worker:
// either through the team scope or through an explicit worker assignment
// (L3 humans). Mutation paths must not use this (writes stay team-scoped).
func (id *Identity) WorkerReadable(team, workerName string) bool {
	for _, w := range id.AccessibleWorkers {
		if w == workerName {
			return true
		}
	}
	return id.TeamMatches(team)
}

// IsWorkerScoped reports whether the caller is an L3 (worker-scoped) human.
func (id *Identity) IsWorkerScoped() bool {
	return id.Role == RoleHuman && len(id.AccessibleWorkers) > 0
}

// CanManageWorkerEnv mirrors the controller's canManageWorkerEnv: only
// admin/manager may read/write worker env. A nil identity (auth disabled,
// direct handler tests) is allowed, matching the controller.
func (id *Identity) CanManageWorkerEnv() bool {
	return id == nil || id.Role == RoleAdmin || id.Role == RoleManager
}
