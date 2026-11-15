package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/oss/ossfake"
)

func TestTaskSyncSnapshotProjectsParentLinks(t *testing.T) {
	meta := &projectMeta{
		ProjectID: "p1", Title: "P1", TeamID: "team-a", Status: "active",
		Tasks: []projectTaskMeta{
			{TaskID: "main", Title: "main", AssignedTo: "w1", Status: "assigned"},
			{TaskID: "sub", ParentTaskID: "main", Title: "sub", AssignedTo: "w2", DependsOn: []string{"main"}, Status: "planned"},
		},
	}
	snap := taskSyncSnapshot(meta)
	if snap.ProjectUID != "p1" || snap.TeamID != "team-a" || snap.Status != "active" || len(snap.Tasks) != 2 {
		t.Fatalf("snapshot = %#v", snap)
	}
	if snap.Tasks[1].ParentTaskID != "main" || snap.Tasks[1].AssigneeID != "w2" || len(snap.Tasks[1].DependsOn) != 1 {
		t.Fatalf("sub snapshot = %#v", snap.Tasks[1])
	}
}

func TestPutProjectMeta_TaskMirrorRequired(t *testing.T) {
	store := ossfake.NewMemory()
	key := metaCommitKey("alpha-team", "pm1")
	original := []byte(`{"project_id":"pm1","title":"PM1","status":"active","plan_type":"dag","team_id":"alpha-team"}`)
	if err := store.PutObject(context.Background(), key, original); err != nil {
		t.Fatal(err)
	}
	h := metaWritePolicyHandler(t, store, true, false)
	h.SetWorkflowSync(func(context.Context, string, []byte) error { return nil })
	var snaps []TaskSyncSnapshot
	h.SetTaskSync(func(_ context.Context, snap TaskSyncSnapshot) error {
		snaps = append(snaps, snap)
		return errors.New("task module down")
	})
	body := `{"project_id":"pm1","title":"CHANGED","status":"active","team_id":"alpha-team","tasks":[{"task_id":"main","title":"main"},{"task_id":"sub","parent_task_id":"main","title":"sub"}]}`
	rec := putMetaRequest(t, h, store, key, body)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "taskforge_task_mirror_required") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(snaps) != 1 || len(snaps[0].Tasks) != 2 || snaps[0].Tasks[1].ParentTaskID != "main" {
		t.Fatalf("snapshot not mirrored: %#v", snaps)
	}
	got, err := store.GetObject(context.Background(), key)
	if err != nil || string(got) != string(original) {
		t.Fatalf("meta advanced despite failed task mirror: %q err=%v", got, err)
	}
	// Successful task mirror lets the commit through.
	h.SetTaskSync(func(_ context.Context, snap TaskSyncSnapshot) error {
		snaps = append(snaps, snap)
		return nil
	})
	rec = putMetaRequest(t, h, store, key, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if len(snaps) != 2 {
		t.Fatalf("task mirror calls = %d", len(snaps))
	}
	got, _ = store.GetObject(context.Background(), key)
	if !strings.Contains(string(got), "CHANGED") {
		t.Fatalf("commit not written: %s", got)
	}
}

func TestPutProjectMeta_TaskMirrorBestEffort(t *testing.T) {
	store := ossfake.NewMemory()
	key := metaCommitKey("alpha-team", "pm1")
	if err := store.PutObject(context.Background(), key, []byte(`{"project_id":"pm1","title":"PM1","status":"active","plan_type":"dag","team_id":"alpha-team"}`)); err != nil {
		t.Fatal(err)
	}
	h := metaWritePolicyHandler(t, store, false, false)
	h.SetWorkflowSync(func(context.Context, string, []byte) error { return nil })
	calls := 0
	h.SetTaskSync(func(_ context.Context, snap TaskSyncSnapshot) error {
		calls++
		return errors.New("ignored in best-effort mode")
	})
	rec := putMetaRequest(t, h, store, key, `{"project_id":"pm1","title":"PM2","status":"active","team_id":"alpha-team","tasks":[{"task_id":"main","title":"main"}]}`)
	if rec.Code != http.StatusOK || calls != 1 {
		t.Fatalf("status=%d calls=%d body=%s", rec.Code, calls, rec.Body.String())
	}
}
