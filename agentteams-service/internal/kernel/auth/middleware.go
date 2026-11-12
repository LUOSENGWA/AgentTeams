package auth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/adapter"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/audit"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/httputil"
)

// ErrTokenMissing is the 401 condition (no/invalid Authorization header).
var ErrTokenMissing = errors.New("invalid or missing bearer token")

// requireAuthDeps is what RequireAuth consults per request.
type requireAuthDeps struct {
	reviewer *Reviewer
	sink     audit.Sink
	log      *slog.Logger
}

// RequireAuth resolves the public bearer token through the Reviewer and
// stores the Identity in the request context. Failure semantics
// (58 §3/§5, mirror of the controller's auth middleware):
//
//   - no/invalid token        → 401 {unauthenticated, "invalid or missing bearer token"}
//   - review backend 401      → 401 (same body)
//   - review backend 5xx/down → 502 {upstream_unavailable, <reason>}
//
// Every 401/502 the middleware answers is audited (decision=deny,
// deny_reason = the error code).
func RequireAuth(reviewer *Reviewer, sink audit.Sink, log *slog.Logger) func(http.Handler) http.Handler {
	if log == nil {
		log = slog.Default()
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token := bearerToken(r)
			if token == "" {
				auditDeny(r, sink, "auth", httputil.CodeUnauthenticated, nil, "")
				httputil.WriteError(w, http.StatusUnauthorized, httputil.CodeUnauthenticated, "invalid or missing bearer token")
				return
			}
			id, err := reviewer.Review(r.Context(), token)
			if err != nil {
				if errors.Is(err, adapter.ErrUnauthenticated) {
					auditDeny(r, sink, "auth", httputil.CodeUnauthenticated, nil, "")
					httputil.WriteError(w, http.StatusUnauthorized, httputil.CodeUnauthenticated, "invalid or missing bearer token")
					return
				}
				// Review backend unreachable or 5xx: the token cannot be
				// validated; fail closed with the new envelope.
				log.Warn("token review failed", "err", err)
				auditDeny(r, sink, "auth", httputil.CodeUpstreamUnavailable, nil, "")
				httputil.WriteError(w, http.StatusBadGateway, httputil.CodeUpstreamUnavailable, "token review unavailable")
				return
			}
			next.ServeHTTP(w, r.WithContext(ContextWithIdentity(r.Context(), id)))
		})
	}
}

// TeamResolver resolves a worker's team slug for authz (from
// res.workers.team_slug; "" when the row is unknown or the lookup fails).
type TeamResolver func(ctx context.Context, name string) (string, error)

// NativeAuthz enforces the R1 worker matrix on one native (non-proxy)
// route. The proxy routes (PUT/DELETE) deliberately skip this layer: the
// controller re-authenticates and re-authorizes with the original token,
// and the service must stay byte-transparent (D110, 58 §1.5).
//
// A 403 answers with the authorizer's error text (mirroring the
// controller) and is audited.
func NativeAuthz(az *Authorizer, sink audit.Sink, resolve TeamResolver, action Action, nameFrom func(r *http.Request) string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			caller := IdentityFromContext(r.Context())
			if caller == nil {
				httputil.WriteError(w, http.StatusUnauthorized, httputil.CodeUnauthenticated, "invalid or missing bearer token")
				return
			}
			name := ""
			if nameFrom != nil {
				name = nameFrom(r)
			}
			team := ""
			if name != "" && resolve != nil {
				if t, err := resolve(r.Context(), name); err == nil {
					team = t
				}
			}
			if err := az.Authorize(caller, AuthzRequest{
				Action:       action,
				ResourceKind: ResourceKindWorker,
				ResourceName: name,
				ResourceTeam: team,
			}); err != nil {
				auditDeny(r, sink, "authorize worker", httputil.CodeForbidden, caller, team)
				httputil.WriteError(w, http.StatusForbidden, httputil.CodeForbidden, err.Error())
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// auditDeny records one service-side deny decision (best-effort).
func auditDeny(r *http.Request, sink audit.Sink, action, reason string, caller *Identity, resourceTeam string) {
	if sink == nil {
		return
	}
	ev := audit.Event{
		RequestID:  r.Header.Get("X-Request-Id"),
		Action:     action,
		Decision:   audit.DecisionDeny,
		DenyReason: reason,
		Source:     audit.SourceService,
		TeamUID:    audit.TeamUID(resourceTeam),
	}
	if caller != nil {
		ev.TokenJTI = caller.TokenJTI
		if caller.Role == RoleWorker {
			ev.ActorType = audit.ActorWorker
		} else {
			ev.ActorType = audit.ActorHuman
		}
		ev.ActorID = caller.Username
	} else {
		ev.ActorType = audit.ActorUnknown
		ev.ActorID = "unknown"
	}
	sink.Record(r.Context(), ev)
}

// bearerToken extracts the Bearer token ("" when absent/malformed).
func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) <= len("Bearer ") || h[:7] != "Bearer " {
		return ""
	}
	return h[len("Bearer "):]
}
