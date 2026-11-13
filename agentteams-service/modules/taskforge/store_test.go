//go:build integration

package taskforge

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

func tempStore(t *testing.T) (*Store, *sql.DB) {
	t.Helper()
	dsn := os.Getenv("AGENTTEAMS_TEST_WORK_DSN")
	if dsn == "" {
		dsn = os.Getenv("AGENTTEAMS_TEST_RES_DSN")
	}
	if dsn == "" {
		t.Skip("integration: set AGENTTEAMS_TEST_WORK_DSN or AGENTTEAMS_TEST_RES_DSN")
	}
	cfg, err := mysql.ParseDSN(dsn)
	if err != nil {
		t.Fatalf("parse DSN: %v", err)
	}
	const dbName = "taskforge_store_test"
	serverCfg := *cfg
	serverCfg.DBName = ""
	server, err := sql.Open("mysql", serverCfg.FormatDSN())
	if err != nil {
		t.Fatalf("open server: %v", err)
	}
	t.Cleanup(func() { _ = server.Close() })
	ctx := context.Background()
	if _, err := server.ExecContext(ctx, "DROP DATABASE IF EXISTS "+dbName); err != nil {
		t.Fatalf("drop db: %v", err)
	}
	if _, err := server.ExecContext(ctx, "CREATE DATABASE "+dbName); err != nil {
		t.Fatalf("create db: %v", err)
	}
	t.Cleanup(func() { _, _ = server.ExecContext(context.Background(), "DROP DATABASE IF EXISTS "+dbName) })
	workCfg := *cfg
	workCfg.DBName = dbName
	db, err := sql.Open("mysql", workCfg.FormatDSN())
	if err != nil {
		t.Fatalf("open work: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := Apply(ctx, db, nil); err != nil {
		t.Fatalf("apply: %v", err)
	}
	return NewStore(db), db
}

func seedProject(t *testing.T, db *sql.DB, uid, status string) {
	t.Helper()
	if _, err := db.Exec(
		"INSERT INTO projects (project_uid, project_key, owner_scope, name, status, version, created_at, updated_at) VALUES (?, ?, 'team', ?, ?, 1, ?, ?)",
		uid, "key-"+uid, "Project "+uid, status, time.Now().UTC(), time.Now().UTC()); err != nil {
		t.Fatalf("seed project: %v", err)
	}
}

func TestTaskLifecycle(t *testing.T) {
	store, db := tempStore(t)
	ctx := context.Background()
	const project = "01PROJECTTASKSTORE0000001"
	seedProject(t, db, project, "active")
	now := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	store.Now = func() time.Time { return now }

	task, err := store.CreateTask(ctx, CreateTaskInput{
		ID: "task-1", ProjectUID: project, Title: "T1", ActorType: "human", ActorID: "h1",
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if task.Status != "planned" || task.Version != 1 {
		t.Fatalf("created = %+v", task)
	}

	if _, err := store.Transition(ctx, TransitionInput{TaskID: "task-1", Action: "prepare", ActorType: "leader", ActorID: "l1"}); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	task, err = store.Transition(ctx, TransitionInput{TaskID: "task-1", Action: "assign", ActorType: "human", ActorID: "h1", AssigneeType: "worker", AssigneeID: "w1"})
	if err != nil || task.Status != "assigned" || task.AssigneeID != "w1" {
		t.Fatalf("assign = %+v err=%v", task, err)
	}
	task, err = store.Transition(ctx, TransitionInput{TaskID: "task-1", Action: "claim", ActorType: "worker", ActorID: "w1", LeaseTTL: 5 * time.Minute, RequestID: "req-claim"})
	if err != nil || task.Status != "in_progress" || task.LeaseID == "" || task.Attempt != 1 {
		t.Fatalf("claim = %+v err=%v", task, err)
	}
	lease := task.LeaseID

	if _, err := store.Transition(ctx, TransitionInput{TaskID: "task-1", Action: "submit", ActorType: "worker", ActorID: "w2", LeaseID: lease, ResultRef: "r1"}); !errors.Is(err, ErrLeaseMismatch) {
		t.Fatalf("wrong holder err = %v", err)
	}
	task, err = store.Transition(ctx, TransitionInput{TaskID: "task-1", Action: "submit", ActorType: "worker", ActorID: "w1", LeaseID: lease, ResultRef: "r1"})
	if err != nil || task.Status != "submitted" || task.LeaseID != "" || task.ResultRef != "r1" {
		t.Fatalf("submit = %+v err=%v", task, err)
	}
	if _, err := store.Transition(ctx, TransitionInput{TaskID: "task-1", Action: "accept", ActorType: "worker", ActorID: "w1"}); !errors.Is(err, ErrActorNotAllowed) {
		t.Fatalf("worker accept err = %v", err)
	}
	task, err = store.Transition(ctx, TransitionInput{TaskID: "task-1", Action: "accept", ActorType: "leader", ActorID: "l1"})
	if err != nil || task.Status != "completed" || task.DecisionStatus != "accepted" {
		t.Fatalf("accept = %+v err=%v", task, err)
	}
	if _, err := store.Transition(ctx, TransitionInput{TaskID: "task-1", Action: "cancel", ActorType: "human", ActorID: "h1"}); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("terminal cancel err = %v", err)
	}

	var events int
	if err := db.QueryRow("SELECT COUNT(*) FROM task_events WHERE task_id = 'task-1'").Scan(&events); err != nil {
		t.Fatalf("count events: %v", err)
	}
	if events != 6 {
		t.Fatalf("events = %d, want 6", events)
	}
	var seqs []int64
	rows, _ := db.Query("SELECT seq FROM task_events WHERE task_id = 'task-1' ORDER BY seq")
	for rows.Next() {
		var seq int64
		_ = rows.Scan(&seq)
		seqs = append(seqs, seq)
	}
	rows.Close()
	for i, seq := range seqs {
		if seq != int64(i+1) {
			t.Fatalf("seqs = %v", seqs)
		}
	}

	var outboxCount int
	if err := db.QueryRow("SELECT COUNT(*) FROM outbox WHERE task_id = 'task-1'").Scan(&outboxCount); err != nil {
		t.Fatalf("count outbox: %v", err)
	}
	if outboxCount != 4 {
		t.Fatalf("outbox = %d, want 4 (created/assigned/submitted/accepted)", outboxCount)
	}
	outRows, _ := db.Query("SELECT event_type FROM outbox WHERE task_id = 'task-1' ORDER BY id")
	var eventTypes []string
	for outRows.Next() {
		var kind string
		_ = outRows.Scan(&kind)
		eventTypes = append(eventTypes, kind)
	}
	outRows.Close()
	wantTypes := []string{"created", "assigned", "submitted", "accepted"}
	if len(eventTypes) != len(wantTypes) {
		t.Fatalf("outbox types = %v", eventTypes)
	}
	for i := range wantTypes {
		if eventTypes[i] != wantTypes[i] {
			t.Fatalf("outbox types = %v, want %v", eventTypes, wantTypes)
		}
	}
	var auditCount int
	if err := db.QueryRow("SELECT COUNT(*) FROM audit_events WHERE task_id = 'task-1'").Scan(&auditCount); err != nil {
		t.Fatalf("count audit: %v", err)
	}
	if auditCount != 6 {
		t.Fatalf("audit = %d, want 6", auditCount)
	}
	var requestID string
	if err := db.QueryRow("SELECT request_id FROM audit_events WHERE task_id = 'task-1' AND action = 'task.claim'").Scan(&requestID); err != nil {
		t.Fatalf("claim audit: %v", err)
	}
	if requestID != "req-claim" {
		t.Fatalf("claim request_id = %q", requestID)
	}
}

func TestTaskGuards(t *testing.T) {
	store, db := tempStore(t)
	ctx := context.Background()
	const project = "01PROJECTTASKGUARDS0000001"
	seedProject(t, db, project, "active")
	now := time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC)
	store.Now = func() time.Time { return now }

	if _, err := store.CreateTask(ctx, CreateTaskInput{ID: "task-a", ProjectUID: project, Title: "A", ActorType: "human", ActorID: "h1"}); err != nil {
		t.Fatalf("create: %v", err)
	}
	if _, err := store.Transition(ctx, TransitionInput{TaskID: "task-a", Action: "assign", ActorType: "human", ActorID: "h1", AssigneeType: "worker", AssigneeID: "w2"}); err != nil {
		t.Fatalf("assign: %v", err)
	}
	if _, err := store.Transition(ctx, TransitionInput{TaskID: "task-a", Action: "claim", ActorType: "worker", ActorID: "w1"}); !errors.Is(err, ErrNotAssignee) {
		t.Fatalf("mismatch assignee err = %v", err)
	}
	if _, err := store.Transition(ctx, TransitionInput{TaskID: "task-a", Action: "cancel", ActorType: "human", ActorID: "h1", ExpectVersion: 1}); !errors.Is(err, ErrVersionConflict) {
		t.Fatalf("version conflict err = %v", err)
	}
	task, err := store.Transition(ctx, TransitionInput{TaskID: "task-a", Action: "claim", ActorType: "worker", ActorID: "w2", LeaseTTL: time.Minute})
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	now = now.Add(2 * time.Minute)
	if _, err := store.Transition(ctx, TransitionInput{TaskID: "task-a", Action: "submit", ActorType: "worker", ActorID: "w2", LeaseID: task.LeaseID, ResultRef: "r"}); !errors.Is(err, ErrLeaseExpired) {
		t.Fatalf("expired err = %v", err)
	}
	if _, err := store.CreateTask(ctx, CreateTaskInput{ID: "task-b", ProjectUID: "01MISSINGPROJECT0000000001", Title: "B", ActorType: "human", ActorID: "h1"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing project err = %v", err)
	}
	seedProject(t, db, "01PAUSEDPROJECT00000000001", "paused")
	if _, err := store.CreateTask(ctx, CreateTaskInput{ID: "task-c", ProjectUID: "01PAUSEDPROJECT00000000001", Title: "C", ActorType: "human", ActorID: "h1"}); !errors.Is(err, ErrProjectInactive) {
		t.Fatalf("paused project err = %v", err)
	}
	if _, err := store.GetTask(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing task err = %v", err)
	}
}
