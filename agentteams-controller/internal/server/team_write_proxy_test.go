package server

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	v1beta1 "github.com/agentscope-ai/AgentTeams/agentteams-controller/api/v1beta1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// newTeamWriteProxyKit builds the proxy with an upstream stub that records
// forwarded calls.
func newTeamWriteProxyKit(t *testing.T, teamName string) (http.Handler, *int32) {
	t.Helper()
	scheme := newServerTestScheme(t)
	k8s := fake.NewClientBuilder().WithScheme(scheme).WithObjects(
		&v1beta1.ExternalAgent{
			ObjectMeta: metav1.ObjectMeta{Name: "ext-w", Namespace: "ns"},
			Spec:       v1beta1.ExternalAgentSpec{Name: "ext-w", Team: teamName, Role: v1beta1.ExternalAgentRoleWorker},
		},
		&v1beta1.Team{
			ObjectMeta: metav1.ObjectMeta{Name: teamName, Namespace: "ns"},
			Spec:       v1beta1.TeamSpec{WorkerMembers: []v1beta1.TeamWorkerRef{{Name: "lead", Role: "team_leader"}}},
		},
	).Build()
	var calls int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		b, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		// Echo the forwarded body so the test can assert it survives intact.
		_ = json.NewEncoder(w).Encode(map[string]string{"ok": "true", "echo": string(b)})
	}))
	t.Cleanup(upstream.Close)
	rh := NewResourceHandler(k8s, "ns", nil, "", nil)
	return newTeamWriteProxy(rh, upstream.URL), &calls
}

func teamWriteRequest(method, team, body string) *http.Request {
	r := httptest.NewRequest(method, "/api/v1/teams/"+team, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if team != "" {
		r.SetPathValue("name", team)
	}
	return r
}

func TestTeamWriteProxyRejectsDanglingExternalAgent(t *testing.T) {
	h, calls := newTeamWriteProxyKit(t, "team1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, teamWriteRequest(http.MethodPut, "team1", `{"externalAgentMembers":[{"name":"ghost","role":"worker"}]}`))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "does not exist") {
		t.Fatalf("body = %s", rec.Body.String())
	}
	if atomic.LoadInt32(calls) != 0 {
		t.Fatalf("upstream was called %d times", *calls)
	}
}

func TestTeamWriteProxyForwardsValidExternalAgent(t *testing.T) {
	h, calls := newTeamWriteProxyKit(t, "team1")
	body := `{"externalAgentMembers":[{"name":"ext-w","role":"worker"}]}`
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, teamWriteRequest(http.MethodPut, "team1", body))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if atomic.LoadInt32(calls) != 1 {
		t.Fatalf("upstream calls = %d", *calls)
	}
	var out struct {
		OK   string `json:"ok"`
		Echo string `json:"echo"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode upstream response: %v", err)
	}
	if out.Echo != body {
		t.Fatalf("forwarded body = %q", out.Echo)
	}
}

func TestTeamWriteProxyForwardsWritesWithoutRoster(t *testing.T) {
	h, calls := newTeamWriteProxyKit(t, "team1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, teamWriteRequest(http.MethodPut, "team1", `{"description":"d"}`))
	if rec.Code != http.StatusOK || atomic.LoadInt32(calls) != 1 {
		t.Fatalf("status = %d calls = %d", rec.Code, *calls)
	}
	// POST with a roster validates against the body's team name.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, teamWriteRequest(http.MethodPost, "", `{"name":"team1","externalAgentMembers":[{"name":"ghost","role":"worker"}]}`))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("post status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestTeamWriteProxyForwardsMalformedBody(t *testing.T) {
	h, calls := newTeamWriteProxyKit(t, "team1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, teamWriteRequest(http.MethodPut, "team1", `{"externalAgentMembers":`))
	if rec.Code != http.StatusOK || atomic.LoadInt32(calls) != 1 {
		t.Fatalf("status = %d calls = %d", rec.Code, *calls)
	}
}
