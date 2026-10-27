package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	authpkg "github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/auth"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// pluginsTestUpstream records the proxied call and replays a canned
// response (one worker's qwenpaw app GET /api/plugins).
type pluginsTestUpstream struct {
	method, path string
	dialed       bool
	status       int
	response     string
}

func (u *pluginsTestUpstream) server(t *testing.T) *httptest.Server {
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

// newTestWorkerPluginsProxy builds the proxy over a fake K8s client
// (given teams and workers) whose worker URL points at the given httptest
// server (mimicking one worker's qwenpaw app).
func newTestWorkerPluginsProxy(t *testing.T, kubeMode string, ts *httptest.Server, objs ...runtime.Object) *workerPluginsProxy {
	t.Helper()
	k8s := fake.NewClientBuilder().WithScheme(newProjectTestScheme(t)).WithRuntimeObjects(objs...).Build()
	p := &workerPluginsProxy{
		rh:              NewResourceHandler(k8s, "default", nil, "", nil),
		kubeMode:        kubeMode,
		containerPrefix: "agentteams-worker-",
		http:            &http.Client{Timeout: workerPluginsProxyTimeout},
	}
	if ts != nil {
		p.workerBaseURL = func(string, map[string]string) string { return ts.URL }
	} else {
		p.workerBaseURL = p.defaultWorkerBaseURL
	}
	return p
}

// workerPluginsRequest builds a request with the path value the mux would
// set (name), so handler validation — not URL parsing — is what gets
// tested.
func workerPluginsRequest(name string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/workers/placeholder/plugins", nil)
	req.SetPathValue("name", name)
	return req
}

// TestWorkerPlugins_ForwardsVerbatim: a reader gets the worker's qwenpaw
// app GET /api/plugins response (its installed plugins) passed through
// verbatim — no re-wrapping of fields. The list carries metadata only, so
// every scoped reader is served the same array (the admin leg below).
func TestWorkerPlugins_ForwardsVerbatim(t *testing.T) {
	const payload = `[{"id":"teamharness","name":"TeamHarness","version":"0.3.0","enabled":true,"loaded":true,"plugin_type":"builtin","frontend_entry":"teamharness.py"}]`
	u := &pluginsTestUpstream{status: http.StatusOK, response: payload}
	p := newTestWorkerPluginsProxy(t, "embedded", u.server(t), checkpointTeamWithWorkers("team-a", "daily-carol")...)
	rec := httptest.NewRecorder()
	p.serve(rec, adminCaller(workerPluginsRequest("daily-carol")))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if u.method != http.MethodGet || u.path != "/api/plugins" {
		t.Fatalf("upstream=%s %s, want GET /api/plugins", u.method, u.path)
	}
	if rec.Body.String() != payload {
		t.Fatalf("body not verbatim:\n got %s\nwant %s", rec.Body.String(), payload)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("content-type=%q, want application/json", ct)
	}
}

// TestWorkerPlugins_KubeMode503: kube mode answers 503 BEFORE any worker
// lookup or dial (uniform, so worker existence cannot be probed).
func TestWorkerPlugins_KubeMode503(t *testing.T) {
	u := &pluginsTestUpstream{status: http.StatusOK, response: `[]`}
	p := newTestWorkerPluginsProxy(t, "kube", u.server(t), checkpointTeamWithWorkers("team-a", "daily-carol")...)
	rec := httptest.NewRecorder()
	p.serve(rec, adminCaller(workerPluginsRequest("daily-carol")))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d, want 503 in kube mode", rec.Code)
	}
	if u.dialed {
		t.Fatal("kube mode must not dial the worker")
	}
}

// TestWorkerPlugins_EntryPoint: the production wiring —
// ResourceHandler.WorkerPlugins honoring the mode argument with no
// test-only injection.
func TestWorkerPlugins_EntryPoint(t *testing.T) {
	k8s := fake.NewClientBuilder().WithScheme(newProjectTestScheme(t)).
		WithRuntimeObjects(checkpointTeamWithWorkers("team-a", "daily-carol")...).Build()
	handler := NewResourceHandler(k8s, "default", nil, "", nil).WorkerPlugins("kube", "agentteams-worker-")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, adminCaller(workerPluginsRequest("daily-carol")))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d, want 503 in kube mode", rec.Code)
	}
}

// TestWorkerPlugins_UnknownWorker404: an unknown worker hides as 404 (W8).
func TestWorkerPlugins_UnknownWorker404(t *testing.T) {
	p := newTestWorkerPluginsProxy(t, "embedded", nil, checkpointTeamWithWorkers("team-a", "daily-carol")...)
	rec := httptest.NewRecorder()
	p.serve(rec, adminCaller(workerPluginsRequest("ghost-worker")))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status=%d, want 404 for unknown worker", rec.Code)
	}
}

// TestWorkerPlugins_CrossTeam404: an out-of-scope caller (team leader or
// L2 human of another team) sees 404 — worker existence is not probeable
// (W8), and the worker is never dialed.
func TestWorkerPlugins_CrossTeam404(t *testing.T) {
	u := &pluginsTestUpstream{status: http.StatusOK, response: `[]`}
	p := newTestWorkerPluginsProxy(t, "embedded", u.server(t), checkpointTeamWithWorkers("alpha-team", "daily-carol")...)
	for _, caller := range []*authpkg.CallerIdentity{
		{Role: authpkg.RoleTeamLeader, Username: "beta-lead", Team: "beta-team"},
		{Role: authpkg.RoleHuman, Username: "bob", Teams: []string{"beta-team"}},
	} {
		rec := httptest.NewRecorder()
		p.serve(rec, withCaller(workerPluginsRequest("daily-carol"), caller))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("role=%s status=%d, want 404 for cross-team access (W8)", caller.Role, rec.Code)
		}
	}
	if u.dialed {
		t.Fatal("cross-team read must not dial the worker")
	}
}

