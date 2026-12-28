package task

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// T-55 G1 second question (option A): a signed X-Atf-Principal-UID is
// not a standing grant. The verifier re-checks the authoritative
// res.workers row on every request, and the 60s issued-at window bounds
// how long a signed claim can outlive a revocation. These tests pin the
// hook behaviour with a fake row check (no DB needed).

func verifierWithPrincipalCheck(check func(ctx context.Context, actorType, actorID, principalUID string) error) (*ClaimsVerifier, time.Time) {
	v, now := newV1Verifier()
	v.PrincipalCheck = check
	return v, now
}

func TestClaimsVerifierPrincipalDBRowCheck(t *testing.T) {
	var gotType, gotActor, gotUID string
	calls := 0
	check := func(_ context.Context, actorType, actorID, principalUID string) error {
		calls++
		gotType, gotActor, gotUID = actorType, actorID, principalUID
		return nil
	}
	v, now := verifierWithPrincipalCheck(check)
	c := ClaimsV1{
		Audience: "agentteams-service", ActorType: "worker", ActorID: "w-1", TeamID: "team-a",
		ProjectUID: "P", RequestID: "req-1", TokenJTI: "jti-db-1", IssuedAt: now.Unix(),
		PrincipalUID: workerUID,
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header = v1Headers("current-secret", c)
	if err := v.Verify(r); err != nil {
		t.Fatalf("live worker row claim rejected: %v", err)
	}
	if calls != 1 || gotType != "worker" || gotActor != "w-1" || gotUID != workerUID {
		t.Fatalf("principal check calls=%d type=%q actor=%q uid=%q", calls, gotType, gotActor, gotUID)
	}
}

func TestClaimsVerifierPrincipalRowMissingFailsClosed(t *testing.T) {
	// Revoked / deleted / re-issued worker: the DB row no longer matches.
	v, now := verifierWithPrincipalCheck(func(context.Context, string, string, string) error {
		return errors.New("no live workers row")
	})
	c := ClaimsV1{
		Audience: "agentteams-service", ActorType: "worker", ActorID: "w-1", TeamID: "team-a",
		ProjectUID: "P", RequestID: "req-1", TokenJTI: "jti-db-2", IssuedAt: now.Unix(),
		PrincipalUID: workerUID,
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header = v1Headers("current-secret", c)
	if err := v.Verify(r); !errors.Is(err, ErrClaims) {
		t.Fatalf("missing-row principal error = %v, want ErrClaims", err)
	}
	// DB error must also fail closed (not fall through to signature-only).
	v2, now2 := verifierWithPrincipalCheck(func(context.Context, string, string, string) error {
		return errors.New("db unavailable")
	})
	c2 := c
	c2.TokenJTI = "jti-db-3"
	c2.IssuedAt = now2.Unix()
	r2 := httptest.NewRequest(http.MethodGet, "/", nil)
	r2.Header = v1Headers("current-secret", c2)
	if err := v2.Verify(r2); !errors.Is(err, ErrClaims) {
		t.Fatalf("db-error principal error = %v, want ErrClaims", err)
	}
}

func TestClaimsVerifierPrincipalNonWorkerRejected(t *testing.T) {
	called := false
	v, now := verifierWithPrincipalCheck(func(context.Context, string, string, string) error {
		called = true
		return nil
	})
	c := ClaimsV1{
		Audience: "agentteams-service", ActorType: "human", ActorID: "h-1", TeamID: "team-a",
		ProjectUID: "P", RequestID: "req-1", TokenJTI: "jti-db-4", IssuedAt: now.Unix(),
		PrincipalUID: workerUID, Human: true,
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header = v1Headers("current-secret", c)
	if err := v.Verify(r); !errors.Is(err, ErrClaims) {
		t.Fatalf("non-worker principal error = %v, want ErrClaims", err)
	}
	if called {
		t.Fatal("principal check must not run for non-worker actors")
	}
}

func TestClaimsVerifierPrincipalNoPrincipalSkipsCheck(t *testing.T) {
	called := false
	v, now := verifierWithPrincipalCheck(func(context.Context, string, string, string) error {
		called = true
		return errors.New("should not be called")
	})
	c := ClaimsV1{
		Audience: "agentteams-service", ActorType: "worker", ActorID: "w-1", TeamID: "team-a",
		ProjectUID: "P", RequestID: "req-1", TokenJTI: "jti-db-5", IssuedAt: now.Unix(),
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header = v1Headers("current-secret", c)
	if err := v.Verify(r); err != nil {
		t.Fatalf("principal-less worker claim rejected: %v", err)
	}
	if called {
		t.Fatal("principal check ran for a claim without a principal")
	}
}

func TestClaimsVerifierV0PrincipalDBRowCheck(t *testing.T) {
	called := 0
	v, now := verifierWithPrincipalCheck(func(context.Context, string, string, string) error {
		called++
		return nil
	})
	c := Claims{
		ActorType: "worker", ActorID: "w-1", TeamID: "team-a",
		RequestID: "req-1", TraceID: "trace-1", TokenJTI: "jti-db-6", IssuedAt: now.Unix(),
		PrincipalUID: workerUID,
	}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header = signedHeaders("current-secret", c)
	if err := v.Verify(r); err != nil {
		t.Fatalf("v0 live-row principal rejected: %v", err)
	}
	if called != 1 {
		t.Fatalf("v0 principal check calls = %d, want 1", called)
	}
	v2, now2 := verifierWithPrincipalCheck(func(context.Context, string, string, string) error {
		return errors.New("row gone")
	})
	c2 := c
	c2.TokenJTI = "jti-db-7"
	c2.IssuedAt = now2.Unix()
	r2 := httptest.NewRequest(http.MethodGet, "/", nil)
	r2.Header = signedHeaders("current-secret", c2)
	if err := v2.Verify(r2); !errors.Is(err, ErrClaims) {
		t.Fatalf("v0 missing-row principal error = %v, want ErrClaims", err)
	}
}

func TestClaimsWindow60sBoundsRevocation(t *testing.T) {
	// Even with a live DB row, a claim issued 61s ago is outside the
	// window; one issued 60s ago is still inside. This is the bound on
	// how long a signed claim can outlive a row revocation.
	v, now := verifierWithPrincipalCheck(func(context.Context, string, string, string) error { return nil })
	base := ClaimsV1{
		Audience: "agentteams-service", ActorType: "worker", ActorID: "w-1", TeamID: "team-a",
		ProjectUID: "P", RequestID: "req-1", PrincipalUID: workerUID,
	}
	old := base
	old.TokenJTI = "jti-win-61"
	old.IssuedAt = now.Add(-61 * time.Second).Unix()
	rOld := httptest.NewRequest(http.MethodGet, "/", nil)
	rOld.Header = v1Headers("current-secret", old)
	if err := v.Verify(rOld); !errors.Is(err, ErrClaimsExpired) {
		t.Fatalf("61s-old claim error = %v, want ErrClaimsExpired", err)
	}
	edge := base
	edge.TokenJTI = "jti-win-60"
	edge.IssuedAt = now.Add(-60 * time.Second).Unix()
	rEdge := httptest.NewRequest(http.MethodGet, "/", nil)
	rEdge.Header = v1Headers("current-secret", edge)
	if err := v.Verify(rEdge); err != nil {
		t.Fatalf("60s-old claim rejected: %v", err)
	}
}
