package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	authpkg "github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/auth"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/oss/ossfake"
)

// Regression (T-33, main detail): the task index keys records by the meta's
// task_id FIELD, but the detail path only looked up the directory name.
// A meta stored under a directory other than its task_id (imported/legacy
// records) listed in the index yet 404'd on detail. The content fallback
// matches on the field, like the index does.
func TestGetTaskMeta_DiscoversMetaByTaskIDField(t *testing.T) {
	store := ossfake.NewMemory()
	putProject(store, "teams/alpha/shared/tasks/legacy-dir/meta.json", map[string]any{
		"task_id": "main", "task_kind": "main", "status": "in_progress",
	})
	h := newProjectTestHandler(t, store, team("alpha"))
	req := getTaskMetaReq(t, "/api/v1/tasks/main/meta", "main",
		&authpkg.CallerIdentity{Role: authpkg.RoleAdmin})
	rec := httptest.NewRecorder()
	h.GetTaskMeta(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("field-matched meta: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"task_id":"main"`) {
		t.Fatalf("wrong task returned: %s", rec.Body.String())
	}
}

func TestGetTaskResource_DiscoversMetaByTaskIDField(t *testing.T) {
	store := ossfake.NewMemory()
	putProject(store, "teams/alpha/shared/tasks/legacy-dir/meta.json", map[string]any{
		"task_id": "main", "task_kind": "main", "status": "in_progress",
		"title": "Main task", "tasks": []any{},
	})
	h := newProjectTestHandler(t, store, team("alpha"))
	req := getTaskMetaReq(t, "/api/v1/tasks/main", "main",
		&authpkg.CallerIdentity{Role: authpkg.RoleAdmin})
	rec := httptest.NewRecorder()
	h.GetTaskResource(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("field-matched resource: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"id":"main"`) {
		t.Fatalf("wrong task returned: %s", rec.Body.String())
	}
}

// Regression (T-33, main detail): a team storage segment that is not a
// single path component ("a/b") is rejected by the directory discovery's
// single-segment rule; the content fallback still finds the meta and
// reports the full segment as the team.
func TestGetTaskMeta_DiscoversMultiSegmentTeamPrefix(t *testing.T) {
	store := ossfake.NewMemory()
	putProject(store, "teams/a/b/shared/tasks/main/meta.json", map[string]any{
		"task_id": "main", "task_kind": "main", "status": "in_progress",
	})
	h := newProjectTestHandler(t, store, team("alpha"))
	req := getTaskMetaReq(t, "/api/v1/tasks/main/meta", "main",
		&authpkg.CallerIdentity{Role: authpkg.RoleAdmin})
	rec := httptest.NewRecorder()
	h.GetTaskMeta(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("multi-segment prefix: %d %s", rec.Code, rec.Body.String())
	}
}

// Regression (T-33, main detail): two metas carrying the same task_id
// field in different scopes stay ambiguous (409) without ?team=, exactly
// like the directory-shaped hits.
func TestGetTaskMeta_ContentFallbackAmbiguous(t *testing.T) {
	store := ossfake.NewMemory()
	putProject(store, "teams/alpha/shared/tasks/dir-a/meta.json", map[string]any{
		"task_id": "main", "task_kind": "main", "status": "in_progress",
	})
	putProject(store, "shared/tasks/dir-b/meta.json", map[string]any{
		"task_id": "main", "task_kind": "main", "status": "in_progress",
	})
	h := newProjectTestHandler(t, store, team("alpha"))
	req := getTaskMetaReq(t, "/api/v1/tasks/main/meta", "main",
		&authpkg.CallerIdentity{Role: authpkg.RoleAdmin})
	rec := httptest.NewRecorder()
	h.GetTaskMeta(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("ambiguous field matches: %d %s", rec.Code, rec.Body.String())
	}
}
