package taskforge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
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
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if out["version"] == "" || out["version"] == nil {
		t.Fatalf("status version = %v, want a build version", out["version"])
	}
	if out["protocol"] != "v1" || out["enabled"] != true {
		t.Fatalf("status = %v", out)
	}
}

func TestGatewayResponseHeaderHygiene(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/internal/v1/healthz" {
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
			return
		}
		w.Header().Set("ETag", "v1")
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		w.Header().Set("Set-Cookie", "tf=secret; Path=/")
		w.Header().Set("Location", "http://taskforge.internal:8099/elsewhere")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("WWW-Authenticate", "Basic realm=taskforge")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	defer upstream.Close()
	client, err := NewClient(upstream.URL, "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	g := NewGateway(client)
	g.Health.TTL = time.Minute
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks/t1", nil)
	req = req.WithContext(WithClaims(req.Context(), Claims{ActorType: ActorHuman, ActorID: "h1", IssuedAt: time.Now().Unix()}))
	rec := httptest.NewRecorder()
	g.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d %s", rec.Code, rec.Body.String())
	}
	for _, h := range []string{"Set-Cookie", "Location", "X-Frame-Options", "Access-Control-Allow-Origin", "WWW-Authenticate"} {
		if v := rec.Header().Get(h); v != "" {
			t.Fatalf("%s leaked to the caller: %q", h, v)
		}
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("cache-control = %q, want no-store", got)
	}
	if rec.Header().Get("ETag") != "v1" || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("useful headers dropped: %v", rec.Header())
	}
}

func TestGatewayDecideApproval(t *testing.T) {
	g, upstream := newTestGateway(t, true)
	defer upstream.Close()
	claims := WithClaims(context.TODO(), Claims{ActorType: ActorHuman, ActorID: "h1", IssuedAt: time.Now().Unix()})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/approvals/a1", nil)
	req = req.WithContext(claims)
	rec := httptest.NewRecorder()
	g.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing decide suffix = %d, want 404", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v1/approvals/..:decide", nil)
	req = req.WithContext(claims)
	rec = httptest.NewRecorder()
	g.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("bad approval id = %d, want 400", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v1/approvals/a1:decide", nil)
	req = req.WithContext(claims)
	rec = httptest.NewRecorder()
	g.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("decide = %d %s", rec.Code, rec.Body.String())
	}
	var out map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out["path"] != "/internal/v1/approvals/a1:decide" {
		t.Fatalf("upstream path = %q", out["path"])
	}
}

func TestGatewayBodyCaps(t *testing.T) {
	g, upstream := newTestGateway(t, true)
	defer upstream.Close()
	claims := WithClaims(context.TODO(), Claims{ActorType: ActorWorker, ActorID: "w1", IssuedAt: time.Now().Unix()})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/tasks/t1/claim", strings.NewReader(strings.Repeat("x", 1<<20)))
	req = req.WithContext(claims)
	rec := httptest.NewRecorder()
	g.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("1 MiB body = %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodPost, "/api/v1/tasks/t1/claim", strings.NewReader(strings.Repeat("x", 1<<20+1)))
	req = req.WithContext(claims)
	rec = httptest.NewRecorder()
	g.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("1 MiB+1 body = %d, want 413", rec.Code)
	}
}

func TestGatewayUpstreamErrorMapping(t *testing.T) {
	var empty bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/internal/v1/healthz" {
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
			return
		}
		w.WriteHeader(http.StatusNotFound)
		if !empty {
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": "not_found"}})
		}
	}))
	defer upstream.Close()
	client, err := NewClient(upstream.URL, "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	g := NewGateway(client)
	g.Health.TTL = time.Minute
	claims := WithClaims(context.TODO(), Claims{ActorType: ActorHuman, ActorID: "h1", IssuedAt: time.Now().Unix()})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks/t1", nil)
	req = req.WithContext(claims)
	rec := httptest.NewRecorder()
	g.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("json 404 = %d, want 404", rec.Code)
	}
	empty = true
	req = httptest.NewRequest(http.MethodGet, "/api/v1/tasks/t1", nil)
	req = req.WithContext(claims)
	rec = httptest.NewRecorder()
	g.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("empty 404 = %d, want 502", rec.Code)
	}
}

func TestGatewayResponseCap(t *testing.T) {
	big := make([]byte, 8<<20+1)
	for i := range big {
		big[i] = 'x'
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/internal/v1/healthz" {
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
			return
		}
		_, _ = w.Write(big)
	}))
	defer upstream.Close()
	client, err := NewClient(upstream.URL, "0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	g := NewGateway(client)
	g.Health.TTL = time.Minute
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks/t1", nil)
	req = req.WithContext(WithClaims(req.Context(), Claims{ActorType: ActorHuman, ActorID: "h1", IssuedAt: time.Now().Unix()}))
	rec := httptest.NewRecorder()
	g.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("8 MiB+1 response = %d, want 502", rec.Code)
	}
}
