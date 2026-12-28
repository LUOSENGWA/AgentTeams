package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/resourcereader"
)

var errTestWhoami = errors.New("whoami: HTTP 401")

// serviceMatrixServer serves CR-shaped Human/Team documents through the
// service internal read face, as the live service does.
func serviceMatrixServer(t *testing.T, humans, teams []string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/internal/v1/resources/humans", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"items": rawDocs(humans)})
	})
	mux.HandleFunc("/internal/v1/resources/teams", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"items": rawDocs(teams)})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func rawDocs(docs []string) []json.RawMessage {
	out := make([]json.RawMessage, 0, len(docs))
	for _, d := range docs {
		out = append(out, json.RawMessage(d))
	}
	return out
}

func newServiceMatrixAuth(srv *httptest.Server, fw *fakeWhoami) *MatrixTokenAuthenticator {
	return NewMatrixTokenAuthenticatorWithDirectory(
		NewServiceHumanDirectory(resourcereader.New(srv.URL, "tok")), fw)
}

const humanAdminDoc = `{"apiVersion":"agentteams.io/v1beta1","kind":"Human","metadata":{"name":"admin","namespace":"default"},"spec":{"username":"admin","permissionLevel":1},"status":{"matrixUserID":"@admin:matrix-local.agentteams.io:20080"}}`
const humanL2Doc = `{"apiVersion":"agentteams.io/v1beta1","kind":"Human","metadata":{"name":"l2-tester","namespace":"default"},"spec":{"username":"l2-tester","permissionLevel":2,"accessibleTeams":["deepteam"],"capabilities":["read"]},"status":{"matrixUserID":"@l2-tester:matrix-local.agentteams.io:20080"}}`
const humanL3Doc = `{"apiVersion":"agentteams.io/v1beta1","kind":"Human","metadata":{"name":"worker-user","namespace":"default"},"spec":{"username":"worker-user","permissionLevel":3,"accessibleWorkers":["w1"]},"status":{"matrixUserID":"@worker-user:matrix-local.agentteams.io:20080"}}`
const teamDeepteamDoc = `{"apiVersion":"agentteams.io/v1beta1","kind":"Team","metadata":{"name":"deepteam","namespace":"default"},"spec":{"admin":{"name":"admin","matrixUserID":"@admin:matrix-local.agentteams.io:20080"},"humanMembers":[{"name":"l2-tester","matrixUserID":"@l2-tester:matrix-local.agentteams.io:20080"}]}}`

func TestServiceMatrixAuthenticator_L1Admin(t *testing.T) {
	srv := serviceMatrixServer(t, []string{humanAdminDoc}, nil)
	fw := &fakeWhoami{userID: "@admin:matrix-local.agentteams.io:20080"}
	id, err := newServiceMatrixAuth(srv, fw).Authenticate(context.Background(), "matrix-token")
	if err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	if id.Role != RoleAdmin || id.Username != "admin" || id.HumanPermissionLevel != 1 {
		t.Fatalf("identity = %+v, want admin L1", id)
	}
}

func TestServiceMatrixAuthenticator_L2ExpandsTeams(t *testing.T) {
	srv := serviceMatrixServer(t, []string{humanL2Doc}, []string{teamDeepteamDoc})
	fw := &fakeWhoami{userID: "@l2-tester:matrix-local.agentteams.io:20080"}
	id, err := newServiceMatrixAuth(srv, fw).Authenticate(context.Background(), "matrix-token")
	if err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	if id.Role != RoleHuman || id.HumanPermissionLevel != 2 || id.Username != "l2-tester" {
		t.Fatalf("identity = %+v, want L2 human", id)
	}
	if len(id.Teams) != 1 || id.Teams[0] != "deepteam" {
		t.Fatalf("teams = %v, want [deepteam]", id.Teams)
	}
}

func TestServiceMatrixAuthenticator_L3WorkerScope(t *testing.T) {
	srv := serviceMatrixServer(t, []string{humanL3Doc}, nil)
	fw := &fakeWhoami{userID: "@worker-user:matrix-local.agentteams.io:20080"}
	id, err := newServiceMatrixAuth(srv, fw).Authenticate(context.Background(), "matrix-token")
	if err != nil {
		t.Fatalf("authenticate: %v", err)
	}
	if id.HumanPermissionLevel != 3 || len(id.AccessibleWorkers) != 1 || id.AccessibleWorkers[0] != "w1" {
		t.Fatalf("identity = %+v, want L3 worker scope", id)
	}
	if len(id.Teams) != 0 {
		t.Fatalf("L3 identity must not carry teams: %v", id.Teams)
	}
}

func TestServiceMatrixAuthenticator_UnknownUserRejected(t *testing.T) {
	srv := serviceMatrixServer(t, []string{humanL2Doc}, nil)
	fw := &fakeWhoami{userID: "@ghost:matrix-local.agentteams.io:20080"}
	if _, err := newServiceMatrixAuth(srv, fw).Authenticate(context.Background(), "matrix-token"); err == nil {
		t.Fatal("expected error for a Matrix user with no Human document")
	}
}

func TestServiceMatrixAuthenticator_WhoamiFailureRejected(t *testing.T) {
	srv := serviceMatrixServer(t, []string{humanL2Doc}, nil)
	fw := &fakeWhoami{err: errTestWhoami}
	if _, err := newServiceMatrixAuth(srv, fw).Authenticate(context.Background(), "bad-token"); err == nil {
		t.Fatal("expected error when whoami fails")
	}
}

// TestCompositeServiceBackendMatrixLeg pins the T-59 regression: with the
// service-backend chain (subject token, EA binding, Matrix) a homeserver
// token that fails the first two legs must still authenticate via whoami.
func TestCompositeServiceBackendMatrixLeg(t *testing.T) {
	srv := serviceMatrixServer(t, []string{humanL2Doc}, []string{teamDeepteamDoc})
	fw := &fakeWhoami{userID: "@l2-tester:matrix-local.agentteams.io:20080"}
	matrixAuth := newServiceMatrixAuth(srv, fw)
	composite := NewCompositeAuthenticator(
		&matrixAuthFail{},
		&matrixAuthFail{},
		matrixAuth,
	)
	id, err := composite.Authenticate(context.Background(), "matrix-token")
	if err != nil {
		t.Fatalf("composite authenticate: %v", err)
	}
	if id.Username != "l2-tester" || id.HumanPermissionLevel != 2 {
		t.Fatalf("identity = %+v, want l2-tester L2", id)
	}
}
