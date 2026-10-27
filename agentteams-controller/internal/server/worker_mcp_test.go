package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	authpkg "github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/auth"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// mcpTestUpstream records the proxied call and replays a canned response
// (one worker's qwenpaw app GET /api/mcp).
type mcpTestUpstream struct {
	method, path string
	dialed       bool
	status       int
	response     string
}

func (u *mcpTestUpstream) server(t *testing.T) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.dialed = true
		u.method = r.Method
		u.path = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(u.status)
		_, _ = w.Write([]byte(u.response))
	}))
	t.Cleanup(ts.Close)
	return ts
}

// newTestWorkerMCPProxy builds the proxy over a fake K8s client (given
// teams and workers) whose worker URL points at the given httptest server
// (mimicking one worker's qwenpaw app).
func newTestWorkerMCPProxy(t *testing.T, kubeMode string, ts *httptest.Server, objs ...runtime.Object) *workerMCPProxy {
	t.Helper()
	k8s := fake.NewClientBuilder().WithScheme(newProjectTestScheme(t)).WithRuntimeObjects(objs...).Build()
	p := &workerMCPProxy{
		rh:              NewResourceHandler(k8s, "default", nil, "", nil),
		kubeMode:        kubeMode,
		containerPrefix: "agentteams-worker-",
		http:            &http.Client{Timeout: workerMCPProxyTimeout},
	}
	if ts != nil {
		p.workerBaseURL = func(string, map[string]string) string { return ts.URL }
	} else {
		p.workerBaseURL = p.defaultWorkerBaseURL
	}
	return p
}

// workerMCPRequest builds a request with the path value the mux would set
// (name), so handler validation — not URL parsing — is what gets tested.
func workerMCPRequest(name string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/workers/placeholder/mcp", nil)
	req.SetPathValue("name", name)
	return req
}

// TestWorkerMCP_ForwardsVerbatim: an L1 (admin) reader gets the worker's
// qwenpaw app GET /api/mcp response (its self-registered MCP servers)
// passed through verbatim — no re-wrapping of fields, no sanitization.
func TestWorkerMCP_ForwardsVerbatim(t *testing.T) {
	const payload = `[{"key":"teamharness","enabled":true}]`
	u := &mcpTestUpstream{status: http.StatusOK, response: payload}
	p := newTestWorkerMCPProxy(t, "embedded", u.server(t), checkpointTeamWithWorkers("team-a", "daily-carol")...)
	rec := httptest.NewRecorder()
	p.serve(rec, adminCaller(workerMCPRequest("daily-carol")))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if u.method != http.MethodGet || u.path != "/api/mcp" {
		t.Fatalf("upstream=%s %s, want GET /api/mcp", u.method, u.path)
	}
	if rec.Body.String() != payload {
		t.Fatalf("body not verbatim:\n got %s\nwant %s", rec.Body.String(), payload)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content-type=%q, want application/json", ct)
	}
}

// TestWorkerMCP_KubeMode503: kube mode answers 503 BEFORE any worker
// lookup or dial (uniform, so worker existence cannot be probed).
func TestWorkerMCP_KubeMode503(t *testing.T) {
	u := &mcpTestUpstream{status: http.StatusOK, response: `[]`}
	p := newTestWorkerMCPProxy(t, "kube", u.server(t), checkpointTeamWithWorkers("team-a", "daily-carol")...)
	rec := httptest.NewRecorder()
	p.serve(rec, adminCaller(workerMCPRequest("daily-carol")))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d, want 503 in kube mode", rec.Code)
	}
	if u.dialed {
		t.Fatal("kube mode must not dial the worker")
	}
}

// TestWorkerMCP_EntryPoint: the production wiring — ResourceHandler.WorkerMCP
// honoring the mode argument with no test-only injection.
func TestWorkerMCP_EntryPoint(t *testing.T) {
	k8s := fake.NewClientBuilder().WithScheme(newProjectTestScheme(t)).
		WithRuntimeObjects(checkpointTeamWithWorkers("team-a", "daily-carol")...).Build()
	handler := NewResourceHandler(k8s, "default", nil, "", nil).WorkerMCP("kube", "agentteams-worker-")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, adminCaller(workerMCPRequest("daily-carol")))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d, want 503 in kube mode", rec.Code)
	}
}

