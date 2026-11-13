//go:build integration

package taskforge

import (
	"context"
	"errors"
	"testing"
	"time"
)

type fakePublisher struct {
	calls  int
	fail   bool
	events []OutboxEvent
}

func (f *fakePublisher) Publish(_ context.Context, event OutboxEvent) error {
	f.calls++
	if f.fail {
		return errors.New("publish boom")
	}
	f.events = append(f.events, event)
	return nil
}

func TestOutboxDispatcher(t *testing.T) {
	store, db := tempStore(t)
	ctx := context.Background()
	const project = "01PROJECTOUTBOX00000000001"
	seedProject(t, db, project, "active")
	now := time.Date(2026, 11, 13, 11, 0, 0, 0, time.UTC)
	store.Now = func() time.Time { return now }
	if _, err := store.CreateTask(ctx, CreateTaskInput{ID: "outbox-1", ProjectUID: project, Title: "O1", ActorType: "human", ActorID: "h1"}); err != nil {
		t.Fatalf("create: %v", err)
	}

	publisher := &fakePublisher{}
	dispatcher := &Dispatcher{
		DB: db, Publisher: publisher, Now: func() time.Time { return now },
		Lease: time.Minute, MaxAttempts: 2, BaseBackoff: 10 * time.Second, MaxBackoff: time.Minute,
	}
	result, err := dispatcher.RunOnce(ctx)
	if err != nil || result.Claimed != 1 || result.Published != 1 {
		t.Fatalf("success run = %+v err=%v", result, err)
	}
	if len(publisher.events) != 1 || publisher.events[0].EventType != "created" {
		t.Fatalf("published = %+v", publisher.events)
	}
	var status string
	var attempts int
	if err := db.QueryRow("SELECT status, attempts FROM outbox WHERE task_id = 'outbox-1'").Scan(&status, &attempts); err != nil {
		t.Fatalf("read published: %v", err)
	}
	if status != "published" || attempts != 1 {
		t.Fatalf("published row = %s/%d", status, attempts)
	}

	// A second task exercises retry then dead.
	if _, err := store.CreateTask(ctx, CreateTaskInput{ID: "outbox-2", ProjectUID: project, Title: "O2", ActorType: "human", ActorID: "h1"}); err != nil {
		t.Fatalf("create 2: %v", err)
	}
	publisher.fail = true
	result, err = dispatcher.RunOnce(ctx)
	if err != nil || result.Claimed != 1 || result.Failed != 1 || result.Dead != 0 {
		t.Fatalf("first fail = %+v err=%v", result, err)
	}
	var nextAttempt time.Time
	if err := db.QueryRow("SELECT status, attempts, next_attempt_at, COALESCE(last_error,'') FROM outbox WHERE task_id = 'outbox-2'").
		Scan(&status, &attempts, &nextAttempt, new(string)); err != nil {
		t.Fatalf("read retry: %v", err)
	}
	if status != "pending" || attempts != 1 || !nextAttempt.After(now) {
		t.Fatalf("retry row = %s/%d/%v", status, attempts, nextAttempt)
	}

	// Not due yet: nothing claimed.
	result, err = dispatcher.RunOnce(ctx)
	if err != nil || result.Claimed != 0 {
		t.Fatalf("not due = %+v err=%v", result, err)
	}

	// Advance past backoff; second failure hits MaxAttempts -> dead.
	now = now.Add(11 * time.Second)
	result, err = dispatcher.RunOnce(ctx)
	if err != nil || result.Claimed != 1 || result.Dead != 1 {
		t.Fatalf("second fail = %+v err=%v", result, err)
	}
	if err := db.QueryRow("SELECT status, attempts FROM outbox WHERE task_id = 'outbox-2'").Scan(&status, &attempts); err != nil {
		t.Fatalf("read dead: %v", err)
	}
	if status != "dead" || attempts != 2 {
		t.Fatalf("dead row = %s/%d", status, attempts)
	}
}
