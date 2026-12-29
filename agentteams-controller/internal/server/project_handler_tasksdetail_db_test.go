package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	authpkg "github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/auth"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/oss/ossfake"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/taskforge"
)

// fakeProjectTasksDBReader is a projectTasksDBReader stub returning canned
// service task rows (the ListProjectTasks {"tasks": [...]} shape).
type fakeProjectTasksDBReader struct {
	calls      int
	lastUID    string
	lastClaims taskforge.Claims
	resp       []byte
	err        error
}

func (f *fakeProjectTasksDBReader) ListProjectTasks(_ context.Context, claims taskforge.Claims, projectUID string) ([]byte, error) {
	f.calls++
	f.lastUID = projectUID
	f.lastClaims = claims
	if f.err != nil {
		return nil, f.err
	}
	return f.resp, nil
}

func dbTasksResp(t *testing.T, rows []map[string]any) []byte {
	t.Helper()
	body, err := json.Marshal(map[string]any{"tasks": rows})
	if err != nil {
		t.Fatalf("marshal db rows: %v", err)
	}
	return body
}

func getWorkflowWithDB(t *testing.T, h *ProjectHandler, query string) workflowResponse {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/projects/p1/workflow"+query, nil)
	req.SetPathValue("id", "p1")
	req = withCaller(req, &authpkg.CallerIdentity{Role: authpkg.RoleAdmin, Username: "admin"})
	rec := httptest.NewRecorder()
	h.GetProjectWorkflow(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var wf workflowResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &wf); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return wf
}

func TestGetProjectWorkflow_IncludeTasksDBFallbackFillsMissing(t *testing.T) {
	store := ossfake.NewMemory()
	putProject(store, "shared/projects/p1/meta.json", map[string]any{
		"project_id": "p1",
		"title":      "Standalone",
		"status":     "active",
		"plan_type":  "dag",
		"tasks": []map[string]any{
			{"task_id": "t1", "title": "Task 1", "assigned_to": "@w1", "depends_on": []string{}, "status": "completed"},
			{"task_id": "t2", "title": "Task 2", "assigned_to": "@w2", "depends_on": []string{"t1"}, "status": "assigned"},
			{"task_id": "t3", "title": "Task 3", "depends_on": []string{"t1"}, "status": "planned"},
		},
	})
	// Only t1 has a TaskMeta file; t2/t3 are DB-native (R2/R3 cutover).
	putProject(store, "shared/tasks/t1/meta.json", map[string]any{
		"task_id": "t1", "project_id": "p1", "status": "completed",
		"summary": "file copy wins", "assigned_to": "@w1",
	})
	fake := &fakeProjectTasksDBReader{resp: dbTasksResp(t, []map[string]any{
		{
			"id": "t2", "project_uid": "p1", "title": "Task 2 (db)", "status": "assigned",
			"assignee_id": "w2", "main_task_id": "m1", "origin_room_id": "!exec2:matrix",
			"submission_id": "sub-2", "result_status": "PENDING", "cancel_reason": "",
		},
		{
			// Empty title: fall back to the graph node title.
			"id": "t3", "project_uid": "p1", "title": "", "status": "planned",
			"assignee_id": "w3", "main_task_id": "m1",
			"metadata_json": json.RawMessage(`{"room_id":"!exec3:matrix","source_room_id":"!src3:matrix"}`),
		},
		// Row for a task not in this graph: must be ignored.
		{"id": "t-other", "project_uid": "p1", "title": "Other", "status": "assigned"},
	})}
	h := newProjectTestHandler(t, store)
	h.projectTasksReader = fake

	wf := getWorkflowWithDB(t, h, "?includeTasks=true")
	if fake.calls != 1 || fake.lastUID != "p1" {
		t.Fatalf("DB fallback calls=%d lastUID=%q, want 1 call for p1", fake.calls, fake.lastUID)
	}
	if len(wf.TasksDetail) != 3 {
		t.Fatalf("tasks_detail=%+v, want 3 (file t1 + DB t2/t3)", wf.TasksDetail)
	}
	if wf.TasksDetail[0].TaskID != "t1" || wf.TasksDetail[1].TaskID != "t2" || wf.TasksDetail[2].TaskID != "t3" {
		t.Fatalf("tasks_detail order wrong: %+v", wf.TasksDetail)
	}
	// File entry is untouched by the DB row for the same id.
	if d := wf.TasksDetail[0]; d.Summary != "file copy wins" || d.Title != "" || d.MainTaskID != "" {
		t.Fatalf("t1 file entry changed by DB fallback: %+v", d)
	}
	d2 := wf.TasksDetail[1]
	if d2.Title != "Task 2 (db)" || d2.MainTaskID != "m1" || d2.Status != "assigned" ||
		d2.AssignedTo != "w2" || d2.RoomID != "!exec2:matrix" || d2.ProjectID != "p1" ||
		d2.SubmissionID != "sub-2" || d2.ResultStatus != "PENDING" {
		t.Fatalf("t2 DB-synthesized detail wrong: %+v", d2)
	}
	d3 := wf.TasksDetail[2]
	if d3.Title != "Task 3" || d3.AssignedTo != "w3" || d3.RoomID != "!exec3:matrix" || d3.SourceRoomID != "!src3:matrix" {
		t.Fatalf("t3 DB-synthesized detail wrong: %+v", d3)
	}
}

