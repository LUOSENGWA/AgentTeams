package sess

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/identity"
)

type fakeAuthorizer struct {
	allow bool
	err   error
}

func (f fakeAuthorizer) CanRead(_ context.Context, _ Caller, _ *Session) (bool, error) {
	return f.allow, f.err
}

func publicMuxFor(t *testing.T, api API, auth Authorizer) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	(&Handler{Store: api, Authorizer: auth}).RegisterPublic(mux)
	return mux
}

func publicCall(t *testing.T, mux http.Handler, target string, id *identity.Identity) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("GET", target, nil)
	if id != nil {
		req = req.WithContext(identity.WithIdentity(req.Context(), id))
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestPublicGetRequiresIdentity(t *testing.T) {
	rec := publicCall(t, publicMuxFor(t, &fakeAPI{}, fakeAuthorizer{allow: true}), "/api/v1/sessions/ses_1", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestPublicGetDeniedHidesExistence(t *testing.T) {
	human := &identity.Identity{Role: identity.RoleHuman, Username: "alice", MatrixUserID: "@alice:local"}
	rec := publicCall(t, publicMuxFor(t, &fakeAPI{}, fakeAuthorizer{allow: false}), "/api/v1/sessions/ses_1", human)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestPublicGetNotFound(t *testing.T) {
	human := &identity.Identity{Role: identity.RoleHuman, Username: "alice"}
	rec := publicCall(t, publicMuxFor(t, &fakeAPI{getErr: ErrNotFound}, fakeAuthorizer{allow: true}), "/api/v1/sessions/ses_1", human)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestPublicReadRoutesAllow(t *testing.T) {
	human := &identity.Identity{Role: identity.RoleHuman, Username: "alice"}
	for _, path := range []string{
		"/api/v1/sessions/ses_1",
		"/api/v1/sessions/ses_1/events",
		"/api/v1/sessions/ses_1/gaps",
		"/api/v1/sessions/ses_1/export",
	} {
		rec := publicCall(t, publicMuxFor(t, &fakeAPI{}, fakeAuthorizer{allow: true}), path, human)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status=%d body=%s", path, rec.Code, rec.Body.String())
		}
	}
}

func TestPublicNilAuthorizerFailsClosed(t *testing.T) {
	human := &identity.Identity{Role: identity.RoleAdmin, Username: "root"}
	rec := publicCall(t, publicMuxFor(t, &fakeAPI{}, nil), "/api/v1/sessions/ses_1", human)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

type fakeRelationships struct {
	taskOK, roomOK bool
	err            error
}

func (f fakeRelationships) TaskReadable(_ context.Context, _ Caller, _ string) (bool, error) {
	return f.taskOK, f.err
}
func (f fakeRelationships) RoomMember(_ context.Context, _ Caller, _ string) (bool, error) {
	return f.roomOK, f.err
}

func TestPolicyDirectGrants(t *testing.T) {
	sess := &Session{SessionID: "ses_1", WorkerIdentity: "@w:local", HumanUID: "human:@alice:local", TeamID: "team-alpha"}
	cases := []struct {
		name   string
		caller Caller
		want   bool
	}{
		{"admin", Caller{Role: "admin"}, true},
		{"manager", Caller{Role: "manager"}, true},
		{"own mxid", Caller{Role: "human", MatrixUserID: "@w:local"}, true},
		{"human uid alias", Caller{Role: "human", MatrixUserID: "@alice:local"}, true},
		{"team member", Caller{Role: "human", Teams: []string{"team-alpha"}}, true},
		{"team alias prefix", Caller{Role: "human", Teams: []string{"team:team-alpha"}}, true},
		{"stranger", Caller{Role: "human", MatrixUserID: "@bob:local"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := (Policy{}).CanRead(context.Background(), tc.caller, sess)
			if err != nil || got != tc.want {
				t.Fatalf("CanRead=%v err=%v want %v", got, err, tc.want)
			}
		})
	}
}

func TestPolicyRelationshipGrants(t *testing.T) {
	sess := &Session{SessionID: "ses_1", TaskID: "task-1", RoomID: "!room:local"}
	caller := Caller{Role: "human", MatrixUserID: "@bob:local"}
	p := Policy{Relationships: fakeRelationships{taskOK: true}}
	if ok, err := p.CanRead(context.Background(), caller, sess); err != nil || !ok {
		t.Fatalf("task grant: ok=%v err=%v", ok, err)
	}
	p = Policy{Relationships: fakeRelationships{roomOK: true}}
	if ok, err := p.CanRead(context.Background(), caller, sess); err != nil || !ok {
		t.Fatalf("room grant: ok=%v err=%v", ok, err)
	}
	p = Policy{Relationships: fakeRelationships{}}
	if ok, _ := p.CanRead(context.Background(), caller, sess); ok {
		t.Fatalf("no relationship grant should deny")
	}
}

func TestPolicyCheckerErrorFailsClosed(t *testing.T) {
	sess := &Session{SessionID: "ses_1", TaskID: "task-1"}
	p := Policy{Relationships: fakeRelationships{err: errors.New("boom")}}
	if ok, err := p.CanRead(context.Background(), Caller{Role: "human"}, sess); ok || err == nil {
		t.Fatalf("checker error must propagate and deny: ok=%v err=%v", ok, err)
	}
}
