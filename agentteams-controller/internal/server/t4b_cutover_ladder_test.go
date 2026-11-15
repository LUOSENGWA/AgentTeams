package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	authpkg "github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/auth"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/oss/ossfake"
)

// TestT4bCutoverLadder walks the T4b/W1-W5 flag ladder on one project:
// best-effort dual write -> required dual write (workflow + tasks) -> stopped
// meta writes -> DB read cutover with meta fallback. The controller-side
// cutover policy must stay consistent across the whole ladder.
func TestT4bCutoverLadder(t *testing.T) {
	admin := &authpkg.CallerIdentity{Role: authpkg.RoleAdmin, Username: "admin"}
	newHandler := func() (*ProjectHandler, *ossfake.Memory, string) {
		store := ossfake.NewMemory()
		key := "teams/alpha-team/shared/projects/p1/meta.json"
		putProject(store, key, map[string]any{
			"project_id": "p1", "title": "P1", "status": "active", "plan_type": "dag", "team_id": "alpha-team",
			"tasks": []any{map[string]any{"task_id": "m1", "title": "M1", "status": "planned"}},
		})
		h := newSnapshotTestHandler(t, store, team("alpha-team"))
		var syncs []string
		h.SetWorkflowSync(func(_ context.Context, uid string, _ []byte) error {
			syncs = append(syncs, "workflow:"+uid)
			return nil
		})
		h.SetTaskSync(func(_ context.Context, snap TaskSyncSnapshot) error {
			syncs = append(syncs, "tasks:"+snap.ProjectUID)
			return nil
		})
		t.Cleanup(func() {})
		return h, store, key
	}
	pause := func(h *ProjectHandler, id string) (int, string) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/projects/"+id+"/pause", strings.NewReader(`{"reason":"ladder"}`))
		req.SetPathValue("id", id)
		req = withCaller(req, admin)
		rec := httptest.NewRecorder()
		h.PauseProject(rec, req)
		return rec.Code, rec.Body.String()
	}

	// W1/W2: best-effort dual write mirrors both workflow and task projection.
	t.Run("best_effort", func(t *testing.T) {
		h, store, key := newHandler()
		h.SetMetaWritePolicy(false, false)
		var got TaskSyncSnapshot
		h.SetTaskSync(func(_ context.Context, snap TaskSyncSnapshot) error {
			got = snap
			return nil
		})
		if code, body := pause(h, "p1"); code != http.StatusOK {
			t.Fatalf("pause status=%d body=%s", code, body)
		}
		raw, err := store.GetObject(context.Background(), key)
		if err != nil || !strings.Contains(string(raw), "paused") {
			t.Fatalf("meta not written: %q err=%v", raw, err)
		}
		// The task mirror observes the committed projection (task count).
		if got.ProjectUID != "p1" || len(got.Tasks) != 1 || got.Tasks[0].TaskID != "m1" {
			t.Fatalf("task snapshot = %#v", got)
		}
	})

	// W4: required dual write blocks the commit when either mirror fails.
	t.Run("required", func(t *testing.T) {
		h, store, key := newHandler()
		h.SetMetaWritePolicy(true, false)
		h.SetTaskSync(func(context.Context, TaskSyncSnapshot) error {
			return errors.New("task module down")
		})
		before, _ := store.GetObject(context.Background(), key)
		code, body := pause(h, "p1")
		if code != http.StatusBadGateway || !strings.Contains(body, "taskforge_task_mirror_required") {
			t.Fatalf("required task mirror: status=%d body=%s", code, body)
		}
		after, _ := store.GetObject(context.Background(), key)
		if string(before) != string(after) {
			t.Fatal("meta advanced despite failed required task mirror")
		}
	})

	// W5: stopped meta writes refuse every commit with meta_writes_stopped.
	t.Run("stopped", func(t *testing.T) {
		h, _, _ := newHandler()
		h.SetMetaWritePolicy(true, true)
		code, body := pause(h, "p1")
		if code != http.StatusConflict || !strings.Contains(body, "meta_writes_stopped") {
			t.Fatalf("stopped writes: status=%d body=%s", code, body)
		}
	})

	// W3: read cutover serves the DB projection and falls back to meta on error.
	t.Run("read_cutover", func(t *testing.T) {
		h, _, _ := newHandler()
		h.SetWorkflowRead(func(_ context.Context, uid string) (*DBWorkflowView, error) {
			if uid != "p1" {
				t.Fatalf("read uid = %q", uid)
			}
			return &DBWorkflowView{InstanceID: "wf-1", Status: "active", Nodes: []DBWorkflowNode{{NodeKey: "n1", Title: "N1", Status: "planned"}}}, nil
		})
		get := func() *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/projects/p1/workflow", nil)
			req.SetPathValue("id", "p1")
			req = withCaller(req, admin)
			rec := httptest.NewRecorder()
			h.GetProjectWorkflow(rec, req)
			return rec
		}
		rec := get()
		if rec.Code != http.StatusOK || rec.Header().Get("X-Workflow-Source") != "db" {
			t.Fatalf("db read: status=%d source=%q body=%s", rec.Code, rec.Header().Get("X-Workflow-Source"), rec.Body.String())
		}
		var view struct {
			Nodes []struct {
				ID string `json:"id"`
			} `json:"nodes"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
			t.Fatal(err)
		}
		if len(view.Nodes) != 1 || view.Nodes[0].ID != "n1" {
			t.Fatalf("db view = %#v", view)
		}
		h.SetWorkflowRead(func(context.Context, string) (*DBWorkflowView, error) {
			return nil, context.DeadlineExceeded
		})
		rec = get()
		if rec.Code != http.StatusOK || rec.Header().Get("X-Workflow-Source") != "meta" {
			t.Fatalf("fallback read: status=%d source=%q", rec.Code, rec.Header().Get("X-Workflow-Source"))
		}
	})
}
