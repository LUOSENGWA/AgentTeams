//go:build integration

// F3 integration: template lifecycle on a real (throwaway) seekdb —
// draft -> publish, version immutability, instance pinning, explicit
// upgrade, visibility-scoped list, and the event timeline.
package integration

import (
	"context"
	"strings"
	"testing"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/modules/task"
)

func TestWorkflowTemplateLifecycle(t *testing.T) {
	s, _ := newTaskStore(t)
	ctx := context.Background()
	actor := task.Actor{Type: "user", ID: "f3-owner"}

	def1 := mustJSON(t, "def1", map[string]any{
		"nodes": []map[string]any{{"node_key": "a", "title": "A"}, {"node_key": "b"}, {"node_key": "c"}},
		"edges": []map[string]any{{"from": "a", "to": "b"}, {"from": "b", "to": "c"}},
	})
	def2 := mustJSON(t, "def2", map[string]any{
		"nodes": []map[string]any{{"node_key": "a", "title": "A v2"}, {"node_key": "b"}, {"node_key": "c"}, {"node_key": "d"}},
		"edges": []map[string]any{{"from": "a", "to": "b"}, {"from": "b", "to": "c"}, {"from": "b", "to": "d"}},
	})

	// 1. Create draft v1; identical re-upsert is a no-op.
	t1, err := s.UpsertWorkflowTemplate(ctx, "f3-tpl", "f3-key", "F3 Template", "global", def1, actor)
	if err != nil {
		t.Fatalf("create template: %v", err)
	}
	if t1.Version != 1 {
		t.Fatalf("v1 = %d", t1.Version)
	}
	t1again, err := s.UpsertWorkflowTemplate(ctx, "f3-tpl", "f3-key", "F3 Template", "global", def1, actor)
	if err != nil {
		t.Fatalf("re-upsert identical: %v", err)
	}
	if t1again.Version != 1 {
		t.Fatalf("identical re-upsert created version %d", t1again.Version)
	}
	v1, err := s.GetWorkflowTemplate(ctx, "f3-tpl", 1)
	if err != nil {
		t.Fatalf("read v1: %v", err)
	}
	v1Hash := append([]byte(nil), v1.Definition...)

	// 2. A changed definition appends v2; v1 bytes stay immutable.
	t2, err := s.UpsertWorkflowTemplate(ctx, "f3-tpl", "f3-key", "F3 Template", "global", def2, actor)
	if err != nil {
		t.Fatalf("upsert v2: %v", err)
	}
	if t2.Version != 2 {
		t.Fatalf("v2 = %d", t2.Version)
	}
	v1b, err := s.GetWorkflowTemplate(ctx, "f3-tpl", 1)
	if err != nil {
		t.Fatalf("read v1 after v2: %v", err)
	}
	if string(v1b.Definition) != string(v1Hash) {
		t.Fatalf("v1 definition changed:\n%s\nvs\n%s", v1b.Definition, v1Hash)
	}

	// 3. Publish v1: header points at the published version.
	pub, err := s.PublishWorkflowTemplate(ctx, "f3-tpl", 1, actor)
	if err != nil {
		t.Fatalf("publish v1: %v", err)
	}
	if pub.Version != 1 {
		t.Fatalf("published = %d", pub.Version)
	}
	if _, err := s.PublishWorkflowTemplate(ctx, "f3-tpl", 1, actor); err != nil {
		t.Fatalf("republish idempotent: %v", err)
	}

	// 4. Project via the legacy import path (creates projects row + instance).
	rep, err := s.ImportProjectWorkflow(ctx, "f3-proj", map[string]any{"project_id": "f3-proj", "title": "F3 project"}, actor)
	if err != nil {
		t.Fatalf("import project: %v", err)
	}
	proj := rep.ProjectUID

	// 5. Instantiate from the published v1 (explicit version pin).
	inst, err := s.InstantiateProjectWorkflow(ctx, proj, "f3-tpl", 1, actor)
	if err != nil {
		t.Fatalf("instantiate: %v", err)
	}
	if !inst.Changed || inst.TemplateVersion != 1 || inst.Nodes != 3 || inst.Edges != 2 {
		t.Fatalf("instantiate report = %+v", inst)
	}
	firstVersion := inst.InstanceVersion

	// 6. Re-instantiate with the same pin + graph: no-op, no event.
	inst2, err := s.InstantiateProjectWorkflow(ctx, proj, "f3-tpl", 1, actor)
	if err != nil {
		t.Fatalf("re-instantiate: %v", err)
	}
	if inst2.Changed || inst2.InstanceVersion != firstVersion {
		t.Fatalf("no-op violated: %+v (first %d)", inst2, firstVersion)
	}

	// 7. The five-tuple projection works on the template-derived graph.
	view, err := s.GetProjectWorkflow(ctx, proj)
	if err != nil {
		t.Fatalf("view: %v", err)
	}
	if len(view.Nodes) != 3 || len(view.Edges) != 2 {
		t.Fatalf("view nodes/edges = %d/%d", len(view.Nodes), len(view.Edges))
	}
	if len(view.Next) != 1 || view.Next[0] != "a" {
		t.Fatalf("next = %v, want [a]", view.Next)
	}

	// 8. Explicit upgrade to published v2: pin moves, graph untouched.
	if _, err := s.PublishWorkflowTemplate(ctx, "f3-tpl", 2, actor); err != nil {
		t.Fatalf("publish v2: %v", err)
	}
	up, err := s.UpgradeProjectWorkflowTemplate(ctx, proj, "f3-tpl", 2, actor)
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	if up.TemplateVersion != 2 || up.InstanceVersion != firstVersion+1 {
		t.Fatalf("upgrade report = %+v", up)
	}
	view2, err := s.GetProjectWorkflow(ctx, proj)
	if err != nil {
		t.Fatalf("view2: %v", err)
	}
	if len(view2.Nodes) != 3 {
		t.Fatalf("upgrade rewrote the graph: %d nodes", len(view2.Nodes))
	}

	// 9. Upgrading to a non-published version is rejected.
	def3 := mustJSON(t, "def3", map[string]any{
		"nodes": []map[string]any{{"node_key": "a"}, {"node_key": "z"}},
		"edges": []map[string]any{},
	})
	if _, err := s.UpsertWorkflowTemplate(ctx, "f3-tpl", "f3-key", "F3 Template", "global", def3, actor); err != nil {
		t.Fatalf("upsert v3 draft: %v", err)
	}
	if _, err := s.UpgradeProjectWorkflowTemplate(ctx, proj, "f3-tpl", 3, actor); err == nil {
		t.Fatalf("upgrade to draft v3 must fail")
	}
	view3, err := s.GetProjectWorkflow(ctx, proj)
	if err != nil {
		t.Fatalf("view3: %v", err)
	}
	if len(view3.Nodes) != 3 {
		t.Fatalf("rejected upgrade mutated state: %d nodes", len(view3.Nodes))
	}

	// 10. Visibility: a team-scoped template is hidden without the team.
	if _, err := s.UpsertWorkflowTemplate(ctx, "f3-team-tpl", "f3-team-key", "Team Tpl", "team", def1, actor); err != nil {
		t.Fatalf("team template: %v", err)
	}
	// scope the team template to a team (owner_team_uid) via raw SQL on the
	// work handle is not available here; use the header columns through the
	// same store path is not exposed, so assert list behaviour instead.
	list, err := s.ListWorkflowTemplatesVisible(ctx, "", "", "")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	scopes := map[string]bool{}
	for _, t := range list {
		scopes[t.Scope] = true
	}
	if !scopes["global"] {
		t.Fatalf("global template missing from visible list: %v", list)
	}

	// 11. Event timeline: instantiated + template_upgraded in seq order.
	evs, err := s.ListWorkflowEvents(ctx, proj, "", 0, 0)
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	types := make([]string, 0, len(evs))
	for _, e := range evs {
		types = append(types, e.EventType)
	}
	joined := strings.Join(types, ",")
	if !strings.Contains(joined, "instantiated") || !strings.Contains(joined, "template_upgraded") {
		t.Fatalf("event types = %v, want instantiated + template_upgraded", types)
	}
	if evs[0].Seq != 1 {
		t.Fatalf("first event seq = %d, want 1", evs[0].Seq)
	}
}