func TestGetProjectWorkflow_IncludeTasksDBErrorDegradesToFileOnly(t *testing.T) {
	store := ossfake.NewMemory()
	putProject(store, "shared/projects/p1/meta.json", map[string]any{
		"project_id": "p1", "title": "Standalone", "status": "active", "plan_type": "dag",
		"tasks": []map[string]any{
			{"task_id": "t1", "title": "Task 1", "status": "completed"},
			{"task_id": "t2", "title": "Task 2", "status": "assigned"},
		},
	})
	putProject(store, "shared/tasks/t1/meta.json", map[string]any{
		"task_id": "t1", "project_id": "p1", "status": "completed", "summary": "file only",
	})
	h := newProjectTestHandler(t, store)
	h.projectTasksReader = &fakeProjectTasksDBReader{err: errors.New("taskforge: unavailable")}

	wf := getWorkflowWithDB(t, h, "?includeTasks=true")
	if len(wf.TasksDetail) != 1 || wf.TasksDetail[0].TaskID != "t1" {
		t.Fatalf("tasks_detail=%+v, want file-only t1 on DB error", wf.TasksDetail)
	}
}

func TestGetProjectWorkflow_IncludeTasksDBNotCalledWhenAllFileFound(t *testing.T) {
	store := ossfake.NewMemory()
	putProject(store, "shared/projects/p1/meta.json", map[string]any{
		"project_id": "p1", "title": "Standalone", "status": "active", "plan_type": "dag",
		"tasks": []map[string]any{
			{"task_id": "t1", "title": "Task 1", "status": "completed"},
			{"task_id": "t2", "title": "Task 2", "status": "assigned"},
		},
	})
	putProject(store, "shared/tasks/t1/meta.json", map[string]any{
		"task_id": "t1", "project_id": "p1", "status": "completed", "summary": "one",
	})
	putProject(store, "shared/tasks/t2/meta.json", map[string]any{
		"task_id": "t2", "project_id": "p1", "status": "assigned", "summary": "two",
	})
	fake := &fakeProjectTasksDBReader{resp: dbTasksResp(t, []map[string]any{
		{"id": "t2", "project_uid": "p1", "title": "DB copy", "status": "assigned"},
	})}
	h := newProjectTestHandler(t, store)
	h.projectTasksReader = fake

	wf := getWorkflowWithDB(t, h, "?includeTasks=true")
	if fake.calls != 0 {
		t.Fatalf("DB fallback called %d times, want 0 when all tasks have files", fake.calls)
	}
	if len(wf.TasksDetail) != 2 || wf.TasksDetail[1].Summary != "two" {
		t.Fatalf("tasks_detail=%+v, want file-only entries", wf.TasksDetail)
	}
}

func TestGetProjectWorkflow_IncludeTasksDBNotCalledWithoutIncludeTasks(t *testing.T) {
	store := ossfake.NewMemory()
	putProject(store, "shared/projects/p1/meta.json", map[string]any{
		"project_id": "p1", "title": "Standalone", "status": "active", "plan_type": "dag",
		"tasks": []map[string]any{
			{"task_id": "t1", "title": "Task 1", "status": "completed"},
		},
	})
	fake := &fakeProjectTasksDBReader{resp: dbTasksResp(t, []map[string]any{
		{"id": "t1", "project_uid": "p1", "title": "DB copy", "status": "completed"},
	})}
	h := newProjectTestHandler(t, store)
	h.projectTasksReader = fake

	wf := getWorkflowWithDB(t, h, "")
	if fake.calls != 0 {
		t.Fatalf("DB fallback called %d times without includeTasks, want 0", fake.calls)
	}
	if len(wf.TasksDetail) != 0 {
		t.Fatalf("tasks_detail=%+v, want empty without includeTasks", wf.TasksDetail)
	}
}

// getWorkflowNoCaller issues the workflow request without any caller in
// context, matching cli-token / proxy paths where CallerFromContext
// returns nil.
func getWorkflowNoCaller(t *testing.T, h *ProjectHandler, query string) workflowResponse {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/projects/p1/workflow"+query, nil)
	req.SetPathValue("id", "p1")
	rec := httptest.NewRecorder()
	h.GetProjectWorkflow(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var wf workflowResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &wf); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return wf
}

