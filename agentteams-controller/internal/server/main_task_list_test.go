package server

import (
	"context"
	"encoding/json"
	authpkg "github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/auth"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/oss/ossfake"
	"net/http/httptest"
	"testing"
)

func TestMainTaskIndexIncludesNoProjectAndPlannedChildren(t *testing.T) {
	store := ossfake.NewMemory()
	putProject(store, "teams/alpha/shared/tasks/main/meta.json", map[string]any{"task_id": "main", "task_kind": "main", "team_id": "alpha", "status": "in_progress", "room_id": "!main:test", "source_room_id": "!source:test", "tasks": []any{map[string]any{"task_id": "a", "status": "assigned", "assigned_to": "worker", "depends_on": []any{}}, map[string]any{"task_id": "b", "status": "planned", "depends_on": []any{"a"}}}})
	putProject(store, "teams/alpha/shared/tasks/a/meta.json", map[string]any{"task_id": "a", "main_task_id": "main", "status": "submitted"})
	h := &ProjectHandler{oss: store}
	tasks, err := h.appendMainTasks(context.Background(), nil, []string{"teams/alpha/shared/projects/"}, nil, "")
	if err != nil || len(tasks) != 3 {
		t.Fatalf("tasks=%+v err=%v", tasks, err)
	}
	byID := map[string]teamTask{}
	for _, task := range tasks {
		byID[task.TaskID] = task
	}
	if byID["a"].Status != "submitted" || byID["b"].Status != "planned" || byID["a"].ParentTaskID != "main" || byID["main"].ProjectID != "" {
		t.Fatalf("wrong Task projection: %+v", tasks)
	}
	hidden, err := h.appendMainTasks(context.Background(), nil, []string{"teams/alpha/shared/projects/"}, map[string]bool{"teams/beta/shared/projects/": true}, "")
	if err != nil || len(hidden) != 0 {
		t.Fatal("task index leaked another team's main task")
	}
}

func TestMainTaskPlanWritesAndMembershipAreProtected(t *testing.T) {
	main := []byte(`{"task_id":"main","task_kind":"main","status":"in_progress"}`)
	worker := &authpkg.CallerIdentity{Role: authpkg.RoleWorker, Team: "alpha"}
	lead := &authpkg.CallerIdentity{Role: authpkg.RoleTeamLeader, Team: "alpha"}
	if validateMainTaskAuthority(httptest.NewRecorder(), nil, main, worker) {
		t.Fatal("execution Worker created a coordinating plan")
	}
	if !validateMainTaskAuthority(httptest.NewRecorder(), nil, main, lead) {
		t.Fatal("Leader cannot create main task")
	}
	old, _ := json.Marshal(map[string]any{"task_id": "a", "main_task_id": "first"})
	next, _ := json.Marshal(map[string]any{"task_id": "a", "main_task_id": "second"})
	if validateMainTaskAuthority(httptest.NewRecorder(), old, next, lead) {
		t.Fatal("subtask reassigned to an unrelated main task")
	}
}

func TestMainTaskIndexUsesCurrentPlanDependenciesAfterReplacement(t *testing.T) {
	store := ossfake.NewMemory()
	putProject(store, "teams/alpha/shared/tasks/main/meta.json", map[string]any{
		"task_id": "main", "task_kind": "main", "status": "in_progress",
		"tasks": []any{map[string]any{"task_id": "ready", "depends_on": []string{"fix", "recheck"}}},
	})
	putProject(store, "teams/alpha/shared/tasks/ready/meta.json", map[string]any{
		"task_id": "ready", "main_task_id": "main", "status": "completed", "depends_on": []string{"retired-test"},
	})
	h := &ProjectHandler{oss: store}
	tasks, err := h.appendMainTasks(context.Background(), nil, []string{"teams/alpha/shared/projects/"}, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range tasks {
		if task.TaskID == "ready" {
			if task.Status != "completed" || len(task.DependsOn) != 2 || task.DependsOn[0] != "fix" || task.DependsOn[1] != "recheck" {
				t.Fatalf("stale execution metadata overrode the current plan: %+v", task)
			}
			return
		}
	}
	t.Fatal("planned execution missing from task index")
}

// Regression (T-33): one bad/legacy record must not fail the whole task
// index with 503. A malformed meta.json, a plan node without a safe
// task_id, and an execution record whose main_task_id no longer matches
// (correction/replacement rewrites) are all skipped or fall back to the
// plan projection, while healthy tasks still list.
func TestMainTaskIndexSkipsBadRecordsAndNodes(t *testing.T) {
	store := ossfake.NewMemory()
	putProject(store, "teams/alpha/shared/tasks/good/meta.json", map[string]any{
		"task_id": "good", "task_kind": "main", "status": "in_progress",
		"tasks": []any{map[string]any{"task_id": "child", "status": "planned", "assigned_to": "worker", "depends_on": []any{}}},
	})
	putProject(store, "teams/alpha/shared/tasks/child/meta.json", map[string]any{
		"task_id": "child", "main_task_id": "good", "status": "assigned",
	})
	// Malformed record: truncated/non-atomic write.
	if err := store.PutObject(context.Background(), "teams/alpha/shared/tasks/bad/meta.json", []byte(`{"task_id":"bad",`)); err != nil {
		t.Fatal(err)
	}
	// Plan node without a safe task_id.
	putProject(store, "teams/alpha/shared/tasks/noid/meta.json", map[string]any{
		"task_id": "noid", "task_kind": "main", "status": "in_progress",
		"tasks": []any{map[string]any{"status": "planned", "assigned_to": "worker", "depends_on": []any{}}},
	})
	// Execution record owned by a different main task.
	putProject(store, "teams/alpha/shared/tasks/foreign/meta.json", map[string]any{
		"task_id": "foreign", "task_kind": "main", "status": "in_progress",
		"tasks": []any{map[string]any{"task_id": "exec-x", "status": "planned", "assigned_to": "worker", "depends_on": []any{}}},
	})
	putProject(store, "teams/alpha/shared/tasks/exec-x/meta.json", map[string]any{
		"task_id": "exec-x", "main_task_id": "some-other-main", "status": "completed",
	})
	h := &ProjectHandler{oss: store}
	tasks, err := h.appendMainTasks(context.Background(), nil, []string{"teams/alpha/shared/projects/"}, nil, "")
	if err != nil {
		t.Fatalf("bad records poisoned the index: %v", err)
	}
	byID := map[string]teamTask{}
	for _, task := range tasks {
		byID[task.TaskID] = task
	}
	if byID["good"].TaskID == "" || byID["child"].TaskID == "" {
		t.Fatalf("healthy tasks missing: %+v", tasks)
	}
	if byID["noid"].TaskID == "" || byID["foreign"].TaskID == "" || byID["exec-x"].TaskID == "" {
		t.Fatalf("plan projections missing after skipping bad records: %+v", tasks)
	}
	if _, leaked := byID["bad"]; leaked {
		t.Fatalf("malformed record leaked into index: %+v", tasks)
	}
}
