package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	authpkg "github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/auth"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/taskforge"
)

// templateRoutesUpstream echoes the internal path, like gateway_test's
// newTestGateway, and answers the health probe with ok.
func templateRoutesGateway(t *testing.T) (*taskforge.Gateway, *httptest.Server) {
	t.Helper()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/internal/v1/healthz" {
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"path": r.URL.Path})
	}))
	client, err := taskforge.NewClient(upstream.URL, "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	g := taskforge.NewGateway(client)
	if g == nil {
		t.Fatal("NewGateway returned nil")
	}
	return g, upstream
}

func TestRegisterTaskForgeTemplateRoutes(t *testing.T) {
	gw, upstream := templateRoutesGateway(t)
	defer upstream.Close()
	mux := http.NewServeMux()
	mw := authpkg.NewMiddleware(&alwaysAdminAuth{}, nil, authpkg.NewAuthorizer(), nil, "default")
	registerTaskForgeTemplateRoutes(mux, mw, gw, "")

	cases := []struct{ method, target, wantPath string }{
		{"GET", "/api/v1/workflows/templates", "/internal/v1/workflows/templates"},
		{"POST", "/api/v1/workflows/templates", "/internal/v1/workflows/templates"},
		{"GET", "/api/v1/workflows/templates/t1/versions/v2", "/internal/v1/workflows/templates/t1/versions/v2"},
		{"POST", "/api/v1/workflows/templates/t1/publish", "/internal/v1/workflows/templates/t1/publish"},
		// T-59 instantiate: external face forwards to the service pin
		// endpoint; unregistered it 404s on the controller mux.
		{"POST", "/api/v1/workflows/p1/instantiate", "/internal/v1/workflows/p1/instantiate"},
		{"GET", "/api/v1/templates/t1/versions", "/internal/v1/templates/t1/versions"},
		{"GET", "/api/v1/templates/t1/versions/v2/diff", "/internal/v1/templates/t1/versions/v2/diff"},
		{"POST", "/api/v1/templates/t1/versions/v2/restore-draft", "/internal/v1/templates/t1/versions/v2/restore-draft"},
		{"GET", "/api/v1/templates/t1/versions/v2", "/internal/v1/workflows/templates/t1/versions/v2"},
		// Per-human project organization (no legacy owner): the workbench
		// syncs groups via these; unregistered they 404 -> local-only fallback.
		{"GET", "/api/v1/project-org", "/internal/v1/project-org"},
		{"PUT", "/api/v1/project-org", "/internal/v1/project-org"},
		// T-59 service project creation (distinct alias: the canonical
		// POST /api/v1/projects stays with the legacy handler).
		{"POST", "/api/v1/taskforge/projects", "/internal/v1/projects"},
		// T-59 workflow read/sync + legacy import (gateway forwards
		// existed, outer registration was missing -> mux 404).
		{"GET", "/api/v1/workflows/w1", "/internal/v1/workflows/w1"},
		{"POST", "/api/v1/workflows/w1/sync", "/internal/v1/workflows/w1/sync"},
		{"POST", "/api/v1/imports/legacy", "/internal/v1/imports/legacy"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.target, nil)
		req.Header.Set("Authorization", "Bearer sa-token")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s: status = %d %s", tc.method, tc.target, rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out["path"] != tc.wantPath {
			t.Fatalf("%s %s: upstream saw %+v (err %v)", tc.method, tc.target, out, err)
		}
	}
}

func TestRegisterTaskForgeTemplateRoutesNilGateway(t *testing.T) {
	mux := http.NewServeMux()
	mw := authpkg.NewMiddleware(&alwaysAdminAuth{}, nil, authpkg.NewAuthorizer(), nil, "default")
	registerTaskForgeTemplateRoutes(mux, mw, nil, "")
	req := httptest.NewRequest(http.MethodGet, "/api/v1/workflows/templates", nil)
	req.Header.Set("Authorization", "Bearer sa-token")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("nil gateway: status = %d, want 404", rec.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/project-org", nil)
	req.Header.Set("Authorization", "Bearer sa-token")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("nil gateway project-org: status = %d, want 404", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v1/taskforge/projects", nil)
	req.Header.Set("Authorization", "Bearer sa-token")
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("nil gateway taskforge/projects: status = %d, want 404", rec.Code)
	}
}

func TestRegisterTaskForgeTemplateRoutesUnauthenticated(t *testing.T) {
	gw, upstream := templateRoutesGateway(t)
	defer upstream.Close()
	mux := http.NewServeMux()
	mw := authpkg.NewMiddleware(&alwaysAdminAuth{}, nil, authpkg.NewAuthorizer(), nil, "default")
	registerTaskForgeTemplateRoutes(mux, mw, gw, "")
	req := httptest.NewRequest(http.MethodGet, "/api/v1/workflows/templates", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated: status = %d, want 401", rec.Code)
	}
}
