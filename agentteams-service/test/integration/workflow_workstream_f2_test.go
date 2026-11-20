//go:build integration

// F2 integration: workstream lifecycle on a real (throwaway) seekdb —
// import backfill (U6), lazy generation (U6), team-partition reads
// (cross-team 404, owner sees all), subworkflow aggregation, and the
// project view carrying the workstream aggregation nodes.
package integration

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/modules/task"
)

// jsonRoundTrip normalizes Go map literals into the shape the legacy import
// expects (nested arrays decode as []any, as they do from real JSON files).
func jsonRoundTrip(t *testing.T, v any) map[string]any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json round trip: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("json round trip: %v", err)
	}
	return m
}

func TestWorkstreamLifecycle(t *testing.T) {
	s, _ := newTaskStore(t)
	ctx := context.Background()
	actor := task.Actor{Type: "user", ID: "f2-owner"}

	// 1. Legacy import with an owner team backfills the workstream
	// instance + subworkflow node (U6 import backfill).
	legacy := jsonRoundTrip(t, map[string]any{
		"project_id": "f2-proj",
		"title":      "F2 project",
		"team_id":    "f2-team",
		"tasks": []map[string]any{
			{"task_id": "f2-t1", "title": "Task one", "status": "planned"},
			{"task_id": "f2-t2", "title": "Task two", "status": "planned", "depends_on": []string{"f2-t1"}},
		},
	})
	rep, err := s.ImportProjectWorkflow(ctx, "f2-proj", legacy, actor)
	if err != nil {
		t.Fatalf("import project: %v", err)
	}
	if !rep.WorkstreamCreated {
		t.Fatalf("import report = %+v, want WorkstreamCreated", rep)
	}
	proj := rep.ProjectUID

	// 2. The project view carries the subworkflow aggregation node
	// (pending: the workstream instance has no nodes yet).
	view, err := s.GetProjectWorkflow(ctx, proj)
	if err != nil {
		t.Fatalf("project workflow: %v", err)
	}
	found := false
	for _, n := range view.Nodes {
		if n.NodeKey == "team-f2-team" {
			found = true
			if n.Status != "pending" {
				t.Fatalf("subworkflow status = %q, want pending", n.Status)
			}
		}
	}
	if !found {
		t.Fatalf("subworkflow node missing from %+v", view.Nodes)
	}
	if len(view.Next) != 1 || view.Next[0] != "f2-t1" {
		t.Fatalf("next = %+v, want [f2-t1]", view.Next)
	}

	// 3. Team-partition reads: the owning team reads; cross-team is 404.
	ws, err := s.GetWorkstreamInstance(ctx, proj, "f2-team", "f2-team")
	if err != nil {
		t.Fatalf("own-team read: %v", err)
	}
	if ws.TeamID != "f2-team" || ws.ParentInstanceID != view.InstanceID {
		t.Fatalf("ws = %+v, want team f2-team under %s", ws, view.InstanceID)
	}
	if _, err := s.GetWorkstreamInstance(ctx, proj, "f2-team", "other-team"); !errors.Is(err, task.ErrNotFound) {
		t.Fatalf("cross-team read err = %v, want ErrNotFound", err)
	}
	if _, err := s.GetWorkstreamInstance(ctx, proj, "f2-team", ""); !errors.Is(err, task.ErrNotFound) {
		t.Fatalf("empty-caller read err = %v, want ErrNotFound", err)
	}

	// 4. U6 lazy generation: the first A1 task for a second dispatch team
	// creates that team's workstream in the same transaction.
	second := task.NewID()
	if _, err := s.Create(ctx, &task.Task{ID: second, ProjectUID: proj, TeamID: "f2-team2", Title: "second team task"}, actor); err != nil {
		t.Fatalf("create team2 task: %v", err)
	}
	ownerList, err := s.ListProjectWorkstreams(ctx, proj, "f2-team")
	if err != nil {
		t.Fatalf("owner list: %v", err)
	}
	if len(ownerList) != 2 {
		t.Fatalf("owner list = %+v, want 2", ownerList)
	}
	memberList, err := s.ListProjectWorkstreams(ctx, proj, "f2-team2")
	if err != nil {
		t.Fatalf("member list: %v", err)
	}
	if len(memberList) != 1 || memberList[0].TeamID != "f2-team2" {
		t.Fatalf("member list = %+v, want only f2-team2", memberList)
	}
	if _, err := s.ListProjectWorkstreams(ctx, proj, ""); !errors.Is(err, task.ErrNotFound) {
		t.Fatalf("empty-caller list err = %v, want ErrNotFound", err)
	}
	// The owner team reads the other team's workstream too.
	if _, err := s.GetWorkstreamInstance(ctx, proj, "f2-team2", "f2-team"); err != nil {
		t.Fatalf("owner reads team2: %v", err)
	}
	if _, err := s.GetWorkstreamInstance(ctx, proj, "f2-team2", "f2-team2"); err != nil {
		t.Fatalf("team2 reads own: %v", err)
	}

	// 5. Aggregation: the subworkflow node status follows the child
	// workstream's node statuses (pending -> in_progress -> completed ->
	// blocked), while the project five-tuple stays task-only.
	ws2, err := s.GetWorkstreamInstance(ctx, proj, "f2-team2", "f2-team2")
	if err != nil {
		t.Fatalf("team2 workstream: %v", err)
	}
	execNode := func(key, status string) {
		if _, err := s.DB.ExecContext(ctx, "INSERT INTO workflow_nodes (instance_id, node_key, node_type, title, status, task_id, updated_at, version) VALUES (?, ?, 'task', ?, ?, ?, NOW(), 1) ON DUPLICATE KEY UPDATE status = VALUES(status)",
			ws2.InstanceID, key, key, status, key); err != nil {
			t.Fatalf("node %s: %v", key, err)
		}
	}
	subStatus := func() string {
		v, err := s.GetProjectWorkflow(ctx, proj)
		if err != nil {
			t.Fatalf("project workflow: %v", err)
		}
		for _, n := range v.Nodes {
			if n.NodeKey == "team-f2-team2" {
				return n.Status
			}
		}
		t.Fatalf("subworkflow node team-f2-team2 missing")
		return ""
	}
	if got := subStatus(); got != "pending" {
		t.Fatalf("empty child -> %q, want pending", got)
	}
	execNode("w2-1", "in_progress")
	if got := subStatus(); got != "in_progress" {
		t.Fatalf("in-flight child -> %q, want in_progress", got)
	}
	execNode("w2-1", "completed")
	if got := subStatus(); got != "completed" {
		t.Fatalf("all-completed child -> %q, want completed", got)
	}
	execNode("w2-2", "blocked")
	if got := subStatus(); got != "blocked" {
		t.Fatalf("blocked child -> %q, want blocked", got)
	}
	// The five-tuple next is still task-only (no subworkflow candidates).
	v, err := s.GetProjectWorkflow(ctx, proj)
	if err != nil {
		t.Fatalf("project workflow: %v", err)
	}
	if len(v.Next) != 1 || v.Next[0] != "f2-t1" {
		t.Fatalf("next after workstream work = %+v, want [f2-t1]", v.Next)
	}

	// 6. The event timeline records each workstream creation on its own
	// instance (F1 keeps the project-instance timeline semantics; the
	// public workstream event API is a follow-up).
	var eventCount int
	if err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM workflow_events WHERE event_type = 'workstream_created' AND instance_id IN (SELECT instance_id FROM workflow_instances WHERE project_uid = ? AND scope = 'workstream')", proj).Scan(&eventCount); err != nil {
		t.Fatalf("workstream events: %v", err)
	}
	if eventCount != 2 {
		t.Fatalf("workstream_created events = %d, want 2", eventCount)
	}

	// 7. Re-import is idempotent: no duplicate workstream, no re-event.
	legacy2 := jsonRoundTrip(t, map[string]any{
		"project_id": "f2-proj",
		"title":      "F2 project",
		"team_id":    "f2-team",
		"tasks":      []map[string]any{{"task_id": "f2-t1", "title": "Task one", "status": "planned"}},
	})
	rep2, err := s.ImportProjectWorkflow(ctx, "f2-proj", legacy2, actor)
	if err != nil {
		t.Fatalf("re-import: %v", err)
	}
	if rep2.WorkstreamCreated {
		t.Fatalf("re-import created a second workstream: %+v", rep2)
	}
	list, err := s.ListProjectWorkstreams(ctx, proj, "f2-team")
	if err != nil {
		t.Fatalf("final list: %v", err)
	}
	if len(list) != 2 {
		t.Fatalf("final list = %+v, want 2", list)
	}
}
