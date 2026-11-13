//go:build integration

package taskforge

import (
	"context"
	"sync"
	"testing"
	"time"
)

func TestTaskQueries(t *testing.T) {
	store, db := tempStore(t)
	ctx := context.Background()
	const project = "01PROJECTTASKQUERIES000001"
	seedProject(t, db, project, "active")
	store.Now = func() time.Time { return time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC) }

	for _, id := range []string{"q-1", "q-2"} {
		if _, err := store.CreateTask(ctx, CreateTaskInput{ID: id, ProjectUID: project, Title: id, ActorType: "human", ActorID: "h1"}); err != nil {
			t.Fatalf("create %s: %v", id, err)
		}
	}
	if _, err := store.Transition(ctx, TransitionInput{TaskID: "q-1", Action: "cancel", ActorType: "human", ActorID: "h1"}); err != nil {
		t.Fatalf("cancel: %v", err)
	}

	all, err := store.ListTasks(ctx, project, "", 10)
	if err != nil || len(all) != 2 {
		t.Fatalf("list all = %d err=%v", len(all), err)
	}
	cancelled, err := store.ListTasks(ctx, project, "cancelled", 10)
	if err != nil || len(cancelled) != 1 || cancelled[0].ID != "q-1" {
		t.Fatalf("list cancelled = %+v err=%v", cancelled, err)
	}
	limited, err := store.ListTasks(ctx, project, "", 1)
	if err != nil || len(limited) != 1 {
		t.Fatalf("limit = %d err=%v", len(limited), err)
	}

	events, err := store.ListTaskEvents(ctx, "q-1", 0, 10)
	if err != nil || len(events) != 2 || events[0].Seq != 1 || events[1].Seq != 2 {
		t.Fatalf("events = %+v err=%v", events, err)
	}
	if events[1].Kind != "cancelled" || events[1].FromStatus != "planned" || events[1].ToStatus != "cancelled" {
		t.Fatalf("cancel event = %+v", events[1])
	}
	after, err := store.ListTaskEvents(ctx, "q-1", 1, 10)
	if err != nil || len(after) != 1 || after[0].Seq != 2 {
		t.Fatalf("after seq = %+v err=%v", after, err)
	}
}

func TestConcurrentClaim(t *testing.T) {
	store, db := tempStore(t)
	ctx := context.Background()
	const project = "01PROJECTCONCURRENTCLAIM01"
	seedProject(t, db, project, "active")
	store.Now = func() time.Time { return time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC) }
	if _, err := store.CreateTask(ctx, CreateTaskInput{ID: "race-1", ProjectUID: project, Title: "race", ActorType: "human", ActorID: "h1"}); err != nil {
		t.Fatalf("create: %v", err)
	}

	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := store.Transition(ctx, TransitionInput{TaskID: "race-1", Action: "claim", ActorType: "worker", ActorID: "w1", LeaseTTL: time.Minute})
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	var okCount, errCount int
	for err := range results {
		if err == nil {
			okCount++
		} else {
			errCount++
		}
	}
	if okCount != 1 || errCount != 1 {
		t.Fatalf("claims ok=%d err=%d", okCount, errCount)
	}
	task, err := store.GetTask(ctx, "race-1")
	if err != nil || task.Status != "in_progress" || task.Attempt != 1 {
		t.Fatalf("task = %+v err=%v", task, err)
	}
	events, err := store.ListTaskEvents(ctx, "race-1", 0, 10)
	if err != nil || len(events) != 2 {
		t.Fatalf("events = %+v err=%v", events, err)
	}
}