func TestGetProjectWorkflow_IncludeTasksDBFallbackNilCallerUsesSystemClaims(t *testing.T) {
	store := ossfake.NewMemory()
	putProject(store, "shared/projects/p1/meta.json", map[string]any{
		"project_id": "p1", "title": "Standalone", "status": "active", "plan_type": "dag",
		"tasks": []map[string]any{
			{"task_id": "t1", "title": "Task 1", "status": "completed"},
			{"task_id": "t2", "title": "Task 2", "status": "assigned"},
		},
	})
	putProject(store, "shared/tasks/t1/meta.json", map[string]any{
		"task_id": "t1", "project_id": "p1", "status": "completed", "summary": "file copy",
	})
	fake := &fakeProjectTasksDBReader{resp: dbTasksResp(t, []map[string]any{
		{"id": "t2", "project_uid": "p1", "title": "Task 2 (db)", "status": "assigned", "assignee_id": "w2"},
	})}
	h := newProjectTestHandler(t, store)
	h.projectTasksReader = fake

	wf := getWorkflowNoCaller(t, h, "?includeTasks=true")
	if fake.calls != 1 || fake.lastUID != "p1" {
		t.Fatalf("DB fallback calls=%d lastUID=%q, want 1 call for p1 with nil caller", fake.calls, fake.lastUID)
	}
	if fake.lastClaims.ActorType != taskforge.ActorSystem || fake.lastClaims.ActorID != "controller" {
		t.Fatalf("nil-caller claims=%+v, want system/controller", fake.lastClaims)
	}
	if len(wf.TasksDetail) != 2 || wf.TasksDetail[1].TaskID != "t2" || wf.TasksDetail[1].Title != "Task 2 (db)" {
		t.Fatalf("tasks_detail=%+v, want file t1 + DB t2 with nil caller", wf.TasksDetail)
	}
}

func TestGetProjectWorkflow_IncludeTasksNilReaderKeepsFileOnly(t *testing.T) {
	store := ossfake.NewMemory()
	putProject(store, "shared/projects/p1/meta.json", map[string]any{
		"project_id": "p1", "title": "Standalone", "status": "active", "plan_type": "dag",
		"tasks": []map[string]any{
			{"task_id": "t1", "title": "Task 1", "status": "completed"},
			{"task_id": "t2", "title": "Task 2", "status": "assigned"},
		},
	})
	putProject(store, "shared/tasks/t1/meta.json", map[string]any{
		"task_id": "t1", "project_id": "p1", "status": "completed", "summary": "file only",
	})
	h := newProjectTestHandler(t, store) // no projectTasksReader: no DB access

	wf := getWorkflowWithDB(t, h, "?includeTasks=true")
	if len(wf.TasksDetail) != 1 || wf.TasksDetail[0].TaskID != "t1" {
		t.Fatalf("tasks_detail=%+v, want file-only t1 without a DB reader", wf.TasksDetail)
	}
}

// Empty graph (R2/R3 DB-native project: meta.json has no tasks, the
// workflow graph lives only in the DB) must still synthesize tasks_detail
// from ListProjectTasks rows instead of returning early.
func TestGetProjectWorkflow_IncludeTasksEmptyGraphSynthesizesFromDB(t *testing.T) {
	store := ossfake.NewMemory()
	putProject(store, "shared/projects/p1/meta.json", map[string]any{
		"project_id": "p1", "title": "DB-native", "status": "active", "plan_type": "dag",
		// No "tasks" key: meta.Tasks is empty.
	})
	fake := &fakeProjectTasksDBReader{resp: dbTasksResp(t, []map[string]any{
		{
			"id": "db1", "project_uid": "p1", "title": "DB Task 1", "status": "assigned",
			"assignee_id": "w1", "main_task_id": "m1", "origin_room_id": "!exec1:matrix",
			"parent_task_id": "db0", "submission_id": "sub-1", "result_status": "PENDING",
		},
		{
			"id": "db2", "project_uid": "p1", "title": "DB Task 2", "status": "planned",
			"assignee_id": "w2", "main_task_id": "m1",
			"metadata_json": json.RawMessage(`{"room_id":"!exec2:matrix","source_room_id":"!src2:matrix","summary":"from metadata"}`),
		},
	})}
	h := newProjectTestHandler(t, store)
	h.projectTasksReader = fake

	wf := getWorkflowWithDB(t, h, "?includeTasks=true")
	if fake.calls != 1 || fake.lastUID != "p1" {
		t.Fatalf("DB fallback calls=%d lastUID=%q, want 1 call for p1", fake.calls, fake.lastUID)
	}
	if len(wf.Nodes) != 0 {
		t.Fatalf("nodes=%+v, want 0 for empty graph", wf.Nodes)
	}
	if len(wf.TasksDetail) != 2 {
		t.Fatalf("tasks_detail=%+v, want 2 DB-synthesized entries for empty graph", wf.TasksDetail)
	}
	d1 := wf.TasksDetail[0]
	if d1.TaskID != "db1" || d1.Title != "DB Task 1" || d1.MainTaskID != "m1" ||
		d1.Status != "assigned" || d1.AssignedTo != "w1" || d1.RoomID != "!exec1:matrix" ||
		d1.ProjectID != "p1" || d1.ParentTaskID != "db0" || d1.SubmissionID != "sub-1" ||
		d1.ResultStatus != "PENDING" {
		t.Fatalf("db1 DB-synthesized detail wrong: %+v", d1)
	}
	d2 := wf.TasksDetail[1]
	if d2.TaskID != "db2" || d2.Title != "DB Task 2" || d2.AssignedTo != "w2" ||
		d2.RoomID != "!exec2:matrix" || d2.SourceRoomID != "!src2:matrix" || d2.Summary != "from metadata" {
		t.Fatalf("db2 DB-synthesized detail wrong: %+v", d2)
	}
}

