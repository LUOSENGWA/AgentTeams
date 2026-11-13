//go:build integration

package integration

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/modules/resources"
)

// TestConcurrentCreates exercises the pool + per-create transactions with
// distinct names: every create must commit its row, outbox event and audit
// row, with no cross-transaction leakage.
func TestConcurrentCreates(t *testing.T) {
	h := newHarness(t)
	const n = 20
	ctx := context.Background()

	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			name := fmt.Sprintf("conc-%02d", i)
			_, err := h.store.Create(ctx, worker(name), meta("worker.create"))
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent create: %v", err)
		}
	}

	rows, err := h.store.List(ctx, resources.ListFilter{})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(rows) != n {
		t.Fatalf("rows = %d, want %d", len(rows), n)
	}
	if got := h.count(t, "ops.outbox"); got != n {
		t.Fatalf("outbox = %d, want %d", got, n)
	}
	if got := h.count(t, "ops.audit_events"); got != n {
		t.Fatalf("audit = %d, want %d", got, n)
	}
}

// TestOptimisticLockRace races two UpdateSpec calls on the same version.
// Exactly one wins; the loser gets ErrConflict and must leave no outbox or
// audit trace of its own.
func TestOptimisticLockRace(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if _, err := h.store.Create(ctx, worker("race-w"), meta("worker.create")); err != nil {
		t.Fatalf("create: %v", err)
	}

	base := worker("race-w").Spec()
	a, b := base, base
	a.Model = "model-a"
	b.Model = "model-b"

	type result struct {
		err error
	}
	results := make(chan result, 2)
	var wg sync.WaitGroup
	for _, spec := range []resources.Spec{a, b} {
		wg.Add(1)
		go func(spec resources.Spec) {
			defer wg.Done()
			_, err := h.store.UpdateSpec(ctx, "race-w", spec, 1, meta("worker.update"))
			results <- result{err: err}
		}(spec)
	}
	wg.Wait()
	close(results)

	var ok, conflict int
	for res := range results {
		switch {
		case res.err == nil:
			ok++
		case strings.Contains(res.err.Error(), resources.ErrConflict.Error()):
			conflict++
		default:
			t.Fatalf("unexpected error: %v", res.err)
		}
	}
	if ok != 1 || conflict != 1 {
		t.Fatalf("ok=%d conflict=%d, want 1/1", ok, conflict)
	}

	got, err := h.store.Get(ctx, "race-w")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Generation != 2 || got.Version != 2 {
		t.Fatalf("gen/ver = %d/%d, want 2/2", got.Generation, got.Version)
	}
	if got.Model != "model-a" && got.Model != "model-b" {
		t.Fatalf("model = %q", got.Model)
	}
	// provision + exactly one update event.
	if n := h.count(t, "ops.outbox"); n != 2 {
		t.Fatalf("outbox = %d, want 2", n)
	}
}
