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
	"time"
)

func TestLoops(t *testing.T) {
	store, db := tempStore(t)
	ctx := context.Background()
	const project = "01PROJECTLOOPS000000000001"
	seedProject(t, db, project, "active")
	now := time.Date(2026, 11, 13, 15, 0, 0, 0, time.UTC)
	store.Now = func() time.Time { return now }

	loop, err := store.CreateLoop(ctx, CreateLoopInput{
		TeamUID: "01TEAM00000000000000000001", ProjectUID: project, Name: "L1",
		Goal: "goal", Trigger: json.RawMessage(`{"kind":"interval"}`), MaxIterations: 3,
		ActorType: "human", ActorID: "h1",
	})
	if err != nil || loop.Status != "active" || loop.MaxIterations == nil || *loop.MaxIterations != 3 {
		t.Fatalf("create = %+v err=%v", loop, err)
	}
	if _, err := store.CreateLoop(ctx, CreateLoopInput{
		TeamUID: "01TEAM00000000000000000001", ProjectUID: project, Name: "no-max",
		Trigger: json.RawMessage(`{}`), ActorType: "human", ActorID: "h1",
	}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("missing max_iterations err = %v", err)
	}
	if _, err := store.CreateLoop(ctx, CreateLoopInput{
		TeamUID: "01TEAM00000000000000000001", ProjectUID: project, Name: "bad-trigger",
		Trigger: json.RawMessage(`{bad}`), MaxIterations: 1, ActorType: "human", ActorID: "h1",
	}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("bad trigger err = %v", err)
	}
	if _, err := store.CreateLoop(ctx, CreateLoopInput{
		TeamUID: "01TEAM00000000000000000001", ProjectUID: "01MISSINGLOOPPROJECT000001",
		Name: "no-project", Trigger: json.RawMessage(`{}`), MaxIterations: 1,
		ActorType: "human", ActorID: "h1",
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing project err = %v", err)
	}

	paused, err := store.SetLoopStatus(ctx, loop.ID, "pause", "human", "h1", "req-pause")
	if err != nil || paused.Status != "paused" || paused.Version != 2 {
		t.Fatalf("pause = %+v err=%v", paused, err)
	}
	if _, err := store.SetLoopStatus(ctx, loop.ID, "pause", "human", "h1", ""); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("double pause err = %v", err)
	}
	if _, err := store.TriggerLoop(ctx, loop.ID); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("paused trigger err = %v", err)
	}
	if _, err := store.SetLoopStatus(ctx, loop.ID, "resume", "human", "h1", ""); err != nil {
		t.Fatalf("resume: %v", err)
	}
	occurrence, err := store.TriggerLoop(ctx, loop.ID)
	if err != nil || occurrence.Status != "pending" || occurrence.TriggerKind != "manual" {
		t.Fatalf("trigger = %+v err=%v", occurrence, err)
	}
	if _, err := store.TriggerLoop(ctx, loop.ID); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate trigger err = %v", err)
	}
	occurrences, err := store.ListLoopOccurrences(ctx, loop.ID, 10)
	if err != nil || len(occurrences) != 1 {
		t.Fatalf("occurrences = %+v err=%v", occurrences, err)
	}
	list, err := store.ListLoops(ctx, project, "active", 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %+v err=%v", list, err)
	}
}

func TestLoopHTTP(t *testing.T) {
	store, db := tempStore(t)
	const project = "01PROJECTLOOPHTTP00000001"
	seedProject(t, db, project, "active")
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
	body := `{"team_uid":"01TEAM00000000000000000001","project_uid":"` + project + `","name":"HTTP Loop","trigger":{"kind":"interval"},"max_iterations":2,"actor_type":"human","actor_id":"h1"}`
	code, created := do(http.MethodPost, "/api/v1/loops", body)
	if code != http.StatusCreated || created["status"] != "active" {
		t.Fatalf("create = %d %v", code, created)
	}
	id, _ := created["id"].(string)
	code, got := do(http.MethodGet, "/api/v1/loops/"+id, "")
	if code != http.StatusOK || got["name"] != "HTTP Loop" {
		t.Fatalf("get = %d %v", code, got)
	}
	code, list := do(http.MethodGet, "/api/v1/loops?project_uid="+project, "")
	if code != http.StatusOK || list["total"] != float64(1) {
		t.Fatalf("list = %d %v", code, list)
	}
	code, out := do(http.MethodPost, "/api/v1/loops/"+id+":pause", `{"actor_type":"human","actor_id":"h1"}`)
	if code != http.StatusOK || out["status"] != "paused" {
		t.Fatalf("pause = %d %v", code, out)
	}
	code, out = do(http.MethodPost, "/api/v1/loops/"+id+":resume", `{"actor_type":"human","actor_id":"h1"}`)
	if code != http.StatusOK || out["status"] != "active" {
		t.Fatalf("resume = %d %v", code, out)
	}
	code, occ := do(http.MethodPost, "/api/v1/loops/"+id+":trigger", "")
	if code != http.StatusCreated || occ["status"] != "pending" {
		t.Fatalf("trigger = %d %v", code, occ)
	}
	occID, _ := occ["id"].(string)
	code, list = do(http.MethodGet, "/api/v1/loops/"+id+"/occurrences", "")
	if code != http.StatusOK || list["total"] != float64(1) {
		t.Fatalf("occurrences = %d %v", code, list)
	}
	code, claimed := do(http.MethodPost, "/api/v1/loops/"+id+"/occurrences/"+occID+":claim",
		`{"holder_type":"worker","holder_id":"w1","lease_ttl_seconds":60}`)
	if code != http.StatusOK || claimed["status"] != "claimed" {
		t.Fatalf("claim = %d %v", code, claimed)
	}
	code, iteration := do(http.MethodPost, "/api/v1/loops/"+id+"/iterations",
		`{"occurrence_id":"`+occID+`","executor_type":"worker","executor_id":"w1","critic_type":"leader","critic_id":"l1"}`)
	if code != http.StatusCreated || iteration["n"] != float64(1) {
		t.Fatalf("iteration = %d %v", code, iteration)
	}
	iterID, _ := iteration["id"].(string)
	code, list = do(http.MethodGet, "/api/v1/loops/"+id+"/iterations", "")
	if code != http.StatusOK || list["total"] != float64(1) {
		t.Fatalf("iterations = %d %v", code, list)
	}
	code, finished := do(http.MethodPost, "/api/v1/loops/"+id+"/iterations/"+iterID+":finish",
		`{"review_verdict":"achieved","next_action":"end","summary":"done"}`)
	if code != http.StatusOK || finished["status"] != "completed" {
		t.Fatalf("finish = %d %v", code, finished)
	}
}