// TestWorkerPlugins_L3ReadLeg: an L3 (worker-scoped) human may read
// exactly their assigned workers' plugin lists; any other worker hides as
// 404 (the channels proxy's read boundary).
func TestWorkerPlugins_L3ReadLeg(t *testing.T) {
	u := &pluginsTestUpstream{status: http.StatusOK, response: `[{"id":"teamharness","enabled":true}]`}
	p := newTestWorkerPluginsProxy(t, "embedded", u.server(t), checkpointTeamWithWorkers("team-a", "daily-carol", "other-worker")...)

	assigned := &authpkg.CallerIdentity{Role: authpkg.RoleHuman, Username: "viewer", AccessibleWorkers: []string{"daily-carol"}}
	rec := httptest.NewRecorder()
	p.serve(rec, withCaller(workerPluginsRequest("daily-carol"), assigned))
	if rec.Code != http.StatusOK {
		t.Fatalf("assigned L3 status=%d, want 200", rec.Code)
	}

	rec2 := httptest.NewRecorder()
	p.serve(rec2, withCaller(workerPluginsRequest("other-worker"), assigned))
	if rec2.Code != http.StatusNotFound {
		t.Fatalf("unassigned L3 status=%d, want 404", rec2.Code)
	}
}

// TestWorkerPlugins_RuntimeAware400: a non-qwenpaw worker is rejected 400
// and the worker upstream is never dialed (the plugin registry is
// qwenpaw-specific).
func TestWorkerPlugins_RuntimeAware400(t *testing.T) {
	u := &pluginsTestUpstream{status: http.StatusOK, response: `[]`}
	w := checkpointWorker("oc-worker")
	w.Spec.Runtime = "openclaw"
	p := newTestWorkerPluginsProxy(t, "embedded", u.server(t),
		checkpointTeam("team-a", "oc-worker"), w)
	rec := httptest.NewRecorder()
	p.serve(rec, adminCaller(workerPluginsRequest("oc-worker")))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d, want 400 for non-qwenpaw worker", rec.Code)
	}
	if !containsAll(rec.Body.String(), "only supported for qwenpaw") {
		t.Fatalf("body=%s, want qwenpaw-specific message", rec.Body.String())
	}
	if u.dialed {
		t.Fatal("non-qwenpaw worker must not be dialed")
	}
}

// TestWorkerPlugins_ScopeBeforeRuntime_CrossTeam404: an out-of-scope
// caller sees 404 (worker existence hidden) even for a non-qwenpaw
// worker — the runtime 400 must not leak worker type across the team
// boundary.
func TestWorkerPlugins_ScopeBeforeRuntime_CrossTeam404(t *testing.T) {
	u := &pluginsTestUpstream{status: http.StatusOK, response: `[]`}
	w := checkpointWorker("oc-worker")
	w.Spec.Runtime = "openclaw"
	p := newTestWorkerPluginsProxy(t, "embedded", u.server(t),
		checkpointTeam("team-a", "oc-worker"), w)
	rec := httptest.NewRecorder()
	req := withCaller(workerPluginsRequest("oc-worker"),
		&authpkg.CallerIdentity{Role: authpkg.RoleHuman, Username: "bob", Teams: []string{"team-b"}})
	p.serve(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status=%d, want 404 for cross-team caller (W8)", rec.Code)
	}
	if containsAll(rec.Body.String(), "only supported for qwenpaw") {
		t.Fatalf("body=%s, runtime guard must not leak across the scope boundary", rec.Body.String())
	}
}

// TestWorkerPlugins_UpstreamPassthrough: upstream 400/404/409/422 pass
// through verbatim (upstream detail is the contract — e.g. 404 = a
// QwenPaw build without the route, the version gate); any other status
// maps to 502.
func TestWorkerPlugins_UpstreamPassthrough(t *testing.T) {
	for _, tc := range []struct {
		upstream int
		want     int
	}{
		{http.StatusBadRequest, http.StatusBadRequest},
		{http.StatusNotFound, http.StatusNotFound},
		{http.StatusConflict, http.StatusConflict},
		{http.StatusUnprocessableEntity, http.StatusUnprocessableEntity},
		{http.StatusTeapot, http.StatusBadGateway},
		{http.StatusInternalServerError, http.StatusBadGateway},
	} {
		payload := `{"detail":"upstream says so"}`
		u := &pluginsTestUpstream{status: tc.upstream, response: payload}
		p := newTestWorkerPluginsProxy(t, "embedded", u.server(t), checkpointTeamWithWorkers("team-a", "daily-carol")...)
		rec := httptest.NewRecorder()
		p.serve(rec, adminCaller(workerPluginsRequest("daily-carol")))
		if rec.Code != tc.want {
			t.Fatalf("upstream=%d status=%d, want %d", tc.upstream, rec.Code, tc.want)
		}
		if tc.want != http.StatusBadGateway && rec.Body.String() != payload {
			t.Fatalf("upstream=%d body=%s, want verbatim %s", tc.upstream, rec.Body.String(), payload)
		}
	}
}
