//go:build integration

package taskforge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestProjectLifecycle(t *testing.T) {
	store, _ := tempStore(t)
	ctx := context.Background()
	project, err := store.CreateProject(ctx, CreateProjectInput{
		Key: "life", OwnerScope: "team", OwnerTeamID: "01TEAM00000000000000000001",
		Name: "Lifecycle", ActorType: "human", ActorID: "h1",
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	paused, err := store.TransitionProject(ctx, project.UID, "pause", "human", "h1", "req-pause")
	if err != nil || paused.Status != "paused" || paused.Version != 2 {
		t.Fatalf("pause = %+v err=%v", paused, err)
	}
	resumed, err := store.TransitionProject(ctx, project.UID, "resume", "human", "h1", "")
	if err != nil || resumed.Status != "active" || resumed.Version != 3 {
		t.Fatalf("resume = %+v err=%v", resumed, err)
	}
	if _, err := store.CreateTask(ctx, CreateTaskInput{ID: "life-task", ProjectUID: project.UID, Title: "T", ActorType: "human", ActorID: "h1"}); err != nil {
		t.Fatalf("create task: %v", err)
	}
	if _, err := store.TransitionProject(ctx, project.UID, "complete", "human", "h1", ""); !errors.Is(err, ErrCompletionGate) {
		t.Fatalf("completion gate err = %v", err)
	}
	if _, err := store.Transition(ctx, TransitionInput{TaskID: "life-task", Action: "cancel", ActorType: "human", ActorID: "h1"}); err != nil {
		t.Fatalf("cancel task: %v", err)
	}
	completed, err := store.TransitionProject(ctx, project.UID, "complete", "human", "h1", "")
	if err != nil || completed.Status != "completed" || completed.Version != 4 {
		t.Fatalf("complete = %+v err=%v", completed, err)
	}
	if _, err := store.TransitionProject(ctx, project.UID, "pause", "human", "h1", ""); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("pause completed err = %v", err)
	}
}

func TestProjectLifecycleHTTP(t *testing.T) {
	store, _ := tempStore(t)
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
	code, created := do(http.MethodPost, "/api/v1/projects",
		`{"project_key":"http-life","owner_scope":"team","owner_team_id":"01TEAM00000000000000000001","name":"HTTP Life","actor_type":"human","actor_id":"h1"}`)
	if code != http.StatusCreated {
		t.Fatalf("create = %d %v", code, created)
	}
	uid, _ := created["project_uid"].(string)
	code, out := do(http.MethodPost, "/api/v1/projects/"+uid+":pause", `{"actor_type":"human","actor_id":"h1"}`)
	if code != http.StatusOK || out["status"] != "paused" {
		t.Fatalf("pause = %d %v", code, out)
	}
	code, out = do(http.MethodPost, "/api/v1/projects/"+uid+":resume", `{"actor_type":"human","actor_id":"h1"}`)
	if code != http.StatusOK || out["status"] != "active" {
		t.Fatalf("resume = %d %v", code, out)
	}
	code, out = do(http.MethodPost, "/api/v1/projects/"+uid+":cancel", `{"actor_type":"human","actor_id":"h1"}`)
	if code != http.StatusOK || out["status"] != "cancelled" {
		t.Fatalf("cancel = %d %v", code, out)
	}
}
