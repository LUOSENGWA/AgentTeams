package server

import (
	"context"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/oss/ossfake"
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
