package taskforge

import (
	"testing"
	"time"
)

func TestClaimsGolden(t *testing.T) {
	c := Claims{ActorType: ActorWorker, ActorID: "w-1", TeamID: "sysdev", RequestID: "req-1", TraceID: "trace-1", TokenJTI: "jti-1", IssuedAt: 1700000000}
	want := "v1\nworker\nw-1\n\nsysdev\nreq-1\ntrace-1\njti-1\n1700000000"
	if got := c.Canonical(); got != want {
		t.Fatalf("canonical = %q, want %q", got, want)
	}
	const secret = "0123456789abcdef"
	if got := Sign(secret, c); got != "ad393637eab80894b8b093b9f3871c80538c97ba401819378dfc81ad3c380323" {
		t.Fatalf("signature = %s", got)
	}
	if err := Verify(secret, c, Sign(secret, c), time.Unix(1700000000, 0)); err != nil {
		t.Fatal(err)
	}
	if err := Verify(secret, c, Sign(secret, c), time.Unix(1700000061, 0)); err != ErrClaimsExpired {
		t.Fatalf("expired = %v", err)
	}
	c.ActorID = "w-2"
	if err := Verify(secret, c, Sign(secret, Claims{ActorType: ActorWorker, ActorID: "w-1", TeamID: "sysdev", RequestID: "req-1", TraceID: "trace-1", TokenJTI: "jti-1", IssuedAt: 1700000000}), time.Unix(1700000000, 0)); err != ErrInvalidSignature {
		t.Fatalf("tampered = %v", err)
	}
	if err := (Claims{ActorType: ActorWorker, ActorID: "a\nb"}).Validate(); err == nil {
		t.Fatal("newline in claims accepted")
	}
}

func TestClaimsV1Canonical(t *testing.T) {
	c := Claims{Audience: "agentteams-service", ActorType: ActorWorker, ActorID: "w-1", ProjectUID: "01ARZ3NDEKTSV4RRFFQ69G5FAV", RequestID: "req-1", TraceID: "trace-1", TokenJTI: "jti-1", IssuedAt: 1700000000}
	want := "v1\nagentteams-service\nworker\nw-1\n\n\n01ARZ3NDEKTSV4RRFFQ69G5FAV\nreq-1\ntrace-1\njti-1\n1700000000"
	if got := c.Canonical(); got != want {
		t.Fatalf("canonical = %q, want %q", got, want)
	}
	const secret = "0123456789abcdef"
	if err := Verify(secret, c, Sign(secret, c), time.Unix(1700000000, 0)); err != nil {
		t.Fatal(err)
	}
	bad := c
	bad.Audience = "other-module"
	if err := Verify(secret, bad, Sign(secret, c), time.Unix(1700000000, 0)); err != ErrInvalidSignature {
		t.Fatalf("audience tamper = %v", err)
	}
	if !c.IsV1() || (Claims{}).IsV1() {
		t.Fatal("IsV1 misclassified")
	}
}
