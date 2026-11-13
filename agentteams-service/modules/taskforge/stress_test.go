//go:build integration

package taskforge

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestConcurrentClaimMany: 10 tasks x 8 claimers; every task has exactly one
// winner, attempt=1, and 2 events (created + claimed).
func TestConcurrentClaimMany(t *testing.T) {
	store, db := tempStore(t)
	ctx := context.Background()
	const project = "01PROJECTSTRESSCLAIM000001"
	seedProject(t, db, project, "active")
	store.Now = func() time.Time { return time.Date(2026, 11, 13, 14, 0, 0, 0, time.UTC) }

	const tasks = 10
	for i := 0; i < tasks; i++ {
		id := "stress-" + string(rune('a'+i))
		if _, err := store.CreateTask(ctx, CreateTaskInput{ID: id, ProjectUID: project, Title: id, ActorType: "human", ActorID: "h1"}); err != nil {
			t.Fatalf("create %s: %v", id, err)
		}
	}
	var winners int64
	var wg sync.WaitGroup
	for i := 0; i < tasks; i++ {
		id := "stress-" + string(rune('a'+i))
		for j := 0; j < 8; j++ {
			wg.Add(1)
			go func(taskID string, n int) {
				defer wg.Done()
				_, err := store.Transition(ctx, TransitionInput{TaskID: taskID, Action: "claim", ActorType: "worker", ActorID: "w1", LeaseTTL: time.Minute})
				if err == nil {
					atomic.AddInt64(&winners, 1)
				}
			}(id, j)
		}
	}
	wg.Wait()
	if winners != tasks {
		t.Fatalf("winners = %d, want %d", winners, tasks)
	}
	for i := 0; i < tasks; i++ {
		id := "stress-" + string(rune('a'+i))
		task, err := store.GetTask(ctx, id)
		if err != nil || task.Status != "in_progress" || task.Attempt != 1 {
			t.Fatalf("%s = %+v err=%v", id, task, err)
		}
	}
	var events int
	if err := db.QueryRow("SELECT COUNT(*) FROM task_events WHERE task_id LIKE 'stress-%'").Scan(&events); err != nil {
		t.Fatalf("events: %v", err)
	}
	if events != tasks*2 {
		t.Fatalf("events = %d, want %d", events, tasks*2)
	}
}

// TestTwoDispatchers: SKIP LOCKED must let exactly one dispatcher claim the
// single due outbox row.
func TestTwoDispatchers(t *testing.T) {
	store, db := tempStore(t)
	ctx := context.Background()
	const project = "01PROJECTTWODISPATCH00001"
	seedProject(t, db, project, "active")
	if _, err := store.CreateTask(ctx, CreateTaskInput{ID: "disp-1", ProjectUID: project, Title: "D", ActorType: "human", ActorID: "h1"}); err != nil {
		t.Fatalf("create: %v", err)
	}
	p1, p2 := &fakePublisher{}, &fakePublisher{}
	d1 := &Dispatcher{DB: db, Publisher: p1, Lease: time.Minute}
	d2 := &Dispatcher{DB: db, Publisher: p2, Lease: time.Minute}
	var wg sync.WaitGroup
	results := make(chan DispatchResult, 2)
	for _, d := range []*Dispatcher{d1, d2} {
		wg.Add(1)
		go func(d *Dispatcher) {
			defer wg.Done()
			result, _ := d.RunOnce(ctx)
			results <- result
		}(d)
	}
	wg.Wait()
	close(results)
	total := 0
	for result := range results {
		total += result.Claimed
	}
	if total != 1 {
		t.Fatalf("claimed total = %d, want 1", total)
	}
	published := len(p1.events) + len(p2.events)
	if published != 1 {
		t.Fatalf("published = %d, want 1", published)
	}
}
