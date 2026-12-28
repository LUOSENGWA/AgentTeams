package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	authpkg "github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/auth"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/oss/ossfake"
)

// Regression (T-33): a main task stored under a team prefix that Team CR
// enumeration no longer yields (renamed/deleted Team) must not 404.
// The discovery fallback in resolveTaskMetaCommitKey finds it.
func TestGetTaskMetaDiscoversUnenumeratedTeamPrefix(t *testing.T) {
	store := ossfake.NewMemory()
	// Only "alpha" is enumerated; the task lives under "orphan-team".
	putProject(store, "teams/orphan-team/shared/tasks/t-orphan/meta.json", map[string]any{
		"task_id": "t-orphan", "task_kind": "main", "status": "in_progress",
	})
	h := newProjectTestHandler(t, store, teamWithRoster("alpha"))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/tasks/t-orphan/meta", nil)
	req.SetPathValue("id", "t-orphan")
	req = withCaller(req, &authpkg.CallerIdentity{Role: authpkg.RoleAdmin})
	rec := httptest.NewRecorder()
	h.GetTaskMeta(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GetTaskMeta orphan prefix: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"task_id":"t-orphan"`) {
		t.Fatalf("wrong task returned: %s", rec.Body.String())
	}
}