// TestWorkerMCP_UnknownWorker404: an unknown worker hides as 404 (W8).
func TestWorkerMCP_UnknownWorker404(t *testing.T) {
	p := newTestWorkerMCPProxy(t, "embedded", nil, checkpointTeamWithWorkers("team-a", "daily-carol")...)
	rec := httptest.NewRecorder()
	p.serve(rec, adminCaller(workerMCPRequest("ghost-worker")))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status=%d, want 404 for unknown worker", rec.Code)
	}
}

// TestWorkerMCP_CrossTeam404: an out-of-scope caller (team leader or L2
// human of another team) sees 404 — worker existence is not probeable
// (W8), and the worker is never dialed.
func TestWorkerMCP_CrossTeam404(t *testing.T) {
	u := &mcpTestUpstream{status: http.StatusOK, response: `[]`}
	p := newTestWorkerMCPProxy(t, "embedded", u.server(t), checkpointTeamWithWorkers("alpha-team", "daily-carol")...)
	for _, caller := range []*authpkg.CallerIdentity{
		{Role: authpkg.RoleTeamLeader, Username: "beta-lead", Team: "beta-team"},
		{Role: authpkg.RoleHuman, Username: "bob", Teams: []string{"beta-team"}},
	} {
		rec := httptest.NewRecorder()
		p.serve(rec, withCaller(workerMCPRequest("daily-carol"), caller))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("role=%s status=%d, want 404 for cross-team access (W8)", caller.Role, rec.Code)
		}
	}
	if u.dialed {
		t.Fatal("cross-team read must not dial the worker")
	}
}

// workerMCPStaticAuth resolves one fixed token to a fixed identity (test
// double for the SA TokenReview path).
type workerMCPStaticAuth struct {
	token string
	id    *authpkg.CallerIdentity
}

func (s *workerMCPStaticAuth) Authenticate(_ context.Context, token string) (*authpkg.CallerIdentity, error) {
	if token != s.token {
		return nil, errors.New("unknown token")
	}
	return s.id, nil
}

// TestWorkerMCP_HTTPOAuthChain exercises the full HTTP chain — bearer
// extraction, authentication, authorization, route registration — for the
// unauthorized outcomes (the handler tests above bypass authentication):
// no/invalid token → 401, and a worker-role token against ANOTHER worker
// → 403 (worker reads are self-only).
func TestWorkerMCP_HTTPOAuthChain(t *testing.T) {
	k8s := fake.NewClientBuilder().WithScheme(newProjectTestScheme(t)).
		WithRuntimeObjects(checkpointTeamWithWorkers("team-a", "daily-carol")...).Build()
	mw := authpkg.NewMiddleware(
		&workerMCPStaticAuth{token: "worker-token", id: &authpkg.CallerIdentity{
			Role: authpkg.RoleWorker, Username: "other-worker", WorkerName: "other-worker",
		}},
		nil,
		authpkg.NewAuthorizer(),
		k8s, "default",
	)
	srv := NewHTTPServer(":0", ServerDeps{
		Client:          k8s,
		Namespace:       "default",
		KubeMode:        "embedded",
		ContainerPrefix: "agentteams-worker-",
		AuthMw:          mw,
	})

	// No token -> 401.
	rec := httptest.NewRecorder()
	srv.Mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/workers/daily-carol/mcp", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: status=%d, want 401", rec.Code)
	}

	// Invalid token -> 401.
	bad := httptest.NewRequest(http.MethodGet, "/api/v1/workers/daily-carol/mcp", nil)
	bad.Header.Set("Authorization", "Bearer nope")
	rec2 := httptest.NewRecorder()
	srv.Mux.ServeHTTP(rec2, bad)
	if rec2.Code != http.StatusUnauthorized {
		t.Fatalf("bad token: status=%d, want 401", rec2.Code)
	}

	// Worker-role token against another worker -> 403 (self-only reads;
	// a worker never sees a foreign worker's MCP registry).
	self := httptest.NewRequest(http.MethodGet, "/api/v1/workers/daily-carol/mcp", nil)
	self.Header.Set("Authorization", "Bearer worker-token")
	rec3 := httptest.NewRecorder()
	srv.Mux.ServeHTTP(rec3, self)
	if rec3.Code != http.StatusForbidden {
		t.Fatalf("worker cross-target: status=%d, want 403", rec3.Code)
	}
}

