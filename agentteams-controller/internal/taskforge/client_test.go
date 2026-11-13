package taskforge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

func TestClientHealthSignsHeaders(t *testing.T) {
	const secret = "0123456789abcdef"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := Claims{
			ActorType: ActorType(r.Header.Get("X-Atf-Actor-Type")), ActorID: r.Header.Get("X-Atf-Actor"),
			OnBehalfOf: r.Header.Get("X-Atf-On-Behalf-Of"), TeamID: r.Header.Get("X-Atf-Team"),
			RequestID: r.Header.Get("X-Request-Id"), TraceID: r.Header.Get("X-Trace-Id"),
			TokenJTI: r.Header.Get("X-Atf-Token-Jti"),
		}
		c.IssuedAt, _ = strconv.ParseInt(r.Header.Get("X-Atf-Issued-At"), 10, 64)
		if err := Verify(secret, c, r.Header.Get("X-Atf-Signature"), time.Now()); err != nil {
			t.Errorf("verify: %v", err)
			http.Error(w, "bad signature", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	}))
	defer srv.Close()
	client, err := NewClient(srv.URL, secret)
	if err != nil {
		t.Fatal(err)
	}
	cl := Claims{ActorType: ActorHuman, ActorID: "h-1", TeamID: "t-1", RequestID: "req", TraceID: "trace", TokenJTI: "jti", IssuedAt: time.Now().Unix()}
	got, err := client.Health(context.Background(), cl)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "ok" {
		t.Fatalf("health = %+v", got)
	}
}
