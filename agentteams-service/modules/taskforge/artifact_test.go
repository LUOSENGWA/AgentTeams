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
	"strings"
	"testing"
)

func TestArtifacts(t *testing.T) {
	store, db := tempStore(t)
	ctx := context.Background()
	const project = "01PROJECTARTIFACTS0000001"
	seedProject(t, db, project, "active")
	if _, err := store.CreateTask(ctx, CreateTaskInput{ID: "art-task", ProjectUID: project, Title: "A", ActorType: "human", ActorID: "h1"}); err != nil {
		t.Fatalf("create task: %v", err)
	}
	sha := strings.Repeat("a", 64)
	first, err := store.AddArtifact(ctx, AddArtifactInput{
		TaskID: "art-task", Name: "out.txt", ObjectKey: "tasks/art-task/out.txt",
		SHA256: sha, Size: 12, ActorType: "worker", ActorID: "w1",
	})
	if err != nil || first.Version != 1 || first.Size != 12 {
		t.Fatalf("add = %+v err=%v", first, err)
	}
	second, err := store.AddArtifact(ctx, AddArtifactInput{
		TaskID: "art-task", Name: "out.txt", ObjectKey: "tasks/art-task/out.txt",
		SHA256: strings.Repeat("b", 64), Size: 13, ActorType: "worker", ActorID: "w1",
	})
	if err != nil || second.Version != 2 {
		t.Fatalf("second = %+v err=%v", second, err)
	}
	list, err := store.ListArtifacts(ctx, "art-task", 10)
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %+v err=%v", list, err)
	}
	if _, err := store.AddArtifact(ctx, AddArtifactInput{TaskID: "art-task", Name: "x", ObjectKey: "x", SHA256: "bad"}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("bad sha err = %v", err)
	}
	if _, err := store.AddArtifact(ctx, AddArtifactInput{TaskID: "missing", Name: "x", ObjectKey: "x", SHA256: sha}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing task err = %v", err)
	}
}

func TestArtifactHTTP(t *testing.T) {
	store, db := tempStore(t)
	const project = "01PROJECTARTIFACTHTTP00001"
	seedProject(t, db, project, "active")
	if _, err := store.CreateTask(context.Background(), CreateTaskInput{ID: "art-http", ProjectUID: project, Title: "A", ActorType: "human", ActorID: "h1"}); err != nil {
		t.Fatalf("seed task: %v", err)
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
	body := `{"name":"r.txt","object_key":"k/r.txt","sha256":"` + strings.Repeat("c", 64) + `","size":3,"actor_type":"worker","actor_id":"w1"}`
	code, created := do(http.MethodPost, "/api/v1/tasks/art-http/artifacts", body)
	if code != http.StatusCreated || created["version"] != float64(1) {
		t.Fatalf("create = %d %v", code, created)
	}
	code, list := do(http.MethodGet, "/api/v1/tasks/art-http/artifacts", "")
	if code != http.StatusOK || list["total"] != float64(1) {
		t.Fatalf("list = %d %v", code, list)
	}
	code, _ = do(http.MethodPost, "/api/v1/tasks/art-http/artifacts", `{"name":"bad","object_key":"k","sha256":"short"}`)
	if code != http.StatusBadRequest {
		t.Fatalf("bad sha = %d", code)
	}
}