// mcpSanitizePayload is a realistic MCP registry list carrying a NON-EMPTY
// credential in every documented location (env value, header value, URL
// userinfo) — the regression the security review asked for: none of these
// may appear in ANY non-L1 response, while the non-credential fields must
// survive.
const mcpSanitizePayload = `[
  {"key":"matrix","name":"Matrix","enabled":true,"transport":"stdio","command":"python","args":["-m","matrix"],"env":{"AGENTTEAMS_WORKER_MATRIX_TOKEN":"SENTINEL-matrix-token"},"headers":{"X-Api-Key":"SENTINEL-header-key"},"url":"http://bot:pass@mcp.example.com:9000/mcp"},
  {"key":"fs","name":"FS","enabled":false,"transport":"http","url":"https://mcp.example.com/sse"}
]`

// TestWorkerMCP_L3ReadSanitizesCredentials: L3 (worker-scoped) readers
// get the MCP array sanitized server-side — env/headers dropped, URL
// userinfo removed, every other field preserved (same boundary as the
// channels proxy's L3 read sanitization). L1 (admin) keeps the verbatim
// round-trip; L2 (team leader) is sanitized like L3 (field-by-field in
// TestWorkerMCP_L2LeaderSanitized).
func TestWorkerMCP_L3ReadSanitizesCredentials(t *testing.T) {
	u := &mcpTestUpstream{status: http.StatusOK, response: mcpSanitizePayload}
	p := newTestWorkerMCPProxy(t, "embedded", u.server(t), checkpointTeamWithWorkers("team-a", "daily-carol")...)

	// L3 reader (assigned worker): credentials gone, normal fields kept.
	l3 := &authpkg.CallerIdentity{Role: authpkg.RoleHuman, Username: "viewer", AccessibleWorkers: []string{"daily-carol"}}
	rec := httptest.NewRecorder()
	p.serve(rec, withCaller(workerMCPRequest("daily-carol"), l3))
	if rec.Code != http.StatusOK {
		t.Fatalf("L3 status=%d, want 200", rec.Code)
	}
	assertMCPBodySanitized(t, rec.Body.String(), "L3")

	// L1 (admin): verbatim round-trip.
	recA := httptest.NewRecorder()
	p.serve(recA, withCaller(workerMCPRequest("daily-carol"), &authpkg.CallerIdentity{Role: authpkg.RoleAdmin, Username: "admin"}))
	if recA.Code != http.StatusOK {
		t.Fatalf("admin status=%d, want 200", recA.Code)
	}
	if recA.Body.String() != mcpSanitizePayload {
		t.Fatalf("admin body not verbatim:\n got %s\nwant %s", recA.Body.String(), mcpSanitizePayload)
	}

	// L2 (team leader): sanitized like L3 — no credential may survive
	// (field-by-field coverage lives in TestWorkerMCP_L2LeaderSanitized).
	recL := httptest.NewRecorder()
	p.serve(recL, withCaller(workerMCPRequest("daily-carol"), &authpkg.CallerIdentity{Role: authpkg.RoleTeamLeader, Username: "team-a-lead", Team: "team-a"}))
	if recL.Code != http.StatusOK {
		t.Fatalf("leader status=%d, want 200", recL.Code)
	}
	if strings.Contains(recL.Body.String(), "SENTINEL-") {
		t.Fatalf("leader body leaked credentials: %s", recL.Body.String())
	}
}

// assertMCPBodySanitized checks a sanitized MCP registry response against
// mcpSanitizePayload: no credential-bearing field or value survives, and
// every non-credential field passes through intact.
func assertMCPBodySanitized(t *testing.T, body, what string) {
	t.Helper()
	for _, leaked := range []string{`"env"`, `"headers"`, "SENTINEL-matrix-token", "SENTINEL-header-key", "bot:pass@"} {
		if strings.Contains(body, leaked) {
			t.Fatalf("%s body leaked %s: %s", what, leaked, body)
		}
	}
	for _, kept := range []string{
		`"key":"matrix"`, `"name":"Matrix"`, `"enabled":true`, `"transport":"stdio"`,
		`"command":"python"`, `"args":["-m","matrix"]`, `"url":"http://mcp.example.com:9000/mcp"`,
		`"key":"fs"`, `"name":"FS"`, `"enabled":false`, `"transport":"http"`, `"url":"https://mcp.example.com/sse"`,
	} {
		if !strings.Contains(body, kept) {
			t.Fatalf("%s body lost non-credential field %s: %s", what, kept, body)
		}
	}
}

