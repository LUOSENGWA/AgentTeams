package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	authpkg "github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/auth"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/oss/ossfake"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/taskforge"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// TestTaskForgeOwnsProjectCreate pins the ownership rule: the gateway owns
// POST /api/v1/projects only when the dedicated cutover flag is on AND a
// gateway was constructed. Flag-only or gateway-only keeps the legacy
// handler (exactly one owner at all times).
func TestTaskForgeOwnsProjectCreate(t *testing.T) {
	client, err := taskforge.NewClient("http://127.0.0.1:1", "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	gw := taskforge.NewGateway(client)
	if gw == nil {
		t.Fatal("NewGateway returned nil")
	}
	for _, tc := range []struct {
		name string
		flag bool
		gw   *taskforge.Gateway
		want bool
	}{
		{"flag off, no gateway", false, nil, false},
		{"flag on, no gateway", true, nil, false},
		{"flag off, gateway", false, gw, false},
		{"flag on, gateway", true, gw, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deps := ServerDeps{TaskForgeProjectCreateCutover: tc.flag, TaskForgeGateway: tc.gw}
			if got := taskForgeOwnsProjectCreate(deps); got != tc.want {
				t.Fatalf("taskForgeOwnsProjectCreate = %v, want %v", got, tc.want)
			}
		})
	}
}

// projectCreateUpstream records forwarded calls and echoes the internal
// path with a 201, like the service create transaction's success shape.
func projectCreateUpstream(t *testing.T) (*httptest.Server, *atomic.Int32, *atomic.Value) {
	t.Helper()
	var calls atomic.Int32
	var lastPath atomic.Value
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/internal/v1/healthz" {
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
			return
		}
		calls.Add(1)
		lastPath.Store(r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"path": r.URL.Path})
	}))
	t.Cleanup(up.Close)
	return up, &calls, &lastPath
}

func projectCreateGateway(t *testing.T, up *httptest.Server) *taskforge.Gateway {
	t.Helper()
	client, err := taskforge.NewClient(up.URL, "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	g := taskforge.NewGateway(client)
	if g == nil {
		t.Fatal("NewGateway returned nil")
	}
	return g
}

func TestRegisterTaskForgeProjectCreate(t *testing.T) {
	up, calls, lastPath := projectCreateUpstream(t)
	gw := projectCreateGateway(t, up)
	mw := authpkg.NewMiddleware(&alwaysAdminAuth{}, nil, authpkg.NewAuthorizer(), nil, "default")

	t.Run("owned forwards to service create", func(t *testing.T) {
		mux := http.NewServeMux()
		registerTaskForgeProjectCreate(mux, mw, gw, "", true)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/projects", strings.NewReader(`{"title":"X"}`))
		req.Header.Set("Authorization", "Bearer sa-token")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		if got, _ := lastPath.Load().(string); got != "/internal/v1/projects" {
			t.Fatalf("upstream path = %q, want /internal/v1/projects", got)
		}
		if calls.Load() != 1 {
			t.Fatalf("upstream calls = %d, want 1", calls.Load())
		}
	})

	t.Run("not owned registers nothing", func(t *testing.T) {
		mux := http.NewServeMux()
		registerTaskForgeProjectCreate(mux, mw, gw, "", false)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/projects", strings.NewReader(`{"title":"X"}`))
		req.Header.Set("Authorization", "Bearer sa-token")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status=%d, want 404 (no registration)", rec.Code)
		}
	})

	t.Run("nil gateway registers nothing", func(t *testing.T) {
		mux := http.NewServeMux()
		registerTaskForgeProjectCreate(mux, mw, nil, "", true)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/projects", strings.NewReader(`{"title":"X"}`))
		req.Header.Set("Authorization", "Bearer sa-token")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status=%d, want 404 (no registration)", rec.Code)
		}
	})
}

// TestHTTPServer_ProjectCreateCutover verifies the http.go wiring end to
// end: with the cutover on and a gateway configured, the canonical
// POST /api/v1/projects reaches the service create transaction and the
// legacy OSS meta write does not happen; with the cutover off the legacy
// handler owns the route even when a gateway is configured.
func TestHTTPServer_ProjectCreateCutover(t *testing.T) {
	up, calls, lastPath := projectCreateUpstream(t)
	gw := projectCreateGateway(t, up)

	newServer := func(cutover bool) (*HTTPServer, *ossfake.Memory) {
		store := ossfake.NewMemory()
		k8s := fake.NewClientBuilder().WithScheme(newProjectTestScheme(t)).Build()
		mw := authpkg.NewMiddleware(&alwaysAdminAuth{}, authpkg.NewCREnricher(k8s, "default"), authpkg.NewAuthorizer(), k8s, "default")
		srv := NewHTTPServer(":0", ServerDeps{
			Client:                        k8s,
			Namespace:                     "default",
			OSS:                           &mcLikeOSS{Memory: store},
			AuthMw:                        mw,
			TaskForgeGateway:              gw,
			TaskForgeProjectCreateCutover: cutover,
		})
		return srv, store
	}

	doCreate := func(srv *HTTPServer) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/projects", strings.NewReader(`{"title":"Cutover"}`))
		req.Header.Set("Authorization", "Bearer sa-token")
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.Mux.ServeHTTP(rec, req)
		return rec
	}

	t.Run("cutover on: gateway owns create", func(t *testing.T) {
		before := calls.Load()
		srv, store := newServer(true)
		rec := doCreate(srv)
		if rec.Code != http.StatusCreated {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		if calls.Load() != before+1 {
			t.Fatalf("upstream calls %d -> %d, want +1", before, calls.Load())
		}
		if got, _ := lastPath.Load().(string); got != "/internal/v1/projects" {
			t.Fatalf("upstream path = %q, want /internal/v1/projects", got)
		}
		// The legacy handler must not have written a meta object.
		keys, err := store.ListObjects(t.Context(), "shared/projects/")
		if err != nil || len(keys) != 0 {
			t.Fatalf("legacy meta write happened under cutover: keys=%v err=%v", keys, err)
		}
	})

	t.Run("cutover off: legacy owns create", func(t *testing.T) {
		before := calls.Load()
		srv, store := newServer(false)
		rec := doCreate(srv)
		if rec.Code != http.StatusCreated {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		if calls.Load() != before {
			t.Fatalf("upstream called %d -> %d with cutover off", before, calls.Load())
		}
		var resp struct {
			ProjectID string `json:"project_id"`
			Status    string `json:"status"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp.ProjectID == "" || resp.Status != "active" {
			t.Fatalf("legacy create response = %s (err %v)", rec.Body.String(), err)
		}
		data, err := store.GetObject(t.Context(), "shared/projects/"+resp.ProjectID+"/meta.json")
		if err != nil {
			t.Fatalf("legacy meta not written: %v", err)
		}
		var meta map[string]any
		if err := json.Unmarshal(data, &meta); err != nil || meta["title"] != "Cutover" {
			t.Fatalf("meta = %v (err %v)", meta, err)
		}
	})
}
