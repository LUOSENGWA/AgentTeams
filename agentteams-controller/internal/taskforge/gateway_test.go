package taskforge

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func newTestGateway(t *testing.T, healthy bool) (*Gateway, *httptest.Server) {
	t.Helper()
	var gotPath, gotQuery string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/internal/v1/healthz" {
			if !healthy {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
			return
		}
		gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
		_ = json.NewEncoder(w).Encode(map[string]any{"path": gotPath, "query": gotQuery})
	}))
	client, err := NewClient(upstream.URL, "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	g := NewGateway(client)
	g.Health.TTL = time.Minute
	return g, upstream
}

func TestGatewayRouteRewriteAndQuery(t *testing.T) {
	g, upstream := newTestGateway(t, true)
	defer upstream.Close()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks/t1/timeline?limit=5&project_uid=p1&evil=1", nil)
	req = req.WithContext(WithClaims(req.Context(), Claims{ActorType: ActorHuman, ActorID: "h1", IssuedAt: time.Now().Unix()}))
	rec := httptest.NewRecorder()
	g.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d %s", rec.Code, rec.Body.String())
	}
	var out map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out["path"] != "/internal/v1/tasks/t1/timeline" || out["query"] != "limit=5&project_uid=p1" {
		t.Fatalf("upstream saw %+v", out)
	}
}

func TestGatewayRejectsTraversalID(t *testing.T) {
	if resourceID.MatchString("..") || resourceID.MatchString(".") || resourceID.MatchString("-bad") {
		t.Fatal("resource id regex accepted a traversal/leading-punctuation id")
	}
	if !resourceID.MatchString("t1") || !resourceID.MatchString("A_b-1.2") {
		t.Fatal("resource id regex rejected a valid id")
	}
}

func TestGatewayMissingClaimsAndUnhealthy(t *testing.T) {
	g, upstream := newTestGateway(t, false)
	defer upstream.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/t1/claim", nil)
	rec := httptest.NewRecorder()
	g.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing claims = %d", rec.Code)
	}
	req = req.WithContext(WithClaims(req.Context(), Claims{ActorType: ActorWorker, ActorID: "w1", IssuedAt: time.Now().Unix()}))
	rec = httptest.NewRecorder()
	g.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") != "5" {
		t.Fatalf("unhealthy = %d retry=%q", rec.Code, rec.Header().Get("Retry-After"))
	}
}

func TestGatewayStatus(t *testing.T) {
	g, upstream := newTestGateway(t, true)
	defer upstream.Close()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/runner-modules/taskforge/status", nil)
	rec := httptest.NewRecorder()
	g.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !json.Valid(rec.Body.Bytes()) {
		t.Fatalf("status = %d %s", rec.Code, rec.Body.String())
	}
}