// Loop plans take graphTasks from Loop.Tasks; an empty loop task list is
// the same empty-graph case and must use the DB rows.
func TestGetProjectWorkflow_IncludeTasksEmptyLoopGraphSynthesizesFromDB(t *testing.T) {
	store := ossfake.NewMemory()
	putProject(store, "shared/projects/p1/meta.json", map[string]any{
		"project_id": "p1", "title": "Loop DB-native", "status": "active", "plan_type": "loop",
		"loop": map[string]any{"goal": "g", "stop_condition": "s", "status": "active"},
	})
	fake := &fakeProjectTasksDBReader{resp: dbTasksResp(t, []map[string]any{
		{"id": "lt1", "project_uid": "p1", "title": "Loop Task 1", "status": "assigned", "assignee_id": "w1"},
	})}
	h := newProjectTestHandler(t, store)
	h.projectTasksReader = fake

	wf := getWorkflowWithDB(t, h, "?includeTasks=true")
	if len(wf.TasksDetail) != 1 || wf.TasksDetail[0].TaskID != "lt1" || wf.TasksDetail[0].Title != "Loop Task 1" {
		t.Fatalf("tasks_detail=%+v, want 1 DB-synthesized entry for empty loop graph", wf.TasksDetail)
	}
}

func TestGetProjectWorkflow_IncludeTasksEmptyGraphDBErrorDegrades(t *testing.T) {
	store := ossfake.NewMemory()
	putProject(store, "shared/projects/p1/meta.json", map[string]any{
		"project_id": "p1", "title": "DB-native", "status": "active", "plan_type": "dag",
	})
	h := newProjectTestHandler(t, store)
	h.projectTasksReader = &fakeProjectTasksDBReader{err: errors.New("taskforge: unavailable")}

	wf := getWorkflowWithDB(t, h, "?includeTasks=true")
	if len(wf.TasksDetail) != 0 {
		t.Fatalf("tasks_detail=%+v, want empty on DB error for empty graph", wf.TasksDetail)
	}
}

func TestGetProjectWorkflow_IncludeTasksEmptyGraphMalformedDBDegrades(t *testing.T) {
	store := ossfake.NewMemory()
	putProject(store, "shared/projects/p1/meta.json", map[string]any{
		"project_id": "p1", "title": "DB-native", "status": "active", "plan_type": "dag",
	})
	h := newProjectTestHandler(t, store)
	h.projectTasksReader = &fakeProjectTasksDBReader{resp: []byte(`not-json`)}

	wf := getWorkflowWithDB(t, h, "?includeTasks=true")
	if len(wf.TasksDetail) != 0 {
		t.Fatalf("tasks_detail=%+v, want empty on malformed DB response", wf.TasksDetail)
	}
}

func TestGetProjectWorkflow_IncludeTasksEmptyGraphNoReaderStaysEmpty(t *testing.T) {
	store := ossfake.NewMemory()
	putProject(store, "shared/projects/p1/meta.json", map[string]any{
		"project_id": "p1", "title": "DB-native", "status": "active", "plan_type": "dag",
	})
	h := newProjectTestHandler(t, store) // no projectTasksReader

	wf := getWorkflowWithDB(t, h, "?includeTasks=true")
	if len(wf.TasksDetail) != 0 {
		t.Fatalf("tasks_detail=%+v, want empty without a DB reader", wf.TasksDetail)
	}
}
