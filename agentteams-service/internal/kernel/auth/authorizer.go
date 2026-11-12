package auth

import "fmt"

// Action values for the R1 worker surface (58 §3). Values are identical to
// the controller's internal/auth actions so both layers stay aligned.
type Action string

const (
	ActionCreate Action = "create"
	ActionUpdate Action = "update"
	ActionDelete Action = "delete"
	ActionGet    Action = "get"
	ActionList   Action = "list"
)

// ResourceKindWorker is the only resource kind R1 authorizes.
const ResourceKindWorker = "worker"

// AuthzRequest describes the resource being accessed.
type AuthzRequest struct {
	Action       Action
	ResourceKind string // "worker" in R1
	ResourceName string // target worker name (empty for list)
	ResourceTeam string // target worker's team (resolved from res.workers.team_slug; "" when unknown)
}

// Authorizer enforces the R1 worker authorization matrix (58 §3, mirror of
// the controller's authorizer.go for the worker rows):
//
//	role          get           list     create      update        delete
//	admin/manager ✅            ✅       ✅          ✅            ✅
//	team-leader   same-team     handler  deny        deny          deny
//	human         handler       handler  deny        same-team     deny
//	worker (L3)   self          deny     deny        deny          deny
//
// "handler" = allowed at the authorizer; the handler applies the scope
// filter (list rows hidden / get hidden as 404, W8 anti-probing).
// requireSameTeam on update: a team-less caller is denied; a caller whose
// team does not match the (resolved) resource team is denied; an empty
// ResourceTeam short-circuits to allow (the row is unknown — the handler
// re-checks after its own lookup).
type Authorizer struct{}

// NewAuthorizer builds the R1 authorizer (stateless).
func NewAuthorizer() *Authorizer { return &Authorizer{} }

// Authorize checks the caller against the R1 matrix. nil = allowed.
func (a *Authorizer) Authorize(caller *Identity, req AuthzRequest) error {
	if caller == nil {
		return fmt.Errorf("authorization denied: no caller identity")
	}

	switch caller.Role {
	case RoleAdmin, RoleManager:
		return nil // full access

	case RoleTeamLeader:
		switch req.Action {
		case ActionGet:
			return a.requireSameTeam(caller, req)
		case ActionList:
			return nil // handler filters by team
		default:
			return deny(caller, req)
		}

	case RoleHuman:
		switch req.Action {
		case ActionGet, ActionList:
			return nil // handler filters (404 / hidden rows)
		case ActionUpdate:
			return a.requireSameTeam(caller, req)
		default:
			return deny(caller, req)
		}

	case RoleWorker:
		switch req.Action {
		case ActionGet:
			return a.requireSelf(caller, req)
		default:
			return deny(caller, req)
		}

	default:
		return fmt.Errorf("authorization denied: unknown role %q", caller.Role)
	}
}

func (a *Authorizer) requireSameTeam(caller *Identity, req AuthzRequest) error {
	if caller.Team == "" && len(caller.Teams) == 0 {
		return fmt.Errorf("authorization denied: team-leader %q has no team", caller.Username)
	}
	if req.ResourceTeam != "" && !caller.TeamMatches(req.ResourceTeam) {
		return fmt.Errorf("authorization denied: team-leader %q cannot access resource in team %s",
			caller.Username, req.ResourceTeam)
	}
	return nil
}

func (a *Authorizer) requireSelf(caller *Identity, req AuthzRequest) error {
	if req.ResourceName != "" && req.ResourceName != caller.Username {
		return fmt.Errorf("authorization denied: %s %q cannot access resource %q",
			caller.Role, caller.Username, req.ResourceName)
	}
	return nil
}

func deny(caller *Identity, req AuthzRequest) error {
	return fmt.Errorf("authorization denied: %s %q cannot %s %s",
		caller.Role, caller.Username, req.Action, req.ResourceKind)
}
