//go:build integration

package taskforge

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestCheckpoints(t *testing.T) {
	store, db := tempStore(t)
	ctx := context.Background()
	const project = "01PROJECTCHECKPOINTS00001"
	seedProject(t, db, project, "active")
	store.Now = func() time.Time { return time.Date(2026, 11, 13, 14, 30, 0, 0, time.UTC) }
	if _, err := store.CreateTask(ctx, CreateTaskInput{ID: "ckpt-task", ProjectUID: project, Title: "C", ActorType: "human", ActorID: "h1"}); err != nil {
		t.Fatalf("create: %v", err)
	}
	claimed, err := store.Transition(ctx, TransitionInput{TaskID: "ckpt-task", Action: "claim", ActorType: "worker", ActorID: "w1", LeaseTTL: time.Minute})
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if _, err := store.Transition(ctx, TransitionInput{TaskID: "ckpt-task", Action: "submit", ActorType: "worker", ActorID: "w1", LeaseID: claimed.LeaseID, ResultRef: "r1"}); err != nil {
		t.Fatalf("submit: %v", err)
	}
	checkpoint, err := store.CreateCheckpoint(ctx, "ckpt-task", "manual", "submitted", "leader", "l1", "req-ckpt")
	if err != nil || checkpoint.Seq != 1 || checkpoint.Kind != "manual" {
		t.Fatalf("create checkpoint = %+v err=%v", checkpoint, err)
	}
	if _, err := store.Transition(ctx, TransitionInput{TaskID: "ckpt-task", Action: "accept", ActorType: "leader", ActorID: "l1"}); err != nil {
		t.Fatalf("accept: %v", err)
	}

	dry, err := store.RestoreCheckpoint(ctx, "ckpt-task", checkpoint.ID, true, "leader", "l1", "")
	if err != nil || !dry.DryRun || !dry.Changed || dry.Current.Status != "completed" {
		t.Fatalf("dry run = %+v err=%v", dry, err)
	}
	current, _ := store.GetTask(ctx, "ckpt-task")
	if current.Status != "completed" {
		t.Fatalf("dry run wrote: %+v", current)
	}

	result, err := store.RestoreCheckpoint(ctx, "ckpt-task", checkpoint.ID, false, "leader", "l1", "req-restore")
	if err != nil || result.Target.Status != "submitted" || result.Target.ResultRef != "r1" {
		t.Fatalf("restore = %+v err=%v", result, err)
	}
	if result.Target.LeaseID != "" {
		t.Fatalf("restore kept lease: %+v", result.Target)
	}
	if result.PreRestoreCheckpoint == "" {
		t.Fatal("missing pre_restore checkpoint")
	}
	list, err := store.ListCheckpoints(ctx, "ckpt-task", 10)
	if err != nil || len(list) != 2 {
		t.Fatalf("checkpoints = %+v err=%v", list, err)
	}
	var events int
	if err := db.QueryRow("SELECT COUNT(*) FROM task_events WHERE task_id = 'ckpt-task' AND kind = 'restored'").Scan(&events); err != nil || events != 1 {
		t.Fatalf("restored events = %d err=%v", events, err)
	}
}

func TestCheckpointHTTP(t *testing.T) {
	store, db := tempStore(t)
	const project = "01PROJECTCHECKPOINTHTTP01"
	seedProject(t, db, project, "active")
	if _, err := store.CreateTask(context.Background(), CreateTaskInput{ID: "ckpt-http", ProjectUID: project, Title: "C", ActorType: "human", ActorID: "h1"}); err != nil {
		t.Fatalf("seed: %v", err)
	}
	srv := httptest.NewServer((&API{Store: store}).Handler())
	defer srv.Close()
	do := func(method, path, body string) (int, map[string]any) {
		req, _ := http.NewRequest(method, srv.URL+path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return resp.StatusCode, out
	}
	code, created := do(http.MethodPost, "/api/v1/tasks/ckpt-http/checkpoints",
		`{"kind":"manual","name":"before","actor_type":"leader","actor_id":"l1"}`)
	if code != http.StatusCreated || created["seq"] != float64(1) {
		t.Fatalf("create = %d %v", code, created)
	}
	cid, _ := created["checkpoint_id"].(string)
	code, list := do(http.MethodGet, "/api/v1/tasks/ckpt-http/checkpoints", "")
	if code != http.StatusOK || list["total"] != float64(1) {
		t.Fatalf("list = %d %v", code, list)
	}
	code, got := do(http.MethodGet, "/api/v1/tasks/ckpt-http/checkpoints/"+cid, "")
	if code != http.StatusOK || got["checkpoint_id"] != cid {
		t.Fatalf("get = %d %v", code, got)
	}
	code, dry := do(http.MethodPost, "/api/v1/tasks/ckpt-http/checkpoints/"+cid+":restore",
		`{"dry_run":true,"actor_type":"leader","actor_id":"l1"}`)
	if code != http.StatusOK || dry["dry_run"] != true {
		t.Fatalf("dry = %d %v", code, dry)
	}
	code, restored := do(http.MethodPost, "/api/v1/tasks/ckpt-http/checkpoints/"+cid+":restore",
		`{"actor_type":"leader","actor_id":"l1"}`)
	if code != http.StatusOK || restored["changed"] != false {
		t.Fatalf("restore = %d %v", code, restored)
	}
}
