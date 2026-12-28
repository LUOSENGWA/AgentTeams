package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	v1beta1 "github.com/agentscope-ai/AgentTeams/agentteams-controller/api/v1beta1"
	authpkg "github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/auth"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/oss/ossfake"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// teamCRWithEffective builds a Team CR whose effective storage name
// differs from the CR name (spec.teamName), the dual-prefix case the
// list endpoint translates and the detail path previously did not.
func teamCRWithEffective(crName, effective string) *v1beta1.Team {
	return &v1beta1.Team{
		ObjectMeta: metav1.ObjectMeta{Name: crName, Namespace: "default"},
		Spec:       v1beta1.TeamSpec{TeamName: effective},
	}
}

func getTaskMetaReq(t *testing.T, url, id string, caller *authpkg.CallerIdentity) *http.Request {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, url, nil)
	req.SetPathValue("id", id)
	return withCaller(req, caller)
}

// Regression (T-33, main detail): ?team=<CR name> must find a task stored
// under the effective prefix, and ?team=<effective> a task stored under
// the CR prefix. Before the fix the qualifier was compared verbatim
// against the storage segment, so both spellings 404'd.
func TestGetTaskMeta_TeamQualifierAcceptsCRAndEffectiveNames(t *testing.T) {
	cases := []struct {
		name      string
		key       string
		qualifier string
	}{
		{"crQualifierEffectiveStorage", "teams/alpha-eff/shared/tasks/t1/meta.json", "alpha"},
		{"effectiveQualifierCRStorage", "teams/alpha/shared/tasks/t1/meta.json", "alpha-eff"},
		{"crQualifierCRStorage", "teams/alpha/shared/tasks/t1/meta.json", "alpha"},
		{"effectiveQualifierEffectiveStorage", "teams/alpha-eff/shared/tasks/t1/meta.json", "alpha-eff"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := ossfake.NewMemory()
			putProject(store, tc.key, map[string]any{
				"task_id": "t1", "task_kind": "main", "status": "in_progress",
			})
			h := newProjectTestHandler(t, store, teamCRWithEffective("alpha", "alpha-eff"))
			req := getTaskMetaReq(t, "/api/v1/tasks/t1/meta?team="+tc.qualifier, "t1",
				&authpkg.CallerIdentity{Role: authpkg.RoleAdmin})
			rec := httptest.NewRecorder()
			h.GetTaskMeta(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("?team=%s: %d %s", tc.qualifier, rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), `"task_id":"t1"`) {
				t.Fatalf("wrong task returned: %s", rec.Body.String())
			}
		})
	}
}

// Regression (T-33, main detail): GetTaskResource (the detail endpoint)
// must find a main task under a prefix no Team CR yields, even when
// another same-id task exists in an enumerated team and the caller
// qualifies the orphan team. Discovery used to run only when the
// enumerated prefixes found nothing at all.
func TestGetTaskResource_DiscoversOrphanPrefixWithTeamQualifier(t *testing.T) {
	store := ossfake.NewMemory()
	putProject(store, "teams/alpha/shared/tasks/t1/meta.json", map[string]any{
		"task_id": "t1", "task_kind": "main", "status": "in_progress",
	})
	putProject(store, "teams/orphan/shared/tasks/t1/meta.json", map[string]any{
		"task_id": "t1", "task_kind": "main", "status": "in_progress",
	})
	h := newProjectTestHandler(t, store, team("alpha"))
	req := getTaskMetaReq(t, "/api/v1/tasks/t1?team=orphan", "t1",
		&authpkg.CallerIdentity{Role: authpkg.RoleAdmin})
	rec := httptest.NewRecorder()
	h.GetTaskResource(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GetTaskResource orphan ?team=: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"id":"t1"`) || !strings.Contains(rec.Body.String(), `"team":"orphan"`) {
		t.Fatalf("wrong task returned: %s", rec.Body.String())
	}
}

// Regression (T-33, main detail): a TeamLeader caller whose CR name is
// the storage segment (task stored under the CR prefix, not the
// effective one) must not be denied as a foreign team.
func TestGetTaskMeta_TeamLeaderAccessByCRPrefix(t *testing.T) {
	store := ossfake.NewMemory()
	putProject(store, "teams/alpha/shared/tasks/t1/meta.json", map[string]any{
		"task_id": "t1", "task_kind": "main", "status": "in_progress",
	})
	h := newProjectTestHandler(t, store, teamCRWithEffective("alpha", "alpha-eff"))
	req := getTaskMetaReq(t, "/api/v1/tasks/t1/meta", "t1",
		&authpkg.CallerIdentity{Role: authpkg.RoleTeamLeader, Team: "alpha"})
	rec := httptest.NewRecorder()
	h.GetTaskMeta(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("leader CR-prefix access: %d %s", rec.Code, rec.Body.String())
	}
}
