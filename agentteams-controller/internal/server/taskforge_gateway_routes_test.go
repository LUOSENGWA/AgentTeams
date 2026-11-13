package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	authpkg "github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/auth"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/taskforge"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestTaskForgeGatewayRouteRegistration(t *testing.T) {
	var gotPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/internal/v1/healthz" {
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
			return
		}
		gotPath = r.URL.Path
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	defer upstream.Close()
	client, err := taskforge.NewClient(upstream.URL, "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	gw := taskforge.NewGateway(client)

	k8s := fake.NewClientBuilder().WithScheme(newServerTestScheme(t)).Build()
	mw := authpkg.NewMiddleware(&alwaysAdminAuth{}, authpkg.NewCREnricher(k8s, "default"), authpkg.NewAuthorizer(), k8s, "default")
	srv := NewHTTPServer(":0", ServerDeps{Client: k8s, Namespace: "default", AuthMw: mw, TaskForgeGateway: gw})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks/t1/timeline", nil)
	req.Header.Set("Authorization", "Bearer sa-token")
	rec := httptest.NewRecorder()
	srv.Mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("gateway route = %d %s", rec.Code, rec.Body.String())
	}
	if gotPath != "/internal/v1/tasks/t1/timeline" {
		t.Fatalf("upstream path = %q", gotPath)
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/taskforge/tasks?project_uid=p1", nil)
	req.Header.Set("Authorization", "Bearer sa-token")
	rec = httptest.NewRecorder()
	srv.Mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || gotPath != "/internal/v1/tasks" {
		t.Fatalf("task list route = %d path=%q", rec.Code, gotPath)
	}
}

func TestTaskForgeTaskListCutover(t *testing.T) {
	var gotPath string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/internal/v1/healthz" {
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
			return
		}
		gotPath = r.URL.Path
		_ = json.NewEncoder(w).Encode(map[string]any{"tasks": []any{}})
	}))
	defer upstream.Close()
	client, err := taskforge.NewClient(upstream.URL, "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	k8s := fake.NewClientBuilder().WithScheme(newServerTestScheme(t)).Build()
	mw := authpkg.NewMiddleware(&alwaysAdminAuth{}, authpkg.NewCREnricher(k8s, "default"), authpkg.NewAuthorizer(), k8s, "default")
	srv := NewHTTPServer(":0", ServerDeps{Client: k8s, Namespace: "default", AuthMw: mw,
		TaskForgeGateway: taskforge.NewGateway(client), TaskForgeTaskListCutover: true})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks?project_uid=p1", nil)
	req.Header.Set("Authorization", "Bearer sa-token")
	rec := httptest.NewRecorder()
	srv.Mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || gotPath != "/internal/v1/tasks" {
		t.Fatalf("cutover list = %d path=%q", rec.Code, gotPath)
	}
}

func TestTaskForgeGatewayClosedByDefault(t *testing.T) {
	k8s := fake.NewClientBuilder().WithScheme(newServerTestScheme(t)).Build()
	mw := authpkg.NewMiddleware(&alwaysAdminAuth{}, authpkg.NewCREnricher(k8s, "default"), authpkg.NewAuthorizer(), k8s, "default")
	srv := NewHTTPServer(":0", ServerDeps{Client: k8s, Namespace: "default", AuthMw: mw})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks/t1/timeline", nil)
	req.Header.Set("Authorization", "Bearer sa-token")
	rec := httptest.NewRecorder()
	srv.Mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("closed gateway = %d, want 404", rec.Code)
	}
}