// TestWorkerMCP_L2LeaderSanitized: an L2 team-leader reader of its own
// team's worker gets the sanitized copy — env/headers dropped, URL
// userinfo removed, the non-credential fields intact. (The "what is
// declared" view stays available to L2 through the verbatim worker GET
// of spec.mcpServers.)
func TestWorkerMCP_L2LeaderSanitized(t *testing.T) {
	u := &mcpTestUpstream{status: http.StatusOK, response: mcpSanitizePayload}
	p := newTestWorkerMCPProxy(t, "embedded", u.server(t), checkpointTeamWithWorkers("team-a", "daily-carol")...)
	leader := &authpkg.CallerIdentity{Role: authpkg.RoleTeamLeader, Username: "team-a-lead", Team: "team-a"}
	rec := httptest.NewRecorder()
	p.serve(rec, withCaller(workerMCPRequest("daily-carol"), leader))
	if rec.Code != http.StatusOK {
		t.Fatalf("leader status=%d, want 200", rec.Code)
	}
	assertMCPBodySanitized(t, rec.Body.String(), "L2 leader")
}

// TestWorkerMCP_WorkerSASanitized: the worker's own service account
// reading its own registry gets the sanitized copy too — a worker SA
// must not see its own runtime-injected infrastructure credentials raw
// (env carries AGENTTEAMS_WORKER_MATRIX_TOKEN / fs access keys).
func TestWorkerMCP_WorkerSASanitized(t *testing.T) {
	u := &mcpTestUpstream{status: http.StatusOK, response: mcpSanitizePayload}
	p := newTestWorkerMCPProxy(t, "embedded", u.server(t), checkpointTeamWithWorkers("team-a", "daily-carol")...)
	self := &authpkg.CallerIdentity{Role: authpkg.RoleWorker, Username: "daily-carol", WorkerName: "daily-carol"}
	rec := httptest.NewRecorder()
	p.serve(rec, withCaller(workerMCPRequest("daily-carol"), self))
	if rec.Code != http.StatusOK {
		t.Fatalf("worker SA status=%d, want 200", rec.Code)
	}
	assertMCPBodySanitized(t, rec.Body.String(), "worker SA")
}

// TestWorkerMCP_L3MalformedUpstreamFailClosed: an L3 read of a 200 body
// that is not a valid JSON array fails closed to an empty array — the raw
// upstream text is never passed through to a non-L1 reader (same
// discipline as the channels proxy, which answers {} for a non-object).
// L1 (admin) keeps the verbatim pass-through.
func TestWorkerMCP_L3MalformedUpstreamFailClosed(t *testing.T) {
	const payload = `{"not":"an array" and not even json`
	u := &mcpTestUpstream{status: http.StatusOK, response: payload}
	p := newTestWorkerMCPProxy(t, "embedded", u.server(t), checkpointTeamWithWorkers("team-a", "daily-carol")...)

	l3 := &authpkg.CallerIdentity{Role: authpkg.RoleHuman, Username: "viewer", AccessibleWorkers: []string{"daily-carol"}}
	rec := httptest.NewRecorder()
	p.serve(rec, withCaller(workerMCPRequest("daily-carol"), l3))
	if rec.Code != http.StatusOK {
		t.Fatalf("L3 status=%d, want 200", rec.Code)
	}
	if rec.Body.String() != "[]" {
		t.Fatalf("L3 malformed body=%s, want [] (fail-closed)", rec.Body.String())
	}

	// L1 (admin): the raw upstream text is the contract for them.
	rec2 := httptest.NewRecorder()
	p.serve(rec2, withCaller(workerMCPRequest("daily-carol"), &authpkg.CallerIdentity{Role: authpkg.RoleAdmin, Username: "admin"}))
	if rec2.Code != http.StatusOK {
		t.Fatalf("admin status=%d, want 200", rec2.Code)
	}
	if rec2.Body.String() != payload {
		t.Fatalf("admin body not verbatim: %s", rec2.Body.String())
	}

	// L2 (team leader): the malformed body fails closed to [] for them
	// too — an unparseable upstream cannot be proven credential-free.
	rec3 := httptest.NewRecorder()
	p.serve(rec3, withCaller(workerMCPRequest("daily-carol"), &authpkg.CallerIdentity{Role: authpkg.RoleTeamLeader, Username: "team-a-lead", Team: "team-a"}))
	if rec3.Code != http.StatusOK {
		t.Fatalf("leader status=%d, want 200", rec3.Code)
	}
	if rec3.Body.String() != "[]" {
		t.Fatalf("leader malformed body=%s, want [] (fail-closed)", rec3.Body.String())
	}
}
