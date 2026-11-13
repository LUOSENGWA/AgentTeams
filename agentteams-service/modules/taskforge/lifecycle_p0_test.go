//go:build integration

package taskforge

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestTaskPolicyResolveAndApproval(t *testing.T) {
	store, db := tempStore(t)
	ctx := context.Background()
	const project = "01PROJECTPOLICY00000001"
	seedProject(t, db, project, "active")
	now := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	store.Now = func() time.Time { return now }

	fallback := &TaskPolicy{
		ScopeType: "project", ScopeID: project, TaskType: "*",
		AutoPrepare: true, AutoAssign: true, MaxAttempts: 2, LeaseTTLSeconds: 60,
		AcceptanceTimeoutSeconds: 120, RetryBackoffSeconds: 5,
	}
	if _, err := store.CreatePolicy(ctx, fallback); err != nil {
		t.Fatalf("create fallback policy: %v", err)
	}
	exact := &TaskPolicy{
		ScopeType: "project", ScopeID: project, TaskType: "review",
		MaxAttempts: 5, LeaseTTLSeconds: 120, AcceptanceTimeoutSeconds: 300, RetryBackoffSeconds: 10,
		Approval: json.RawMessage(`{"required_role":"team_leader"}`),
	}
	if _, err := store.CreatePolicy(ctx, exact); err != nil {
		t.Fatalf("create exact policy: %v", err)
	}
	got, err := store.ResolvePolicy(ctx, "project", project, "review")
	if err != nil || got.MaxAttempts != 5 {
		t.Fatalf("resolve exact = %+v err=%v", got, err)
	}
	got, err = store.ResolvePolicy(ctx, "project", project, "other")
	if err != nil || got.MaxAttempts != 2 {
		t.Fatalf("resolve fallback = %+v err=%v", got, err)
	}

	a, err := store.CreateApproval(ctx, CreateApprovalInput{
		SubjectType: "task", SubjectID: "t1", Action: "accept",
		RequesterType: "worker", RequesterID: "w1", RequiredRole: "team_leader",
		RequestID: "req-approval-1",
	})
	if err != nil {
		t.Fatalf("create approval: %v", err)
	}
	if a.Status != "pending" {
		t.Fatalf("approval = %+v", a)
	}
	if _, err := store.DecideApproval(ctx, DecideApprovalInput{
		ApprovalID: a.ID, ApproverType: "agent", ApproverID: "w1", Decision: "approved",
		Role: "team_leader", Via: "task_api", Actor: "agent:w1",
	}); err != ErrSelfApproval {
		t.Fatalf("self approval err = %v, want ErrSelfApproval", err)
	}
	decided, err := store.DecideApproval(ctx, DecideApprovalInput{
		ApprovalID: a.ID, ApproverType: "agent", ApproverID: "leader-1", Decision: "approved",
		Role: "team_leader", Via: "task_api", Actor: "agent:leader-1", Comment: "ok",
	})
	if err != nil || decided.Status != "approved" || decided.ResolvedActor != "agent:leader-1" {
		t.Fatalf("decide = %+v err=%v", decided, err)
	}
}

func TestRetryCreatesNewTask(t *testing.T) {
	store, db := tempStore(t)
	ctx := context.Background()
	const project = "01PROJECTRETRY000000001"
	seedProject(t, db, project, "active")
	now := time.Date(2026, 11, 13, 12, 30, 0, 0, time.UTC)
	store.Now = func() time.Time { return now }
	if _, err := store.CreateTask(ctx, CreateTaskInput{ID: "retry-original", ProjectUID: project, Title: "R", ActorType: "human", ActorID: "h1"}); err != nil {
		t.Fatalf("create: %v", err)
	}
	steps := []TransitionInput{
		{TaskID: "retry-original", Action: "prepare", ActorType: "leader", ActorID: "l1"},
		{TaskID: "retry-original", Action: "assign", ActorType: "human", ActorID: "h1", AssigneeType: "worker", AssigneeID: "w1"},
		{TaskID: "retry-original", Action: "claim", ActorType: "worker", ActorID: "w1"},
		{TaskID: "retry-original", Action: "submit", ActorType: "worker", ActorID: "w1", ResultRef: "s3://result"},
		{TaskID: "retry-original", Action: "reject", ActorType: "human", ActorID: "h1", Reason: "redo"},
	}
	for i, step := range steps {
		if _, err := store.Transition(ctx, step); err != nil {
			t.Fatalf("transition %d: %v", i, err)
		}
	}
	retry, err := store.CreateRetryTask(ctx, "retry-original", "human", "h1", "req-retry-1")
	if err != nil {
		t.Fatalf("create retry: %v", err)
	}
	if retry.Status != "planned" || retry.RetryOfTaskID != "retry-original" || retry.Attempt < 1 {
		t.Fatalf("retry = %+v", retry)
	}
	original, err := store.GetTask(ctx, "retry-original")
	if err != nil || original.Status != "revision" {
		t.Fatalf("original changed = %+v err=%v", original, err)
	}
}
