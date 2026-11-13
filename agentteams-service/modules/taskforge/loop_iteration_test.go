//go:build integration

package taskforge

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestLoopIterations(t *testing.T) {
	store, db := tempStore(t)
	ctx := context.Background()
	const project = "01PROJECTLOOPITER00000001"
	seedProject(t, db, project, "active")
	now := time.Date(2026, 11, 13, 16, 0, 0, 0, time.UTC)
	store.Now = func() time.Time { return now }
	loop, err := store.CreateLoop(ctx, CreateLoopInput{
		TeamUID: "01TEAM00000000000000000001", ProjectUID: project, Name: "iter",
		Trigger: json.RawMessage(`{}`), MaxIterations: 2, ActorType: "human", ActorID: "h1",
	})
	if err != nil {
		t.Fatalf("loop: %v", err)
	}
	occurrence, err := store.TriggerLoop(ctx, loop.ID)
	if err != nil {
		t.Fatalf("trigger: %v", err)
	}
	claimed, err := store.ClaimLoopOccurrence(ctx, loop.ID, occurrence.ID, "worker", "w1", time.Minute)
	if err != nil || claimed.Status != "claimed" || claimed.Attempt != 1 {
		t.Fatalf("claim = %+v err=%v", claimed, err)
	}
	if _, err := store.ClaimLoopOccurrence(ctx, loop.ID, occurrence.ID, "worker", "w2", time.Minute); !errors.Is(err, ErrConflict) {
		t.Fatalf("live claim err = %v", err)
	}
	now = now.Add(2 * time.Minute)
	reclaimed, err := store.ClaimLoopOccurrence(ctx, loop.ID, occurrence.ID, "worker", "w2", time.Minute)
	if err != nil || reclaimed.Attempt != 2 {
		t.Fatalf("reclaim = %+v err=%v", reclaimed, err)
	}

	iteration, err := store.CreateLoopIteration(ctx, CreateIterationInput{
		LoopID: loop.ID, OccurrenceID: occurrence.ID,
		ExecutorType: "worker", ExecutorID: "w1", CriticType: "leader", CriticID: "l1",
		ActorType: "leader", ActorID: "l1",
	})
	if err != nil || iteration.N != 1 {
		t.Fatalf("iteration = %+v err=%v", iteration, err)
	}
	if _, err := store.CreateLoopIteration(ctx, CreateIterationInput{
		LoopID: loop.ID, OccurrenceID: occurrence.ID, ExecutorType: "worker", ExecutorID: "w1", CriticType: "worker", CriticID: "w1",
	}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("self-critic err = %v", err)
	}
	finished, err := store.FinishLoopIteration(ctx, loop.ID, iteration.ID, "achieved", "end", "done")
	if err != nil || finished.Status != "completed" || finished.ReviewVerdict != "achieved" || finished.NextAction != "end" {
		t.Fatalf("finish = %+v err=%v", finished, err)
	}
	if _, err := store.FinishLoopIteration(ctx, loop.ID, iteration.ID, "achieved", "end", "again"); !errors.Is(err, ErrConflict) {
		t.Fatalf("double finish err = %v", err)
	}
	list, err := store.ListLoopIterations(ctx, loop.ID, 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %+v err=%v", list, err)
	}
	if _, err := store.FinishLoopIteration(ctx, loop.ID, iteration.ID, "bogus", "end", ""); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("bad verdict err = %v", err)
	}
}
