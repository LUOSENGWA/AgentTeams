package task

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func signedHeaders(secret string, c Claims) http.Header {
	h := http.Header{}
	h.Set("X-Atf-Actor-Type", c.ActorType)
	h.Set("X-Atf-Actor", c.ActorID)
	h.Set("X-Atf-On-Behalf-Of", c.OnBehalfOf)
	h.Set("X-Atf-Team", c.TeamID)
	h.Set("X-Request-Id", c.RequestID)
	h.Set("X-Trace-Id", c.TraceID)
	h.Set("X-Atf-Token-Jti", c.TokenJTI)
	h.Set("X-Atf-Issued-At", "1700000000")
	h.Set("X-Atf-Signature", Sign(secret, c))
	return h
}

func TestClaimsGuard(t *testing.T) {
	secret := "s3cret"
	now := time.Unix(1700000000, 0)
	c := Claims{ActorType: "worker", ActorID: "w1", TeamID: "team-a", RequestID: "req-1", IssuedAt: 1700000000}
	ok := ClaimsGuard(secret, func() time.Time { return now }, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header = signedHeaders(secret, c)
	rec := httptest.NewRecorder()
	ok.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("valid claims status = %d", rec.Code)
	}

	bad := signedHeaders(secret, c)
	bad.Set("X-Atf-Signature", "00")
	rec = httptest.NewRecorder()
	ok.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil).WithContext(req.Context()))
	// rebuild request with bad headers
	r2 := httptest.NewRequest(http.MethodGet, "/", nil)
	r2.Header = bad
	rec = httptest.NewRecorder()
	ok.ServeHTTP(rec, r2)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad signature status = %d", rec.Code)
	}

	old := Claims{ActorType: "worker", ActorID: "w1", IssuedAt: 1600000000}
	r3 := httptest.NewRequest(http.MethodGet, "/", nil)
	r3.Header = signedHeaders(secret, old)
	rec = httptest.NewRecorder()
	ok.ServeHTTP(rec, r3)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expired claims status = %d", rec.Code)
	}

	r4 := httptest.NewRequest(http.MethodGet, "/", nil)
	rec = httptest.NewRecorder()
	ok.ServeHTTP(rec, r4)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing claims status = %d", rec.Code)
	}
}
