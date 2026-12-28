package sess

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/httputil"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/identity"
)

// PublicRoutePrefix is the public (authenticated) mount prefix for the
// read-only sess face. Writes stay on the internal face only.
const PublicRoutePrefix = "/api/v1/sessions"

// Public face is read-only by design: create/append/end/soft-delete mutate
// the ledger and stay behind httpapi.InternalAuth. The public handlers
// resolve the caller through identity.Middleware (main.go) and enforce the
// caller ACL before delegating to the same store reads as the internal
// face. A denied caller gets 404, not 403, so session existence is not
// probed; a relationship-check failure fails closed with 503.
//
// Relationship facts (MXID / room membership / task relationship) are
// resolved through the injected RelationshipChecker, which main wires to
// existing service APIs (task.Store / ACLEvaluator). This package never
// reads the res/work schemas directly.

// Caller is the public-face view of the authenticated identity. It carries
// only what the ACL decision needs.
type Caller struct {
	Role         string
	Username     string
	MatrixUserID string
	Teams        []string
	WorkerName   string
}

func callerFromIdentity(id *identity.Identity) Caller {
	if id == nil {
		return Caller{}
	}
	return Caller{
		Role:         string(id.Role),
		Username:     id.Username,
		MatrixUserID: id.MatrixUserID,
		Teams:        append([]string(nil), id.Teams...),
		WorkerName:   id.WorkerName,
	}
}

// RelationshipChecker answers relationship questions the sess schema does
// not own. Implementations use service APIs only.
type RelationshipChecker interface {
	TaskReadable(ctx context.Context, caller Caller, taskID string) (bool, error)
	RoomMember(ctx context.Context, caller Caller, roomID string) (bool, error)
}

// GrantChecker answers explicit session_grants questions. *Store
// satisfies it; a nil Grants field disables explicit grants (deny).
type GrantChecker interface {
	HasGrant(ctx context.Context, caller Caller, sessionID string) (bool, error)
}

// Policy is the public-face caller ACL. It is fail-closed: a caller is
// allowed only through one of the explicit grants below, and a checker
// error never grants access.
type Policy struct {
	Relationships RelationshipChecker
	Grants        GrantChecker
}

func (p Policy) CanRead(ctx context.Context, caller Caller, sess *Session) (bool, error) {
	if sess == nil {
		return false, nil
	}
	switch caller.Role {
	case "admin", "manager":
		return true, nil
	}
	// Own session: the worker MXID, or the human/agent uid alias.
	for _, field := range []string{sess.WorkerIdentity, sess.HumanUID, sess.AgentUID} {
		if field != "" && (aliasMatch(caller.MatrixUserID, field) || aliasMatch(caller.Username, field) || aliasMatch(caller.WorkerName, field)) {
			return true, nil
		}
	}
	if sess.TeamID != "" {
		for _, team := range caller.Teams {
			if aliasMatch(team, sess.TeamID) {
				return true, nil
			}
		}
	}
	if p.Grants != nil {
		ok, err := p.Grants.HasGrant(ctx, caller, sess.SessionID)
		if err != nil {
			return false, err
		}
		if ok {
			return true, nil
		}
	}
	if p.Relationships == nil {
		return false, nil
	}
	if sess.TaskID != "" {
		ok, err := p.Relationships.TaskReadable(ctx, caller, sess.TaskID)
		if err != nil {
			return false, err
		}
		if ok {
			return true, nil
		}
	}
	if sess.RoomID != "" {
		ok, err := p.Relationships.RoomMember(ctx, caller, sess.RoomID)
		if err != nil {
			return false, err
		}
		if ok {
			return true, nil
		}
	}
	return false, nil
}

// aliasMatch compares identity spellings, accepting the "human:" / "agent:" /
// "team:" / "worker:" alias prefixes on either side (knowledge ScopeInfo
// uses the same human:<mxid> alias convention).
func aliasMatch(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	if a == b {
		return true
	}
	return stripAliasPrefix(a) == stripAliasPrefix(b)
}

func stripAliasPrefix(s string) string {
	for _, p := range []string{"human:", "agent:", "team:", "worker:"} {
		if strings.HasPrefix(s, p) {
			return strings.TrimPrefix(s, p)
		}
	}
	return s
}

// Authorizer decides public reads. *Policy satisfies it.
type Authorizer interface {
	CanRead(ctx context.Context, caller Caller, sess *Session) (bool, error)
}

// RegisterPublic mounts the read-only public routes on mux. Callers mount
// the mux behind identity.Middleware.
func (h *Handler) RegisterPublic(mux *http.ServeMux) {
	mux.Handle("GET "+PublicRoutePrefix+"/{id}", http.HandlerFunc(h.publicGet))
	mux.Handle("GET "+PublicRoutePrefix+"/{id}/events", http.HandlerFunc(h.publicListEvents))
	mux.Handle("GET "+PublicRoutePrefix+"/{id}/gaps", http.HandlerFunc(h.publicListGaps))
	mux.Handle("GET "+PublicRoutePrefix+"/{id}/export", http.HandlerFunc(h.publicExport))
}

// authorizeRead loads the session and enforces the ACL. It reports whether
// the request may proceed; on false it has already answered.
func (h *Handler) authorizeRead(w http.ResponseWriter, r *http.Request) bool {
	if h == nil || h.Store == nil {
		httputil.WriteError(w, http.StatusServiceUnavailable, httputil.CodeInternal, "session plane is disabled")
		return false
	}
	id := identity.FromContext(r.Context())
	if id == nil {
		httputil.WriteError(w, http.StatusUnauthorized, httputil.CodeUnauthenticated, "a bearer token is required")
		return false
	}
	if h.Authorizer == nil {
		httputil.WriteError(w, http.StatusServiceUnavailable, httputil.CodeInternal, "session public face is not authorized")
		return false
	}
	sess, err := h.Store.GetSession(r.Context(), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			httputil.WriteError(w, http.StatusNotFound, httputil.CodeNotFound, "session not found")
			return false
		}
		writeStoreError(w, err, "get session")
		return false
	}
	ok, err := h.Authorizer.CanRead(r.Context(), callerFromIdentity(id), sess)
	if err != nil {
		httputil.WriteError(w, http.StatusServiceUnavailable, httputil.CodeInternal, "session access check failed")
		return false
	}
	if !ok {
		// Hide existence: a denied caller cannot distinguish missing
		// sessions from sessions they may not read.
		httputil.WriteError(w, http.StatusNotFound, httputil.CodeNotFound, "session not found")
		return false
	}
	return true
}

func (h *Handler) publicGet(w http.ResponseWriter, r *http.Request) {
	if !h.authorizeRead(w, r) {
		return
	}
	h.get(w, r)
}

func (h *Handler) publicListEvents(w http.ResponseWriter, r *http.Request) {
	if !h.authorizeRead(w, r) {
		return
	}
	h.listEvents(w, r)
}

func (h *Handler) publicListGaps(w http.ResponseWriter, r *http.Request) {
	if !h.authorizeRead(w, r) {
		return
	}
	h.listGaps(w, r)
}

func (h *Handler) publicExport(w http.ResponseWriter, r *http.Request) {
	if !h.authorizeRead(w, r) {
		return
	}
	h.export(w, r)
}
