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

func TestProjectStore(t *testing.T) {
	store, _ := tempStore(t)
	ctx := context.Background()
	project, err := store.CreateProject(ctx, CreateProjectInput{
		Key: "key-a", OwnerScope: "team", OwnerTeamID: "01TEAM00000000000000000001",
		Name: "Project A", ActorType: "human", ActorID: "h1",
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if len(project.UID) != 26 || project.Status != "active" || project.Key != "key-a" {
		t.Fatalf("project = %+v", project)
	}
	got, err := store.GetProject(ctx, project.UID)
	if err != nil || got.Name != "Project A" {
		t.Fatalf("get = %+v err=%v", got, err)
	}
	list, err := store.ListProjects(ctx, "01TEAM00000000000000000001", "", 10)
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %+v err=%v", list, err)
	}

	if _, err := store.CreateProject(ctx, CreateProjectInput{
		Key: "key-a", OwnerScope: "team", OwnerTeamID: "01TEAM00000000000000000001",
		Name: "Duplicate", ActorType: "human", ActorID: "h1",
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("duplicate err = %v", err)
	}
	if _, err := store.CreateProject(ctx, CreateProjectInput{Key: "g", OwnerScope: "global", Name: "Global", ActorType: "human", ActorID: "h1"}); err != nil {
		t.Fatalf("global: %v", err)
	}
	if _, err := store.CreateProject(ctx, CreateProjectInput{Key: "x", OwnerScope: "team", Name: "NoTeam", ActorType: "human", ActorID: "h1"}); err == nil {
		t.Fatal("missing owner_team_id accepted")
	}
	if _, err := store.CreateProject(ctx, CreateProjectInput{Key: "x", OwnerScope: "bogus", Name: "Bad", ActorType: "human", ActorID: "h1"}); err == nil {
		t.Fatal("invalid scope accepted")
	}
}

func TestProjectHTTPAPI(t *testing.T) {
	store, _ := tempStore(t)
	srv := httptest.NewServer((&API{Store: store}).Handler())
	defer srv.Close()

	do := func(method, path, body string) (int, map[string]any) {
		t.Helper()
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
		`{"project_key":"api-key","owner_scope":"team","owner_team_id":"01TEAM00000000000000000001","name":"API Project","actor_type":"human","actor_id":"h1"}`)
	if code != http.StatusCreated || created["project_key"] != "api-key" {
		t.Fatalf("create = %d %v", code, created)
	}
	uid, _ := created["project_uid"].(string)
	code, got := do(http.MethodGet, "/api/v1/projects/"+uid, "")
	if code != http.StatusOK || got["name"] != "API Project" {
		t.Fatalf("get = %d %v", code, got)
	}
	code, list := do(http.MethodGet, "/api/v1/projects?owner_team_id=01TEAM00000000000000000001", "")
	if code != http.StatusOK || list["total"] != float64(1) {
		t.Fatalf("list = %d %v", code, list)
	}
	code, _ = do(http.MethodPost, "/api/v1/projects",
		`{"project_key":"api-key","owner_scope":"team","owner_team_id":"01TEAM00000000000000000001","name":"Dup","actor_type":"human","actor_id":"h1"}`)
	if code != http.StatusConflict {
		t.Fatalf("duplicate = %d", code)
	}
	code, _ = do(http.MethodGet, "/api/v1/projects/missing", "")
	if code != http.StatusNotFound {
		t.Fatalf("missing = %d", code)
	}
}
