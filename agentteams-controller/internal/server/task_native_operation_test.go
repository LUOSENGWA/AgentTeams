package server

import (
	"context"
	"encoding/json"
	authpkg "github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/auth"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/oss/ossfake"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/service"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func callNativeOperation(h *ProjectHandler, caller *authpkg.CallerIdentity, request map[string]any) (*httptest.ResponseRecorder, map[string]any) {
	data, _ := json.Marshal(request)
	r := httptest.NewRequest("POST", "/api/v1/tasks/native-operations", strings.NewReader(string(data)))
	w := httptest.NewRecorder()
	r.Header.Set("X-AgentTeams-Process-ID", "canonical-process")
	h.NativeTaskOperation(w, withCaller(r, caller))
	var result map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &result)
	return w, result
}

func TestNativeMainAmendIsRejectedBeforeRecordingIntent(t *testing.T) {
	h, store, caller := nativeOperationFixture(t)
	w, result := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": map[string]any{
		"action": "amend", "taskId": "main", "spec": "updated", "note": "change",
	}})
	if w.Code != 409 || result["effect"] != "none" || result["error"] != "invalid_task_target" {
		t.Fatalf("invalid main amendment: %d %s", w.Code, w.Body.String())
	}
	keys, err := store.ListObjects(t.Context(), "control/task-native/")
	if err != nil || len(keys) != 0 {
		t.Fatalf("rejected amendment left a fence: %v %v", keys, err)
	}
}

func TestNativeAcceptOfNonSuccessDoesNotFenceRejection(t *testing.T) {
	h, store, caller := nativeOperationFixture(t)
	submission := strings.Repeat("a", 64)
	putTask(store, "teams/alpha/shared/tasks/exec-one/meta.json", map[string]any{
		"task_id": "exec-one", "task_kind": "execution", "main_task_id": "main", "team_id": "alpha",
		"assigned_to": "worker-cr", "status": "submitted", "submission_id": submission, "result_status": "REVISION_NEEDED",
	})
	request := map[string]any{"mode": "begin", "arguments": map[string]any{
		"action": "accept", "taskId": "exec-one", "submissionId": submission, "note": "Review recorded",
	}}
	w, result := callNativeOperation(h, caller, request)
	if w.Code != http.StatusConflict || result["effect"] != "none" || result["error"] != "invalid_task_target" {
		t.Fatalf("invalid acceptance: %d %s", w.Code, w.Body.String())
	}
	keys, err := store.ListObjects(t.Context(), "control/task-native/")
	if err != nil || len(keys) != 0 {
		t.Fatalf("invalid acceptance left an operation fence: %v %v", keys, err)
	}
	request["arguments"].(map[string]any)["action"] = "reject"
	w, result = callNativeOperation(h, caller, request)
	if w.Code != http.StatusOK || result["mode"] != "execute" {
		t.Fatalf("corrected rejection was not admitted: %d %s", w.Code, w.Body.String())
	}
}

func TestNativeUnknownAcceptRetainsFenceUnlessCandidateCouldNeverBeAccepted(t *testing.T) {
	for _, tc := range []struct {
		name, result, recordedSubmission, want string
	}{
		{"same non-success", "BLOCKED", strings.Repeat("a", 64), "admitted"},
		{"different submission", "BLOCKED", strings.Repeat("b", 64), "verify"},
		{"successful candidate", "SUCCESS", strings.Repeat("a", 64), "verify"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, store, caller := nativeOperationFixture(t)
			submission := strings.Repeat("a", 64)
			putTask(store, "teams/alpha/shared/tasks/exec-one/meta.json", map[string]any{
				"task_id": "exec-one", "task_kind": "execution", "main_task_id": "main", "team_id": "alpha",
				"assigned_to": "worker-cr", "status": "submitted", "submission_id": submission, "result_status": tc.result,
			})
			args := map[string]any{"action": "reject", "taskId": "exec-one", "submissionId": submission, "note": "Revision needed"}
			_, begun := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
			keys, err := store.ListObjects(t.Context(), "control/task-native/")
			if err != nil || len(keys) != 1 {
				t.Fatalf("ledger fixture unavailable: %v %v", keys, err)
			}
			key := "control/task-native/" + keys[0]
			data, err := store.GetObject(t.Context(), key)
			var previous canonicalNativeOperation
			if err != nil || json.Unmarshal(data, &previous) != nil {
				t.Fatal("ledger fixture unavailable", err)
			}
			previous.Action, previous.State, previous.SubmissionID = "accept", "unknown", tc.recordedSubmission
			data, _ = json.Marshal(previous)
			if err := store.PutObject(t.Context(), key, data); err != nil {
				t.Fatal(err)
			}
			w, result := callNativeOperation(h, caller, map[string]any{"mode": "admit", "arguments": map[string]any{"action": "get", "taskId": "exec-one"}})
			if w.Code != http.StatusOK || result["mode"] != tc.want {
				t.Fatalf("unexpected recovery: %d %s", w.Code, w.Body.String())
			}
			if tc.want == "admitted" {
				w, result = callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
				if w.Code != http.StatusOK || result["mode"] != "execute" || result["operationId"] == begun["operationId"] {
					t.Fatalf("no new operation for valid rejection: %d %s", w.Code, w.Body.String())
				}
			}
		})
	}
}

func TestNativeUnknownMainAmendDoesNotFenceTheNextValidOperation(t *testing.T) {
	h, store, caller := nativeOperationFixture(t)
	args := map[string]any{"action": "plan", "taskId": "main", "nodes": planRequest().Nodes}
	_, begun := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	keys, _ := store.ListObjects(t.Context(), "control/task-native/")
	if len(keys) != 1 {
		t.Fatal(keys)
	}
	ledgerKey := "control/task-native/" + keys[0]
	raw, err := store.GetObject(t.Context(), ledgerKey)
	var previous canonicalNativeOperation
	if err != nil || json.Unmarshal(raw, &previous) != nil {
		t.Fatal("ledger fixture unavailable", err)
	}
	previous.Action, previous.State = "amend", "unknown"
	// Simulate the old adapter's uncertain receipt for an operation that the
	// main-task endpoint cannot execute, rather than trusting a CLI error.
	raw, _ = json.Marshal(previous)
	if err := store.PutObject(t.Context(), ledgerKey, raw); err != nil {
		t.Fatal(err)
	}
	_, admitted := callNativeOperation(h, caller, map[string]any{"mode": "admit", "arguments": map[string]any{"action": "get", "taskId": "main"}})
	if admitted["mode"] != "admitted" {
		t.Fatal(admitted)
	}
	w, next := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	if w.Code != 200 || next["mode"] != "execute" || next["operationId"] == begun["operationId"] {
		t.Fatalf("valid operation remains fenced: %d %s", w.Code, w.Body.String())
	}
}
func TestNativePlanSelfAssignmentIsCorrectableWithoutOpeningLedger(t *testing.T) {
	for _, assignee := range []string{"lead-cr", "@lead:test", "user:@lead:test"} {
		t.Run(assignee, func(t *testing.T) {
			h, store, caller := nativeOperationFixture(t)
			input := planRequest()
			input.Nodes[0].AssignedTo = assignee
			args := map[string]any{"action": "plan", "taskId": "main", "nodes": input.Nodes}
			w, rejected := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
			if w.Code != 403 || rejected["effect"] != "none" || rejected["error"] != "invalid_task_plan_assignee" {
				t.Fatalf("self-assigned plan: %d %s", w.Code, w.Body.String())
			}
			keys, err := store.ListObjects(t.Context(), "control/task-native/")
			if err != nil || len(keys) != 0 {
				t.Fatalf("rejected plan left a canonical fence: %v %v", keys, err)
			}
			args["nodes"] = planRequest().Nodes
			w, corrected := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
			if w.Code != 200 || corrected["mode"] != "execute" {
				t.Fatalf("corrected plan: %d %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestNativePlanUnregisteredOrOutOfTeamAssigneeIsCorrectableWithoutOpeningLedger(t *testing.T) {
	for _, tc := range []struct {
		name, assignee string
		wantStatus     int
	}{
		{"empty", "", http.StatusForbidden},
		{"unregistered", "ghost-worker", http.StatusForbidden},
		{"outside team", "outsider-cr", http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, store, caller := nativeOperationFixture(t)
			if tc.name == "outside team" {
				outsider := workerCR("outsider-cr", "outsider-runtime")
				outsider.Spec.Runtime = "qwenpaw"
				outsider.Status.MatrixUserID = "@outsider:test"
				if err := h.client.Create(t.Context(), outsider); err != nil {
					t.Fatal(err)
				}
			}
			input := planRequest()
			input.Nodes[0].AssignedTo = tc.assignee
			args := map[string]any{"action": "plan", "taskId": "main", "nodes": input.Nodes}
			w, rejected := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
			if w.Code != tc.wantStatus || rejected["effect"] != "none" || rejected["error"] != "invalid_task_plan_assignee" {
				t.Fatalf("invalid plan assignee: %d %s", w.Code, w.Body.String())
			}
			keys, err := store.ListObjects(t.Context(), "control/task-native/")
			if err != nil || len(keys) != 0 {
				t.Fatalf("rejected plan left a canonical fence: %v %v", keys, err)
			}
			args["nodes"] = planRequest().Nodes
			w, corrected := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
			if w.Code != http.StatusOK || corrected["mode"] != "execute" {
				t.Fatalf("corrected plan: %d %s", w.Code, w.Body.String())
			}
		})
	}
}
func TestNativeOperationUnknownSurvivesNewRequestAndDoesNotAuthorizeReplay(t *testing.T) {
	h, _, caller := nativeOperationFixture(t)
	args := map[string]any{"action": "plan", "taskId": "main", "nodes": planRequest().Nodes}
	w, first := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	if w.Code != 200 || first["mode"] != "execute" {
		t.Fatalf("begin: %d %s", w.Code, w.Body.String())
	}
	w, blocked := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	if w.Code != 200 || blocked["mode"] != "verify" || blocked["authority"] == nil {
		t.Fatalf("restart: %d %s", w.Code, w.Body.String())
	}
	args["nodes"] = []any{}
	_, blocked = callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	if blocked["mode"] != "verify" {
		t.Fatal("changed model arguments bypassed unknown fence")
	}
	w, _ = callNativeOperation(h, caller, map[string]any{"mode": "admit", "arguments": map[string]any{"action": "get", "taskId": "main"}})
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
}
func TestUnknownFirstPlanCanResumeOnlyWhileUncommitted(t *testing.T) {
	h, _, caller := nativeOperationFixture(t)
	args := map[string]any{"action": "plan", "taskId": "main", "nodes": planRequest().Nodes}
	request := map[string]any{"mode": "begin", "arguments": args}
	_, first := callNativeOperation(h, caller, request)
	_, mark := callNativeOperation(h, caller, map[string]any{"mode": "unknown", "operationId": first["operationId"], "arguments": args})
	if mark["mode"] != "unknown" {
		t.Fatal(mark)
	}
	_, admit := callNativeOperation(h, caller, map[string]any{"mode": "admit", "arguments": map[string]any{"action": "get", "taskId": "main"}})
	if admit["mode"] != "admitted" {
		t.Fatal(admit)
	}
	_, second := callNativeOperation(h, caller, request)
	if second["mode"] != "execute" || second["operationId"] == first["operationId"] {
		t.Fatal(second)
	}
	if res := callPlan(h, caller, planRequest()); res.Code != 200 {
		t.Fatal(res.Body.String())
	}
	_, _ = callNativeOperation(h, caller, map[string]any{"mode": "unknown", "operationId": second["operationId"], "arguments": args})
	_, blocked := callNativeOperation(h, caller, request)
	if blocked["mode"] != "verify" {
		t.Fatal(blocked)
	}
}

func TestNativeOperationCachesOnlyActualReceiptAndReusesItWithoutMutation(t *testing.T) {
	h, _, caller := nativeOperationFixture(t)
	args := map[string]any{"action": "plan", "taskId": "main", "nodes": planRequest().Nodes}
	_, first := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	plan := callPlan(h, caller, planRequest())
	if plan.Code != 200 {
		t.Fatal(plan.Body.String())
	}
	var receipt map[string]any
	_ = json.Unmarshal(plan.Body.Bytes(), &receipt)
	w, _ := callNativeOperation(h, caller, map[string]any{"mode": "finish", "arguments": args, "operationId": first["operationId"], "result": receipt})
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	_, cached := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	if cached["mode"] != "recovered" || cached["result"] == nil {
		t.Fatal(cached)
	}
	// Even an unknown callback from a lost finish response cannot erase the cache.
	w, _ = callNativeOperation(h, caller, map[string]any{"mode": "unknown", "arguments": args, "operationId": first["operationId"]})
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	_, cached = callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	if cached["mode"] != "recovered" {
		t.Fatal(cached)
	}
}
func TestNativeOperationRejectsForeignScopeAndForgedReceipt(t *testing.T) {
	h, _, caller := nativeOperationFixture(t)
	args := map[string]any{"action": "plan", "taskId": "main"}
	_, first := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	w, _ := callNativeOperation(h, caller, map[string]any{"mode": "finish", "arguments": args, "operationId": first["operationId"], "result": map[string]any{"task": map[string]any{"id": "foreign"}}})
	if w.Code < 400 {
		t.Fatal("forged receipt accepted")
	}
	foreign := *caller
	foreign.Team = "other"
	w, _ = callNativeOperation(h, &foreign, map[string]any{"mode": "begin", "arguments": args})
	if w.Code != 404 {
		t.Fatalf("foreign: %d %s", w.Code, w.Body.String())
	}
}
func TestNativeOperationCreationUsesVerifiedSourceScopeAcrossLeaderChanges(t *testing.T) {
	h, _ := taskCreateFixture(t)
	caller := &authpkg.CallerIdentity{Role: authpkg.RoleManager, Username: "manager"}
	args := map[string]any{"action": "create", "leader": "lead-cr", "title": "Own task", "_nativeSource": map[string]any{"eventId": "$source", "roomId": "!source:test", "userId": "@human:test"}}
	w, _ := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	// Admission must still find this source's durable fence without a Leader.
	delete(args, "leader")
	w, result := callNativeOperation(h, caller, map[string]any{"mode": "admit", "arguments": args})
	if w.Code != 200 || result["mode"] != "verify" {
		t.Fatalf("source admission: %d %s", w.Code, w.Body.String())
	}
}

func TestNativeOperationConcurrentStartsGrantExecutionOnce(t *testing.T) {
	h, _, caller := nativeOperationFixture(t)
	input := map[string]any{"mode": "begin", "arguments": map[string]any{"action": "plan", "taskId": "main", "nodes": planRequest().Nodes}}
	results := make(chan string, 2)
	for range 2 {
		go func() {
			_, body := callNativeOperation(h, caller, input)
			mode, _ := body["mode"].(string)
			results <- mode
		}()
	}
	executed := 0
	for range 2 {
		if <-results == "execute" {
			executed++
		}
	}
	if executed != 1 {
		t.Fatalf("execution leases: %d", executed)
	}
}
func TestNativeOperationGenerationChangeDoesNotReuseNativeBeginPaths(t *testing.T) {
	h, store, caller := nativeOperationFixture(t)
	args := map[string]any{"action": "plan", "taskId": "main", "nodes": planRequest().Nodes}
	_, first := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	actual := callPlan(h, caller, planRequest())
	var receipt map[string]any
	_ = json.Unmarshal(actual.Body.Bytes(), &receipt)
	w, _ := callNativeOperation(h, caller, map[string]any{"mode": "finish", "arguments": args, "operationId": first["operationId"], "result": receipt})
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	key := "teams/alpha/shared/tasks/main/meta.json"
	raw, _ := store.GetObject(t.Context(), key)
	var task map[string]any
	_ = json.Unmarshal(raw, &task)
	task["execution"] = map[string]any{"generation": 9007199254740993}
	putTask(store, key, task)
	_, next := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	if next["mode"] != "execute" {
		t.Fatal("old-generation receipt reused", next)
	}
}

func TestNativeBeginReceiptCanBeVerifiedAfterGenerationChange(t *testing.T) {
	h, store, caller := nativeOperationFixture(t)
	args := map[string]any{"action": "begin", "taskId": "main"}
	_, first := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	key := "teams/alpha/shared/tasks/main/meta.json"
	raw, _ := store.GetObject(t.Context(), key)
	var task map[string]any
	_ = json.Unmarshal(raw, &task)
	task["status"], task["notifyTxn"] = "in_progress", "same-assignment"
	task["execution"] = map[string]any{"generation": 2}
	putTask(store, key, task)
	receipt := map[string]any{"task": map[string]any{"id": "main", "status": "in_progress", "assignmentId": "same-assignment"}}
	forged := map[string]any{"action": "begin", "taskId": "main", "team": "alpha"}
	w, _ := callNativeOperation(h, caller, map[string]any{"mode": "finish", "arguments": forged, "operationId": first["operationId"], "result": receipt})
	if w.Code != 409 {
		t.Fatalf("changed original arguments verified: %d %s", w.Code, w.Body.String())
	}
	w, verified := callNativeOperation(h, caller, map[string]any{"mode": "finish", "arguments": args, "operationId": first["operationId"], "result": receipt})
	if w.Code != 200 || verified["mode"] != "verified" {
		t.Fatalf("verified acknowledgement stuck after restart: %d %s", w.Code, w.Body.String())
	}
	_, next := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	if next["mode"] != "execute" {
		t.Fatal("new generation reused old preparation paths", next)
	}
}

func nativeOperationFixture(t *testing.T) (*ProjectHandler, *ossfake.Memory, *authpkg.CallerIdentity) {
	t.Helper()
	h, store, caller, _ := taskPlanFixture(t)
	worker, err := h.coordination.worker(t.Context(), caller.Username)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = (&service.WorkerMatrixStore{Storage: store}).Start(t.Context(), worker.Spec.EffectiveWorkerName(worker.Name), service.WorkerStart{InstanceID: "native-instance", ProcessID: "canonical-process", Runtime: "openclaw"}, "")
	if err != nil {
		t.Fatal(err)
	}
	return h, store, caller
}
func TestNativeOperationRejectsReplacedProcessBeforeRecordingIntent(t *testing.T) {
	h, _, caller := nativeOperationFixture(t)
	input := map[string]any{"mode": "begin", "arguments": map[string]any{"action": "plan", "taskId": "main"}}
	body, _ := json.Marshal(input)
	request := httptest.NewRequest("POST", "/api/v1/tasks/native-operations", strings.NewReader(string(body)))
	request.Header.Set("X-AgentTeams-Process-ID", "old-process")
	response := httptest.NewRecorder()
	h.NativeTaskOperation(response, withCaller(request, caller))
	if response.Code != 409 || !strings.Contains(response.Body.String(), "\"effect\":\"none\"") || !strings.Contains(response.Body.String(), "invalid_native_process") {
		t.Fatal(response.Code, response.Body.String())
	}
	_, accepted := callNativeOperation(h, caller, input)
	if accepted["mode"] != "execute" {
		t.Fatal("replaced process poisoned current ledger", accepted)
	}
}

func TestNativeOperationInputRefreshPreservesTheSuccessfulNoTaskControlResult(t *testing.T) {
	h, _ := taskCreateFixture(t)
	caller := &authpkg.CallerIdentity{Role: authpkg.RoleManager, Username: "default"}
	event := func(id, body string) map[string]any {
		return map[string]any{"event_id": id, "room_id": "!source:test", "sender": "@human:test", "type": "m.room.message", "content": map[string]any{"msgtype": "m.text", "body": body}}
	}
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/messages") {
			_ = json.NewEncoder(w).Encode(map[string]any{"chunk": []any{event("$new", "Cancel pending request"), event("$original", "Build a report")}})
		} else {
			_ = json.NewEncoder(w).Encode(event("$original", "Build a report"))
		}
	}))
	defer source.Close()
	h.coordination.deps.MatrixConfig.ServerURL = source.URL
	args := map[string]any{"action": "create", "leader": "lead-cr", "title": "Report", "_nativeSource": map[string]any{"eventId": "$original", "roomId": "!source:test", "userId": "@human:test"}}
	w, started := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	if w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	response := callTaskCreate(h, caller, "$original", `{"title":"Report","leader":"lead-cr"}`)
	var control map[string]any
	_ = json.Unmarshal(response.Body.Bytes(), &control)
	if control["outcome"] != "input_changed" || control["noTaskRegistered"] != true {
		t.Fatal(response.Body.String())
	}
	w, _ = callNativeOperation(h, caller, map[string]any{"mode": "finish", "arguments": args, "operationId": started["operationId"], "result": control})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	_, cached := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	result, _ := cached["result"].(map[string]any)
	if cached["mode"] != "recovered" || result["outcome"] != "input_changed" {
		t.Fatal("normal refresh became unknown", cached)
	}
	// Once the framework checkpoints the newer input, its frontier is a new
	// intent and does not keep returning the stale cached refresh forever.
	args["_nativeSource"].(map[string]any)["frontierEventId"] = "$new"
	_, next := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	if next["mode"] != "execute" {
		t.Fatal(next)
	}
}

func TestNativeCreateRejectsRepeatedRequestAsAmendmentBeforeFencing(t *testing.T) {
	h, store := taskCreateFixture(t)
	caller := &authpkg.CallerIdentity{Role: authpkg.RoleManager, Username: "default"}
	source := map[string]any{"eventId": "$first", "roomId": "!source:test", "userId": "@human:test", "relatedSources": []string{"$second"}}
	args := map[string]any{"action": "create", "leader": "lead-cr", "title": "Report", "_nativeSource": source}
	w, response := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	if w.Code != http.StatusConflict || response["error"] != "repeated_task_request" || response["effect"] != "none" {
		t.Fatalf("expected correctable relation rejection: %d %s", w.Code, w.Body.String())
	}
	keys, err := store.ListObjects(t.Context(), "control/task-native/")
	if err != nil || len(keys) != 0 {
		t.Fatalf("rejected relation fenced a source: %v %v", keys, err)
	}
	delete(source, "relatedSources")
	for _, event := range []string{"$first", "$second"} {
		source["eventId"] = event
		w, response := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
		if w.Code != http.StatusOK || response["mode"] != "execute" {
			t.Fatalf("independent source %s was not admitted: %d %s", event, w.Code, w.Body.String())
		}
	}
}

func TestNativeCreateRouteRejectsUnknownLeaderWithoutFencingCorrectedHandoff(t *testing.T) {
	h, store := taskCreateFixture(t)
	caller := &authpkg.CallerIdentity{Role: authpkg.RoleManager, Username: "manager"}
	deps := h.coordination.deps
	deps.AuthMw = authpkg.NewMiddleware(&roleAuthenticator{identity: caller}, authpkg.NewCREnricher(deps.Client, "default"), authpkg.NewAuthorizer(), deps.Client, "default")
	srv := NewHTTPServer(":0", deps)
	t.Cleanup(srv.coordinationCancel)
	post := func(leader string) (*httptest.ResponseRecorder, map[string]any) {
		data, _ := json.Marshal(map[string]any{"mode": "begin", "arguments": map[string]any{"action": "create", "leader": leader, "title": "Own request", "_nativeSource": map[string]any{"eventId": "$source", "roomId": "!source:test", "userId": "@human:test"}}})
		r := httptest.NewRequest("POST", "/api/v1/tasks/native-operations", strings.NewReader(string(data)))
		r.Header.Set("Authorization", "Bearer own-manager-token")
		w := httptest.NewRecorder()
		srv.Mux.ServeHTTP(w, r)
		var body map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		return w, body
	}
	w, rejected := post("not-a-registered-leader")
	if w.Code != 403 || rejected["effect"] != "none" || rejected["error"] != "invalid_task_handoff" {
		t.Fatalf("pre-ledger rejection: %d %s", w.Code, w.Body.String())
	}
	keys, err := store.ListObjects(t.Context(), "control/task-native/")
	if err != nil || len(keys) != 0 {
		t.Fatalf("rejected proposal left a canonical fence: %v %v", keys, err)
	}
	w, corrected := post("lead-cr")
	if w.Code != 200 || corrected["mode"] != "execute" {
		t.Fatalf("corrected registered Leader: %d %s", w.Code, w.Body.String())
	}
	resolved, status, message := h.resolveTaskHandoff(t.Context(), caller, "lead-cr", "$source", "!source:test", "@human:test", "")
	if status != 0 || resolved.RoomID != "!manager-leader:test" || coordinationString(resolved.SourceRoute, "target_session") != "!source:test" || resolved.Recipient != "@lead:test" {
		t.Fatalf("handoff and Human source room must stay distinct: %+v %d %s", resolved, status, message)
	}
}

func TestNativeLeaderAmendIsAdmitted(t *testing.T) {
	h, store, caller := nativeOperationFixture(t)
	putTask(store, "teams/alpha/shared/tasks/exec-one/meta.json", map[string]any{"task_id": "exec-one", "task_kind": "execution", "main_task_id": "main", "team_id": "alpha", "assigned_to": "worker-cr", "status": "in_progress", "spec": "old"})
	args := map[string]any{"action": "amend", "taskId": "exec-one", "spec": "updated requirement", "note": "user clarification"}
	w, result := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	if w.Code != 200 || result["mode"] != "execute" {
		t.Fatalf("amend admission: %d %s", w.Code, w.Body.String())
	}
	_, marked := callNativeOperation(h, caller, map[string]any{"mode": "unknown", "arguments": args, "operationId": result["operationId"]})
	if marked["mode"] != "unknown" {
		t.Fatal(marked)
	}
	_, next := callNativeOperation(h, caller, map[string]any{"mode": "admit", "arguments": map[string]any{"action": "get", "taskId": "exec-one"}})
	if next["mode"] != "verify" {
		t.Fatal("genuine execution amendment lost its verification fence", next)
	}
}

// The merge that brought origin/main into the feature branch dropped the
// provably-unapplied begin/accept ledger reopening added by 0abe44416: the
// first review_missing accept 409 poisoned the ledger as unknown, after which
// every begin answered mode=verify forever (the live pi-squad4 chain wedged).
// A begin whose authoritative Task is still assigned/planned provably never
// committed, and an uncertain accept on a still-submitted Task provably never
// applied.
func TestNativeUncertainBeginReopensAfterAuthoritativeTaskProvesNoEffect(t *testing.T) {
	h, _, caller := nativeOperationFixture(t)
	args := map[string]any{"action": "begin", "taskId": "main"}
	request := map[string]any{"mode": "begin", "arguments": args}
	w, first := callNativeOperation(h, caller, request)
	if w.Code != 200 || first["mode"] != "execute" {
		t.Fatalf("begin: %d %s", w.Code, w.Body.String())
	}
	if _, marked := callNativeOperation(h, caller, map[string]any{"mode": "unknown", "operationId": first["operationId"], "arguments": args}); marked["mode"] != "unknown" {
		t.Fatal(marked)
	}
	// The authoritative Task is still planned: the uncertain begin never applied.
	if _, pending := callNativeOperation(h, caller, request); pending["mode"] != "execute" || pending["operationId"] == first["operationId"] {
		t.Fatalf("unapplied begin stayed fenced: %v", pending)
	}
}

func TestNativeUncertainBeginResumesCommittedInProgressTask(t *testing.T) {
	h, store, caller := nativeOperationFixture(t)
	args := map[string]any{"action": "begin", "taskId": "main"}
	request := map[string]any{"mode": "begin", "arguments": args}
	_, first := callNativeOperation(h, caller, request)
	_, _ = callNativeOperation(h, caller, map[string]any{"mode": "unknown", "operationId": first["operationId"], "arguments": args})
	key := "teams/alpha/shared/tasks/main/meta.json"
	raw, _ := store.GetObject(t.Context(), key)
	var task map[string]any
	_ = json.Unmarshal(raw, &task)
	task["status"] = "in_progress"
	putTask(store, key, task)
	_, recovered := callNativeOperation(h, caller, request)
	if recovered["mode"] != "recovered" {
		t.Fatalf("committed begin not recovered: %v", recovered)
	}
	result, _ := recovered["result"].(map[string]any)
	taskView, _ := result["task"].(map[string]any)
	if taskView["status"] != "in_progress" {
		t.Fatalf("recovered begin lost the authoritative task: %v", recovered)
	}
}

func TestNativeUncertainAcceptReopensWhileCandidateStillSubmitted(t *testing.T) {
	h, store, caller := nativeOperationFixture(t)
	putTask(store, "teams/alpha/shared/tasks/exec-one/meta.json", map[string]any{"task_id": "exec-one", "task_kind": "execution", "main_task_id": "main", "team_id": "alpha", "assigned_to": "worker-cr", "status": "submitted", "submission_id": "sub-1"})
	args := map[string]any{"action": "accept", "taskId": "exec-one", "submissionId": "sub-1"}
	request := map[string]any{"mode": "begin", "arguments": args}
	_, first := callNativeOperation(h, caller, request)
	if first["mode"] != "execute" {
		t.Fatal(first)
	}
	if _, marked := callNativeOperation(h, caller, map[string]any{"mode": "unknown", "operationId": first["operationId"], "arguments": args}); marked["mode"] != "unknown" {
		t.Fatal(marked)
	}
	_, retried := callNativeOperation(h, caller, request)
	if retried["mode"] != "execute" || retried["operationId"] == first["operationId"] {
		t.Fatalf("unapplied accept stayed fenced: %v", retried)
	}
	// An accept decision can only have applied on the SAME candidate. A completed
	// task carrying a different submission keeps the fence (fail closed).
	if _, marked := callNativeOperation(h, caller, map[string]any{"mode": "unknown", "operationId": retried["operationId"], "arguments": args}); marked["mode"] != "unknown" {
		t.Fatal(marked)
	}
	key := "teams/alpha/shared/tasks/exec-one/meta.json"
	raw, _ := store.GetObject(t.Context(), key)
	var task map[string]any
	_ = json.Unmarshal(raw, &task)
	task["status"], task["submission_id"] = "completed", "sub-9"
	putTask(store, key, task)
	_, fenced := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	if fenced["mode"] != "verify" {
		t.Fatalf("decided candidate with a different submission lost its verification fence: %v", fenced)
	}
}

// The symmetric half of the fence reopening: when the authoritative R1 row
// proves the uncertain mutation already committed, the fence must close.
func TestNativeUncertainAcceptClosesFenceWhenServiceDecisionApplied(t *testing.T) {
	h, store, caller := nativeOperationFixture(t)
	key := "teams/alpha/shared/tasks/exec-one/meta.json"
	putTask(store, key, map[string]any{"task_id": "exec-one", "task_kind": "execution", "main_task_id": "main", "team_id": "alpha", "assigned_to": "worker-cr", "status": "submitted", "submission_id": "sub-1"})
	args := map[string]any{"action": "accept", "taskId": "exec-one", "submissionId": "sub-1"}
	request := map[string]any{"mode": "begin", "arguments": args}
	_, begun := callNativeOperation(h, caller, request)
	if begun["mode"] != "execute" {
		t.Fatal(begun)
	}
	_, _ = callNativeOperation(h, caller, map[string]any{"mode": "unknown", "operationId": begun["operationId"], "arguments": args})
	raw, _ := store.GetObject(t.Context(), key)
	var task map[string]any
	_ = json.Unmarshal(raw, &task)
	task["status"], task["submission_id"] = "completed", "sub-1"
	putTask(store, key, task)
	_, admitted := callNativeOperation(h, caller, map[string]any{"mode": "admit", "arguments": map[string]any{"action": "get", "taskId": "exec-one"}})
	if admitted["mode"] != "admitted" {
		t.Fatalf("applied accept kept the verification fence: %v", admitted)
	}
	_, recovered := callNativeOperation(h, caller, request)
	if recovered["mode"] != "recovered" {
		t.Fatalf("applied accept replayed instead of returning its receipt: %v", recovered)
	}
	result, _ := recovered["result"].(map[string]any)
	taskView, _ := result["task"].(map[string]any)
	if taskView["id"] != "exec-one" || taskView["status"] != "completed" {
		t.Fatalf("applied accept receipt = %v", recovered)
	}
}

func TestNativeUncertainSubmitClosesFenceWhenSubmissionCommitted(t *testing.T) {
	h, store, caller := nativeOperationFixture(t)
	key := "teams/alpha/shared/tasks/exec-two/meta.json"
	putTask(store, key, map[string]any{"task_id": "exec-two", "task_kind": "execution", "main_task_id": "main", "team_id": "alpha", "assigned_to": "worker-cr", "status": "in_progress",
		"execution": map[string]any{"generation": 1}})
	args := map[string]any{"action": "submit", "taskId": "exec-two"}
	_, begun := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	if begun["mode"] != "execute" {
		t.Fatal(begun)
	}
	_, _ = callNativeOperation(h, caller, map[string]any{"mode": "unknown", "operationId": begun["operationId"], "arguments": args})
	raw, _ := store.GetObject(t.Context(), key)
	var task map[string]any
	_ = json.Unmarshal(raw, &task)
	task["status"], task["submission_id"] = "submitted", "sub-2"
	putTask(store, key, task)
	_, admitted := callNativeOperation(h, caller, map[string]any{"mode": "admit", "arguments": map[string]any{"action": "get", "taskId": "exec-two"}})
	if admitted["mode"] != "admitted" {
		t.Fatalf("applied submit kept the verification fence: %v", admitted)
	}
}

func TestNativeSubmitBeforeBeginCreatesNoFenceAndSucceedsAfterBegin(t *testing.T) {
	h, store, caller := nativeOperationFixture(t)
	key := "teams/alpha/shared/tasks/exec-pre/meta.json"
	putTask(store, key, map[string]any{"task_id": "exec-pre", "task_kind": "execution", "main_task_id": "main", "team_id": "alpha", "assigned_to": "worker-cr", "status": "assigned"})
	args := map[string]any{"action": "submit", "taskId": "exec-pre"}
	w, result := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	if w.Code != http.StatusConflict || result["effect"] != "none" || result["error"] != "invalid_task_state" {
		t.Fatalf("submit before begin: %d %s", w.Code, w.Body.String())
	}
	keys, err := store.ListObjects(t.Context(), "control/task-native/")
	if err != nil || len(keys) != 0 {
		t.Fatalf("rejected pre-begin submit left an operation fence: %v %v", keys, err)
	}
	raw, _ := store.GetObject(t.Context(), key)
	var task map[string]any
	_ = json.Unmarshal(raw, &task)
	task["status"], task["execution"] = "in_progress", map[string]any{"generation": 1}
	putTask(store, key, task)
	w, begun := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	if w.Code != http.StatusOK || begun["mode"] != "execute" {
		t.Fatalf("submit after begin: %d %s", w.Code, w.Body.String())
	}
}

func TestNativeSubmitWhileExecutionNotReadyCreatesNoFence(t *testing.T) {
	for _, tc := range []struct {
		name     string
		exec     map[string]any
		wantBody string
	}{
		{"queued state", map[string]any{"generation": 1, "state": "queued", "process_id": "canonical-process", "instance_id": "native-instance"}, "invalid_task_execution"},
		{"different process", map[string]any{"generation": 1, "state": "active", "process_id": "old-process", "instance_id": "native-instance"}, "invalid_task_execution"},
		{"different instance", map[string]any{"generation": 1, "state": "active", "process_id": "canonical-process", "instance_id": "old-instance"}, "invalid_task_execution"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, store, caller := nativeOperationFixture(t)
			key := "teams/alpha/shared/tasks/exec-ready/meta.json"
			putTask(store, key, map[string]any{"task_id": "exec-ready", "task_kind": "execution", "main_task_id": "main", "team_id": "alpha", "assigned_to": "worker-cr", "status": "in_progress", "execution": tc.exec})
			args := map[string]any{"action": "submit", "taskId": "exec-ready", "summary": "none"}
			w, result := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
			if w.Code != http.StatusConflict || result["effect"] != "none" || result["error"] != tc.wantBody {
				t.Fatalf("not-ready submit: %d %s", w.Code, w.Body.String())
			}
			keys, err := store.ListObjects(t.Context(), "control/task-native/")
			if err != nil || len(keys) != 0 {
				t.Fatalf("not-ready submit left an operation fence: %v %v", keys, err)
			}
			raw, _ := store.GetObject(t.Context(), key)
			var task map[string]any
			_ = json.Unmarshal(raw, &task)
			task["execution"] = map[string]any{"generation": 1, "state": "active", "process_id": "canonical-process", "instance_id": "native-instance"}
			putTask(store, key, task)
			w, begun := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
			if w.Code != http.StatusOK || begun["mode"] != "execute" {
				t.Fatalf("ready submit was not admitted: %d %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestNativeUnknownPlanAppliedClosesFenceForComplete(t *testing.T) {
	h, store, caller := nativeOperationFixture(t)
	key := "teams/alpha/shared/tasks/main/meta.json"
	putTask(store, key, map[string]any{"task_id": "main", "task_kind": "main", "team_id": "alpha", "status": "planned", "assigned_to": "lead-cr", "tasks": []any{}})
	args := map[string]any{"action": "plan", "taskId": "main", "overview": "x", "nodes": []any{map[string]any{"id": "n1", "title": "x", "assignedTo": "second-cr"}}}
	w, begun := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	if w.Code != http.StatusOK || begun["mode"] != "execute" {
		t.Fatalf("plan begin: %d %s", w.Code, w.Body.String())
	}
	if _, marked := callNativeOperation(h, caller, map[string]any{"mode": "unknown", "operationId": begun["operationId"], "arguments": args}); marked["mode"] != "unknown" {
		t.Fatalf("mark plan unknown: %v", marked)
	}
	raw, _ := store.GetObject(t.Context(), key)
	var task map[string]any
	_ = json.Unmarshal(raw, &task)
	task["status"] = "in_progress"
	task["task_plan"] = map[string]any{"id": "plan-1"}
	task["tasks"] = []any{map[string]any{"step_id": "n1", "task_id": "exec-one", "title": "x", "assigned_to": "second-cr", "status": "completed"}}
	putTask(store, key, task)
	// Replaying the plan stays verify; a committed plan is never dispatched twice.
	if _, replay := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args}); replay["mode"] != "verify" {
		t.Fatalf("plan replay should stay verify: %v", replay)
	}
	// Other begins close the applied-plan fence and execute instead of deadlocking.
	complete := map[string]any{"action": "complete", "taskId": "main", "report": "done"}
	w, next := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": complete})
	if w.Code != http.StatusOK || next["mode"] != "execute" {
		t.Fatalf("complete after applied plan was fenced: %d %s", w.Code, w.Body.String())
	}
}

func TestNativeFilesPutUnknownAbsentReopensForSubmit(t *testing.T) {
	h, store, caller := nativeOperationFixture(t)
	key := "teams/alpha/shared/tasks/exec-fp/meta.json"
	putTask(store, key, map[string]any{"task_id": "exec-fp", "task_kind": "execution", "main_task_id": "main", "team_id": "alpha", "assigned_to": "lead-cr", "status": "in_progress", "execution": map[string]any{"generation": 1, "state": "active", "process_id": "canonical-process", "instance_id": "native-instance"}})
	args := map[string]any{"action": "files_put", "taskId": "exec-fp", "source": "out/a.txt", "name": "a.txt", "kind": "output"}
	content := map[string]any{"out/a.txt": "abc"}
	w, begun := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args, "contentFingerprints": content})
	if w.Code != http.StatusOK || begun["mode"] != "execute" {
		t.Fatalf("files_put begin: %d %s", w.Code, w.Body.String())
	}
	if _, marked := callNativeOperation(h, caller, map[string]any{"mode": "unknown", "operationId": begun["operationId"], "arguments": args, "contentFingerprints": content}); marked["mode"] != "unknown" {
		t.Fatalf("mark unknown: %v", marked)
	}
	// No artifact exists, so the files_put effect is provably unapplied: a later
	// submit must execute instead of being fenced by the stale unknown slot.
	submit := map[string]any{"action": "submit", "taskId": "exec-fp", "summary": "done"}
	w, next := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": submit})
	if w.Code != http.StatusOK || next["mode"] != "execute" {
		t.Fatalf("submit after unapplied files_put was fenced: %d %s", w.Code, w.Body.String())
	}
}

func TestNativeFilesPutUnknownPresentRecoversReceipt(t *testing.T) {
	h, store, caller := nativeOperationFixture(t)
	key := "teams/alpha/shared/tasks/exec-fp2/meta.json"
	putTask(store, key, map[string]any{"task_id": "exec-fp2", "task_kind": "execution", "main_task_id": "main", "team_id": "alpha", "assigned_to": "lead-cr", "status": "in_progress", "execution": map[string]any{"generation": 1, "state": "active", "process_id": "canonical-process", "instance_id": "native-instance"}})
	args := map[string]any{"action": "files_put", "taskId": "exec-fp2", "source": "out/a.txt", "name": "a.txt", "kind": "output"}
	content := map[string]any{"out/a.txt": "abc"}
	w, begun := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args, "contentFingerprints": content})
	if w.Code != http.StatusOK || begun["mode"] != "execute" {
		t.Fatalf("files_put begin: %d %s", w.Code, w.Body.String())
	}
	if _, marked := callNativeOperation(h, caller, map[string]any{"mode": "unknown", "operationId": begun["operationId"], "arguments": args, "contentFingerprints": content}); marked["mode"] != "unknown" {
		t.Fatalf("mark unknown: %v", marked)
	}
	// The artifact landed before the finish response was lost: retrying the same
	// content-addressed call must return its receipt instead of replaying.
	raw, _ := store.GetObject(t.Context(), key)
	var task map[string]any
	_ = json.Unmarshal(raw, &task)
	task["task_files"] = map[string]any{"artifacts": map[string]any{"art-1": map[string]any{"artifactId": "art-1", "name": "a.txt", "kind": "output", "version": "abc", "sha256": "abc", "size": 3}}, "heads": map[string]any{"a.txt": "art-1"}}
	putTask(store, key, task)
	w, recovered := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args, "contentFingerprints": content})
	if w.Code != http.StatusOK || recovered["mode"] != "recovered" {
		t.Fatalf("files_put should recover committed receipt: %d %s", w.Code, w.Body.String())
	}
	result, _ := recovered["result"].(map[string]any)
	if result["artifactId"] != "art-1" || result["version"] != "abc" {
		t.Fatalf("files_put recovered receipt = %v", recovered)
	}
}
func TestNativeFilesPutNewIntentAfterVerifiedLedgerChecksReadiness(t *testing.T) {
	h, store, caller := nativeOperationFixture(t)
	key := "teams/alpha/shared/tasks/exec-fp3/meta.json"
	putTask(store, key, map[string]any{"task_id": "exec-fp3", "task_kind": "execution", "main_task_id": "main", "team_id": "alpha", "assigned_to": "lead-cr", "status": "in_progress", "execution": map[string]any{"generation": 1, "state": "active", "process_id": "canonical-process", "instance_id": "native-instance"}})
	first := map[string]any{"action": "files_put", "taskId": "exec-fp3", "source": "out/results.jsonl", "name": "results.jsonl", "kind": "output"}
	content := map[string]any{"out/results.jsonl": "abc"}
	_, begun := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": first, "contentFingerprints": content})
	if begun["mode"] != "execute" {
		t.Fatalf("first files_put not admitted: %v", begun)
	}
	// Simulate the first publication finishing: the actor-scoped ledger holds a
	// verified receipt and the execution moved to needs_verification.
	keys, err := store.ListObjects(t.Context(), "control/task-native/")
	if err != nil || len(keys) != 1 {
		t.Fatalf("ledger fixture unavailable: %v %v", keys, err)
	}
	ledgerKey := "control/task-native/" + keys[0]
	ledgerData, err := store.GetObject(t.Context(), ledgerKey)
	var verified canonicalNativeOperation
	if err != nil || json.Unmarshal(ledgerData, &verified) != nil {
		t.Fatal("ledger fixture unavailable", err)
	}
	verified.State, verified.Result = "verified", map[string]any{"artifactId": "art-results", "name": "results.jsonl", "kind": "output", "version": "abc", "sha256": "abc", "size": 3}
	ledgerData, _ = json.Marshal(verified)
	if err := store.PutObject(t.Context(), ledgerKey, ledgerData); err != nil {
		t.Fatal(err)
	}
	raw, _ := store.GetObject(t.Context(), key)
	var task map[string]any
	_ = json.Unmarshal(raw, &task)
	task["execution"] = map[string]any{"generation": 1, "state": "needs_verification", "process_id": "canonical-process", "instance_id": "native-instance"}
	putTask(store, key, task)
	// An intermediate publish is not allowed once the execution needs
	// verification; without a pre-ledger check a new intent reached the CLI and
	// returned a canonical 409 (e3atk47 F-G023-024).
	intermediate := map[string]any{"action": "files_put", "taskId": "exec-fp3", "source": "protocol/evidence.txt", "name": "evidence.txt", "kind": "intermediate"}
	w, blocked := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": intermediate, "contentFingerprints": map[string]any{"protocol/evidence.txt": "evidence"}})
	if w.Code != http.StatusConflict || blocked["effect"] != "none" || blocked["error"] != "invalid_task_execution" {
		t.Fatalf("intermediate files_put bypassed readiness precheck: %d %s", w.Code, w.Body.String())
	}
	keys, err = store.ListObjects(t.Context(), "control/task-native/")
	if err != nil || len(keys) != 1 {
		t.Fatalf("blocked files_put created a second operation/fence: %v %v", keys, err)
	}
	// A reporting (output) publication remains valid in needs_verification.
	second := map[string]any{"action": "files_put", "taskId": "exec-fp3", "source": "out/recovery_report.md", "name": "recovery_report.md", "kind": "output"}
	w, allowed := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": second, "contentFingerprints": map[string]any{"out/recovery_report.md": "report"}})
	if w.Code != http.StatusOK || allowed["mode"] != "execute" {
		t.Fatalf("output files_put in needs_verification should execute: %d %s", w.Code, w.Body.String())
	}
}

func TestNativeFilesPutAdmitPresentReturnsReceipt(t *testing.T) {
	h, store, caller := nativeOperationFixture(t)
	key := "teams/alpha/shared/tasks/exec-fp4/meta.json"
	putTask(store, key, map[string]any{"task_id": "exec-fp4", "task_kind": "execution", "main_task_id": "main", "team_id": "alpha", "assigned_to": "lead-cr", "status": "in_progress", "execution": map[string]any{"generation": 1, "state": "active", "process_id": "canonical-process", "instance_id": "native-instance"}})
	args := map[string]any{"action": "files_put", "taskId": "exec-fp4", "source": "out/a.txt", "name": "a.txt", "kind": "output"}
	content := map[string]any{"out/a.txt": "abc"}
	_, begun := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args, "contentFingerprints": content})
	if begun["mode"] != "execute" {
		t.Fatalf("files_put begin: %v", begun)
	}
	if _, marked := callNativeOperation(h, caller, map[string]any{"mode": "unknown", "operationId": begun["operationId"], "arguments": args, "contentFingerprints": content}); marked["mode"] != "unknown" {
		t.Fatalf("mark unknown: %v", marked)
	}
	// The artifact landed before the CLI error; admit returns its exact receipt
	// instead of replaying or fencing.
	raw, _ := store.GetObject(t.Context(), key)
	var task map[string]any
	_ = json.Unmarshal(raw, &task)
	task["task_files"] = map[string]any{"artifacts": map[string]any{"art-1": map[string]any{"artifactId": "art-1", "name": "a.txt", "kind": "output", "version": "abc", "sha256": "abc", "size": 3}}, "heads": map[string]any{"a.txt": "art-1"}}
	putTask(store, key, task)
	w, admitted := callNativeOperation(h, caller, map[string]any{"mode": "admit", "arguments": map[string]any{"action": "get", "taskId": "exec-fp4"}})
	if w.Code != http.StatusOK || admitted["mode"] != "admitted" || admitted["action"] != "files_put" {
		t.Fatalf("admit present: %d %s", w.Code, w.Body.String())
	}
	receipt, _ := admitted["result"].(map[string]any)
	if receipt["artifactId"] != "art-1" || receipt["version"] != "abc" {
		t.Fatalf("admit present receipt = %v", admitted)
	}
}

func TestNativeFilesPutAdmitAbsentReturnsEffectNone(t *testing.T) {
	h, store, caller := nativeOperationFixture(t)
	key := "teams/alpha/shared/tasks/exec-fp5/meta.json"
	putTask(store, key, map[string]any{"task_id": "exec-fp5", "task_kind": "execution", "main_task_id": "main", "team_id": "alpha", "assigned_to": "lead-cr", "status": "in_progress", "execution": map[string]any{"generation": 1, "state": "active", "process_id": "canonical-process", "instance_id": "native-instance"}})
	args := map[string]any{"action": "files_put", "taskId": "exec-fp5", "source": "out/a.txt", "name": "a.txt", "kind": "output"}
	content := map[string]any{"out/a.txt": "abc"}
	_, begun := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args, "contentFingerprints": content})
	if begun["mode"] != "execute" {
		t.Fatalf("files_put begin: %v", begun)
	}
	if _, marked := callNativeOperation(h, caller, map[string]any{"mode": "unknown", "operationId": begun["operationId"], "arguments": args, "contentFingerprints": content}); marked["mode"] != "unknown" {
		t.Fatalf("mark unknown: %v", marked)
	}
	// No matching artifact exists: the effect is provably unapplied, so admit
	// reports effect none instead of leaving an opaque canonical unknown.
	w, admitted := callNativeOperation(h, caller, map[string]any{"mode": "admit", "arguments": map[string]any{"action": "get", "taskId": "exec-fp5"}})
	if w.Code != http.StatusOK || admitted["mode"] != "admitted" || admitted["action"] != "files_put" {
		t.Fatalf("admit absent: %d %s", w.Code, w.Body.String())
	}
	result, _ := admitted["result"].(map[string]any)
	if result["ok"] != false || result["effect"] != "none" || result["error"] != "files_put_not_applied" {
		t.Fatalf("admit absent result = %v", admitted)
	}
}

func TestNativeCompleteBeforeNodesCompletedCreatesNoFence(t *testing.T) {
	h, store, caller := nativeOperationFixture(t)
	key := "teams/alpha/shared/tasks/main/meta.json"
	putTask(store, key, map[string]any{"task_id": "main", "task_kind": "main", "team_id": "alpha", "status": "in_progress", "assigned_to": "worker-cr",
		"tasks": []any{map[string]any{"task_id": "exec-one", "status": "completed"}, map[string]any{"task_id": "exec-two", "status": "assigned"}}})
	args := map[string]any{"action": "complete", "taskId": "main", "report": "premature"}
	w, result := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	if w.Code != http.StatusConflict || result["effect"] != "none" || result["error"] != "invalid_task_state" {
		t.Fatalf("premature complete: %d %s", w.Code, w.Body.String())
	}
	keys, err := store.ListObjects(t.Context(), "control/task-native/")
	if err != nil || len(keys) != 0 {
		t.Fatalf("premature complete left an operation fence: %v %v", keys, err)
	}
	raw, _ := store.GetObject(t.Context(), key)
	var task map[string]any
	_ = json.Unmarshal(raw, &task)
	task["tasks"].([]any)[1].(map[string]any)["status"] = "completed"
	putTask(store, key, task)
	w, begun := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	if w.Code != http.StatusOK || begun["mode"] != "execute" {
		t.Fatalf("complete after nodes: %d %s", w.Code, w.Body.String())
	}
}

func TestNativePrematureCompleteAfterVerifiedPlanCreatesNoFence(t *testing.T) {
	h, store, caller := nativeOperationFixture(t)
	key := "teams/alpha/shared/tasks/main/meta.json"
	first := map[string]any{"action": "plan", "taskId": "main", "overview": "plan first", "nodes": []any{map[string]any{"id": "n1", "title": "first", "assignedTo": "worker-cr"}}}
	_, begun := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": first})
	if begun["mode"] != "execute" {
		t.Fatalf("plan was not admitted: %v", begun)
	}
	// The plan is applied and verified; the actor/task ledger holds the verified
	// plan. e3atk57 then called complete while one node was still in progress.
	putTask(store, key, map[string]any{"task_id": "main", "task_kind": "main", "team_id": "alpha", "status": "in_progress", "assigned_to": "@lead:test", "plan_id": "plan-one",
		"tasks": []any{map[string]any{"task_id": "exec-one", "status": "completed"}, map[string]any{"task_id": "exec-two", "status": "in_progress"}}})
	keys, err := store.ListObjects(t.Context(), "control/task-native/")
	if err != nil || len(keys) != 1 {
		t.Fatalf("ledger fixture unavailable: %v %v", keys, err)
	}
	ledgerKey := "control/task-native/" + keys[0]
	ledgerData, err := store.GetObject(t.Context(), ledgerKey)
	var verified canonicalNativeOperation
	if err != nil || json.Unmarshal(ledgerData, &verified) != nil {
		t.Fatal("ledger fixture unavailable", err)
	}
	verified.State, verified.Result = "verified", map[string]any{"task": map[string]any{"id": "main", "planId": "plan-one"}}
	ledgerData, _ = json.Marshal(verified)
	if err := store.PutObject(t.Context(), ledgerKey, ledgerData); err != nil {
		t.Fatal(err)
	}
	complete := map[string]any{"action": "complete", "taskId": "main", "report": "premature"}
	w, result := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": complete})
	if w.Code != http.StatusConflict || result["effect"] != "none" || result["error"] != "invalid_task_state" {
		t.Fatalf("premature complete after verified plan bypassed precheck: %d %s", w.Code, w.Body.String())
	}
	keys, err = store.ListObjects(t.Context(), "control/task-native/")
	if err != nil || len(keys) != 1 {
		t.Fatalf("premature complete after verified plan created a second operation/fence: %v %v", keys, err)
	}
	// Once every node is completed the same complete begin must execute.
	raw, _ := store.GetObject(t.Context(), key)
	var task map[string]any
	_ = json.Unmarshal(raw, &task)
	task["tasks"].([]any)[1].(map[string]any)["status"] = "completed"
	putTask(store, key, task)
	w, begun = callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": complete})
	if w.Code != http.StatusOK || begun["mode"] != "execute" {
		t.Fatalf("complete after nodes: %d %s", w.Code, w.Body.String())
	}
}

func ops01ChildMeta(taskID string, sizes map[string]int64) map[string]any {
	artifacts := map[string]any{}
	submissionArtifacts := []any{}
	for name, size := range sizes {
		id := "art-" + strings.ReplaceAll(name, "/", "-")
		digest := strings.Repeat("a", 64)
		artifacts[id] = map[string]any{"artifactId": id, "name": name, "kind": "output", "version": digest, "sha256": digest, "size": size}
		submissionArtifacts = append(submissionArtifacts, id)
	}
	return map[string]any{"task_id": taskID, "task_kind": "execution", "main_task_id": "main", "team_id": "alpha", "status": "completed", "assigned_to": "worker-cr", "submission_id": "sub-" + taskID,
		"task_submission": map[string]any{"id": "sub-" + taskID, "request": map[string]any{"status": "SUCCESS", "summary": "done", "artifacts": submissionArtifacts, "report": "summary"}},
		"task_files":      map[string]any{"artifacts": artifacts, "heads": map[string]any{}}}
}

func TestNativeOPS01DeliverableGuardRejectsPlacementAndSmallArtifacts(t *testing.T) {
	h, store, caller := nativeOperationFixture(t)
	mainKey := "teams/alpha/shared/tasks/main/meta.json"
	putTask(store, mainKey, map[string]any{"task_id": "main", "task_kind": "main", "team_id": "alpha", "title": "OPS-01 smoke [C3]", "status": "in_progress", "assigned_to": "@lead:test", "plan_id": "plan-ops",
		"tasks": []any{
			map[string]any{"task_id": "exec-dev", "status": "completed", "assigned_to": "worker-cr", "submission_id": "sub-exec-dev"},
			map[string]any{"task_id": "exec-writer", "status": "completed", "assigned_to": "worker-cr", "submission_id": "sub-exec-writer"},
		}})
	// e3atk47 placement pattern: the writer has the report, the implementation
	// result has the code/output; no single accepted result owns all deliverables.
	putTask(store, "teams/alpha/shared/tasks/exec-writer/meta.json", ops01ChildMeta("exec-writer", map[string]int64{"recovery_report.md": 2000}))
	putTask(store, "teams/alpha/shared/tasks/exec-dev/meta.json", ops01ChildMeta("exec-dev", map[string]int64{"recover.py": 3000, "out/results.jsonl": 191}))
	complete := map[string]any{"action": "complete", "taskId": "main", "report": "done"}
	w, result := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": complete})
	if w.Code != 409 || result["effect"] != "none" || result["error"] != "invalid_task_state" || !strings.Contains(result["message"].(string), "OPS-01 deliverables") {
		t.Fatalf("placement guard: %d %s", w.Code, w.Body.String())
	}
	keys, err := store.ListObjects(t.Context(), "control/task-native/")
	if err != nil || len(keys) != 0 {
		t.Fatalf("deliverable rejection left a fence: %v %v", keys, err)
	}
	// All names present but the report is trivially small (content floor).
	putTask(store, "teams/alpha/shared/tasks/exec-dev/meta.json", ops01ChildMeta("exec-dev", map[string]int64{"recovery_report.md": 50, "recover.py": 3000, "out/results.jsonl": 191}))
	w, result = callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": complete})
	if w.Code != 409 || result["effect"] != "none" || result["error"] != "invalid_task_state" {
		t.Fatalf("size guard: %d %s", w.Code, w.Body.String())
	}
	// Correct ownership + non-trivial sizes: complete may begin (guard passes).
	putTask(store, "teams/alpha/shared/tasks/exec-dev/meta.json", ops01ChildMeta("exec-dev", map[string]int64{"recovery_report.md": 2000, "recover.py": 3000, "out/results.jsonl": 191}))
	w, begun := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": complete})
	if w.Code != 200 || begun["mode"] != "execute" {
		t.Fatalf("guard should pass after fix: %d %s", w.Code, w.Body.String())
	}
}

func TestNativeOPS01DeliverableGuardSkipsNonOPSTasks(t *testing.T) {
	h, store, caller := nativeOperationFixture(t)
	putTask(store, "teams/alpha/shared/tasks/main/meta.json", map[string]any{"task_id": "main", "task_kind": "main", "team_id": "alpha", "title": "SW-01 smoke [C3]", "status": "in_progress", "assigned_to": "@lead:test", "plan_id": "plan-sw",
		"tasks": []any{map[string]any{"task_id": "exec-only", "status": "completed", "assigned_to": "worker-cr", "submission_id": "sub-only"}}})
	complete := map[string]any{"action": "complete", "taskId": "main", "report": "done"}
	w, begun := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": complete})
	if w.Code != 200 || begun["mode"] != "execute" {
		t.Fatalf("non-OPS task must not hit OPS guard: %d %s", w.Code, w.Body.String())
	}
}
func TestNativePrematureAcceptCreatesNoFenceAndAcceptsAfterSubmit(t *testing.T) {
	h, store, caller := nativeOperationFixture(t)
	key := "teams/alpha/shared/tasks/exec-acc/meta.json"
	putTask(store, key, map[string]any{"task_id": "exec-acc", "task_kind": "execution", "main_task_id": "main", "team_id": "alpha", "assigned_to": "worker-cr", "status": "in_progress", "execution": map[string]any{"generation": 1}})
	args := map[string]any{"action": "accept", "taskId": "exec-acc", "submissionId": "sub-acc", "note": "Review recorded"}
	w, result := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	if w.Code != http.StatusConflict || result["effect"] != "none" || result["error"] != "invalid_task_state" {
		t.Fatalf("accept before submit: %d %s", w.Code, w.Body.String())
	}
	keys, err := store.ListObjects(t.Context(), "control/task-native/")
	if err != nil || len(keys) != 0 {
		t.Fatalf("rejected accept left an operation fence: %v %v", keys, err)
	}
	raw, _ := store.GetObject(t.Context(), key)
	var task map[string]any
	_ = json.Unmarshal(raw, &task)
	task["status"], task["submission_id"], task["result_status"] = "submitted", "sub-acc", "SUCCESS"
	putTask(store, key, task)
	w, begun := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	if w.Code != http.StatusOK || begun["mode"] != "execute" {
		t.Fatalf("accept after submit: %d %s", w.Code, w.Body.String())
	}
}

func TestNativeAcceptOnCompletedCreatesNoFence(t *testing.T) {
	h, store, caller := nativeOperationFixture(t)
	key := "teams/alpha/shared/tasks/exec-done/meta.json"
	putTask(store, key, map[string]any{"task_id": "exec-done", "task_kind": "execution", "main_task_id": "main", "team_id": "alpha", "assigned_to": "worker-cr", "status": "completed", "submission_id": "sub-done", "result_status": "SUCCESS", "execution": map[string]any{"generation": 1}})
	args := map[string]any{"action": "accept", "taskId": "exec-done", "submissionId": "sub-done", "note": "Already completed"}
	w, result := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	if w.Code != http.StatusConflict || result["effect"] != "none" || result["error"] != "invalid_task_state" {
		t.Fatalf("accept on completed: %d %s", w.Code, w.Body.String())
	}
	keys, err := store.ListObjects(t.Context(), "control/task-native/")
	if err != nil || len(keys) != 0 {
		t.Fatalf("completed accept left an operation fence: %v %v", keys, err)
	}
}

func TestNativeDuplicatePlanCreatesNoFence(t *testing.T) {
	h, store, caller := nativeOperationFixture(t)
	key := "teams/alpha/shared/tasks/main/meta.json"
	putTask(store, key, map[string]any{"task_id": "main", "task_kind": "main", "team_id": "alpha", "status": "assigned", "assigned_to": "worker-cr",
		"tasks": []any{map[string]any{"task_id": "exec-one", "status": "assigned"}}})
	args := map[string]any{"action": "plan", "taskId": "main", "overview": "duplicate", "nodes": []any{map[string]any{"id": "n1", "title": "x", "assignedTo": "worker-cr"}}}
	w, result := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	if w.Code != http.StatusConflict || result["effect"] != "none" || result["error"] != "invalid_task_state" {
		t.Fatalf("duplicate plan: %d %s", w.Code, w.Body.String())
	}
	keys, err := store.ListObjects(t.Context(), "control/task-native/")
	if err != nil || len(keys) != 0 {
		t.Fatalf("duplicate plan left an operation fence: %v %v", keys, err)
	}
}

func TestNativeDuplicatePlanWithExistingLedgerReturnsEffectNone(t *testing.T) {
	h, store, caller := nativeOperationFixture(t)
	key := "teams/alpha/shared/tasks/main/meta.json"
	first := map[string]any{"action": "plan", "taskId": "main", "overview": "first plan", "nodes": []any{map[string]any{"id": "n1", "title": "first", "assignedTo": "worker-cr"}}}
	_, begun := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": first})
	if begun["mode"] != "execute" {
		t.Fatalf("first plan was not admitted: %v", begun)
	}
	// Simulate the first plan having been applied and its receipt verified: the
	// main task is assigned with nodes, and the actor-scoped ledger holds the
	// finished plan (the e3atk45 state before the late re-plan).
	putTask(store, key, map[string]any{"task_id": "main", "task_kind": "main", "team_id": "alpha", "status": "assigned", "assigned_to": "@lead:test", "plan_id": "plan-one", "tasks": []any{map[string]any{"task_id": "exec-one", "status": "assigned"}}})
	keys, err := store.ListObjects(t.Context(), "control/task-native/")
	if err != nil || len(keys) != 1 {
		t.Fatalf("ledger fixture unavailable: %v %v", keys, err)
	}
	ledgerKey := "control/task-native/" + keys[0]
	ledgerData, err := store.GetObject(t.Context(), ledgerKey)
	var verified canonicalNativeOperation
	if err != nil || json.Unmarshal(ledgerData, &verified) != nil {
		t.Fatal("ledger fixture unavailable", err)
	}
	verified.State, verified.Result = "verified", map[string]any{"task": map[string]any{"id": "main", "planId": "plan-one"}}
	ledgerData, _ = json.Marshal(verified)
	if err := store.PutObject(t.Context(), ledgerKey, ledgerData); err != nil {
		t.Fatal(err)
	}
	second := map[string]any{"action": "plan", "taskId": "main", "overview": "replanned differ", "nodes": []any{map[string]any{"id": "n2", "title": "second", "assignedTo": "worker-cr"}}}
	w, result := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": second})
	if w.Code != http.StatusConflict || result["effect"] != "none" || result["error"] != "invalid_task_state" {
		t.Fatalf("duplicate plan bypassed precheck: %d %s", w.Code, w.Body.String())
	}
	keys, err = store.ListObjects(t.Context(), "control/task-native/")
	if err != nil || len(keys) != 1 {
		t.Fatalf("duplicate plan created a second operation/fence: %v %v", keys, err)
	}
}

func TestNativeRejectRequiresSubmittedCandidate(t *testing.T) {
	h, store, caller := nativeOperationFixture(t)
	key := "teams/alpha/shared/tasks/exec-rej/meta.json"
	putTask(store, key, map[string]any{"task_id": "exec-rej", "task_kind": "execution", "main_task_id": "main", "team_id": "alpha", "assigned_to": "worker-cr", "status": "in_progress", "execution": map[string]any{"generation": 1}})
	args := map[string]any{"action": "reject", "taskId": "exec-rej", "submissionId": "sub-rej", "note": "no"}
	w, result := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	if w.Code != http.StatusConflict || result["effect"] != "none" || result["error"] != "invalid_task_state" {
		t.Fatalf("reject before submit: %d %s", w.Code, w.Body.String())
	}
	keys, err := store.ListObjects(t.Context(), "control/task-native/")
	if err != nil || len(keys) != 0 {
		t.Fatalf("rejected reject left an operation fence: %v %v", keys, err)
	}
	raw, _ := store.GetObject(t.Context(), key)
	var task map[string]any
	_ = json.Unmarshal(raw, &task)
	task["status"], task["submission_id"], task["result_status"] = "submitted", "sub-rej", "REVISION_NEEDED"
	putTask(store, key, task)
	w, begun := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	if w.Code != http.StatusOK || begun["mode"] != "execute" {
		t.Fatalf("reject after submit: %d %s", w.Code, w.Body.String())
	}
}

// R1 writes the transition into the service row and does not reconstruct the
// legacy protocol receipts (review.id / completionId residuals). A completed
// authoritative state must still verify the canonical finish, otherwise every
// applied mutation is reported as effect=unknown.
func TestNativeFinishAcceptsServiceTransitionReceipts(t *testing.T) {
	t.Run("accept", func(t *testing.T) {
		h, store, caller := nativeOperationFixture(t)
		key := "teams/alpha/shared/tasks/exec-one/meta.json"
		putTask(store, key, map[string]any{"task_id": "exec-one", "task_kind": "execution", "main_task_id": "main", "team_id": "alpha", "assigned_to": "worker-cr", "status": "submitted", "submission_id": "sub-1"})
		args := map[string]any{"action": "accept", "taskId": "exec-one", "submissionId": "sub-1"}
		_, begun := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
		if begun["mode"] != "execute" {
			t.Fatal(begun)
		}
		raw, _ := store.GetObject(t.Context(), key)
		var task map[string]any
		_ = json.Unmarshal(raw, &task)
		task["status"] = "completed"
		putTask(store, key, task)
		receipt := map[string]any{"id": "exec-one", "status": "completed", "task_kind": "execution", "submission_id": "sub-1"}
		_, verified := callNativeOperation(h, caller, map[string]any{"mode": "finish", "operationId": begun["operationId"], "arguments": args, "result": receipt})
		if verified["mode"] != "verified" {
			t.Fatalf("service accept receipt not verified: %v", verified)
		}
	})
	t.Run("submit", func(t *testing.T) {
		h, store, caller := nativeOperationFixture(t)
		key := "teams/alpha/shared/tasks/exec-two/meta.json"
		putTask(store, key, map[string]any{"task_id": "exec-two", "task_kind": "execution", "main_task_id": "main", "team_id": "alpha", "assigned_to": "worker-cr", "status": "in_progress",
			"execution": map[string]any{"generation": 1}})
		args := map[string]any{"action": "submit", "taskId": "exec-two"}
		_, begun := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
		if begun["mode"] != "execute" {
			t.Fatal(begun)
		}
		raw, _ := store.GetObject(t.Context(), key)
		var task map[string]any
		_ = json.Unmarshal(raw, &task)
		task["status"], task["submission_id"] = "submitted", "sub-2"
		putTask(store, key, task)
		receipt := map[string]any{"id": "exec-two", "status": "submitted", "task_kind": "execution", "submission_id": "sub-2"}
		_, verified := callNativeOperation(h, caller, map[string]any{"mode": "finish", "operationId": begun["operationId"], "arguments": args, "result": receipt})
		if verified["mode"] != "verified" {
			t.Fatalf("service submit receipt not verified: %v", verified)
		}
	})
	t.Run("complete", func(t *testing.T) {
		h, store, caller := nativeOperationFixture(t)
		key := "teams/alpha/shared/tasks/main/meta.json"
		args := map[string]any{"action": "complete", "taskId": "main", "report": "final report"}
		_, begun := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
		if begun["mode"] != "execute" {
			t.Fatal(begun)
		}
		raw, _ := store.GetObject(t.Context(), key)
		var task map[string]any
		_ = json.Unmarshal(raw, &task)
		task["status"] = "completed"
		putTask(store, key, task)
		receipt := map[string]any{"id": "main", "status": "completed", "task_kind": "main"}
		_, verified := callNativeOperation(h, caller, map[string]any{"mode": "finish", "operationId": begun["operationId"], "arguments": args, "result": receipt})
		if verified["mode"] != "verified" {
			t.Fatalf("service completion receipt not verified: %v", verified)
		}
	})
	t.Run("accept_envelope", func(t *testing.T) {
		h, store, caller := nativeOperationFixture(t)
		key := "teams/alpha/shared/tasks/exec-one/meta.json"
		putTask(store, key, map[string]any{"task_id": "exec-one", "task_kind": "execution", "main_task_id": "main", "team_id": "alpha", "assigned_to": "worker-cr", "status": "submitted", "submission_id": "sub-1"})
		args := map[string]any{"action": "accept", "taskId": "exec-one", "submissionId": "sub-1"}
		_, begun := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
		if begun["mode"] != "execute" {
			t.Fatal(begun)
		}
		raw, _ := store.GetObject(t.Context(), key)
		var task map[string]any
		_ = json.Unmarshal(raw, &task)
		task["status"] = "completed"
		putTask(store, key, task)
		// The exact legacy envelope the R1 gateway returns for an accept.
		receipt := map[string]any{
			"task":           map[string]any{"id": "exec-one", "status": "completed", "kind": "execution", "submissionId": "sub-1"},
			"review":         map[string]any{"id": "service-accept:sub-1", "submissionId": "sub-1", "accepted": true, "status": "completed"},
			"mainProjection": "pending",
		}
		_, verified := callNativeOperation(h, caller, map[string]any{"mode": "finish", "operationId": begun["operationId"], "arguments": args, "result": receipt})
		if verified["mode"] != "verified" {
			t.Fatalf("synthesized service accept receipt not verified: %v", verified)
		}
	})
	t.Run("reject_envelope", func(t *testing.T) {
		h, store, caller := nativeOperationFixture(t)
		key := "teams/alpha/shared/tasks/exec-one/meta.json"
		putTask(store, key, map[string]any{"task_id": "exec-one", "task_kind": "execution", "main_task_id": "main", "team_id": "alpha", "assigned_to": "worker-cr", "status": "submitted", "submission_id": "sub-1"})
		args := map[string]any{"action": "reject", "taskId": "exec-one", "submissionId": "sub-1"}
		_, begun := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
		if begun["mode"] != "execute" {
			t.Fatal(begun)
		}
		raw, _ := store.GetObject(t.Context(), key)
		var task map[string]any
		_ = json.Unmarshal(raw, &task)
		task["status"] = "revision"
		putTask(store, key, task)
		receipt := map[string]any{
			"task":           map[string]any{"id": "exec-one", "status": "revision", "kind": "execution", "submissionId": "sub-1"},
			"review":         map[string]any{"id": "service-reject:sub-1", "submissionId": "sub-1", "accepted": false, "status": "revision"},
			"mainProjection": "pending",
		}
		_, verified := callNativeOperation(h, caller, map[string]any{"mode": "finish", "operationId": begun["operationId"], "arguments": args, "result": receipt})
		if verified["mode"] != "verified" {
			t.Fatalf("synthesized service reject receipt not verified: %v", verified)
		}
	})
	t.Run("envelope_candidate_mismatch_fails_closed", func(t *testing.T) {
		h, store, caller := nativeOperationFixture(t)
		key := "teams/alpha/shared/tasks/exec-one/meta.json"
		putTask(store, key, map[string]any{"task_id": "exec-one", "task_kind": "execution", "main_task_id": "main", "team_id": "alpha", "assigned_to": "worker-cr", "status": "submitted", "submission_id": "sub-1"})
		args := map[string]any{"action": "accept", "taskId": "exec-one", "submissionId": "sub-1"}
		_, begun := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
		raw, _ := store.GetObject(t.Context(), key)
		var task map[string]any
		_ = json.Unmarshal(raw, &task)
		task["status"], task["submission_id"] = "completed", "sub-9"
		putTask(store, key, task)
		receipt := map[string]any{
			"task":           map[string]any{"id": "exec-one", "status": "completed", "submissionId": "sub-1"},
			"review":         map[string]any{"id": "service-accept:sub-1", "submissionId": "sub-1", "accepted": true, "status": "completed"},
			"mainProjection": "pending",
		}
		w, rejected := callNativeOperation(h, caller, map[string]any{"mode": "finish", "operationId": begun["operationId"], "arguments": args, "result": receipt})
		if w.Code == http.StatusOK || rejected["mode"] == "verified" {
			t.Fatalf("mismatched envelope candidate verified: %d %s", w.Code, w.Body.String())
		}
	})
	t.Run("mismatched_decision_fails_closed", func(t *testing.T) {
		h, store, caller := nativeOperationFixture(t)
		key := "teams/alpha/shared/tasks/exec-one/meta.json"
		putTask(store, key, map[string]any{"task_id": "exec-one", "task_kind": "execution", "main_task_id": "main", "team_id": "alpha", "assigned_to": "worker-cr", "status": "submitted", "submission_id": "sub-1"})
		args := map[string]any{"action": "accept", "taskId": "exec-one", "submissionId": "sub-1"}
		_, begun := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
		raw, _ := store.GetObject(t.Context(), key)
		var task map[string]any
		_ = json.Unmarshal(raw, &task)
		task["status"], task["submission_id"] = "completed", "sub-9"
		putTask(store, key, task)
		receipt := map[string]any{"id": "exec-one", "status": "completed", "submission_id": "sub-1"}
		w, rejected := callNativeOperation(h, caller, map[string]any{"mode": "finish", "operationId": begun["operationId"], "arguments": args, "result": receipt})
		if w.Code == http.StatusOK || rejected["mode"] == "verified" {
			t.Fatalf("mismatched candidate verified: %d %s", w.Code, w.Body.String())
		}
	})
}
func TestRecoveredWorkerCanReportBlockedAfterUnknownSubmission(t *testing.T) {
	for _, tc := range []struct {
		name, status, action, result, want string
		ended                              bool
	}{
		{"blocked report", "in_progress", "submit", "BLOCKED", "execute", true},
		{"succeeded report", "in_progress", "submit", "SUCCESS", "verify", true},
		{"new execution", "in_progress", "begin", "", "verify", true},
		{"prior call still running", "in_progress", "submit", "BLOCKED", "verify", false},
		{"already submitted", "submitted", "submit", "BLOCKED", "verify", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, store, caller := nativeOperationFixture(t)
			h.recovery = NewTaskRecoveryHandler(h, ServerDeps{})
			h.recovery.instance = func(context.Context, *authpkg.CallerIdentity) (string, string, error) {
				return "native-instance", "openclaw", nil
			}
			const key = "teams/alpha/shared/tasks/execution/meta.json"
			record := map[string]any{
				"task_id": "execution", "task_kind": "execution", "status": "in_progress",
				"assigned_to": caller.Username, "notifyTxn": "same-assignment",
				"execution": map[string]any{"generation": uint64(1)},
			}
			putTask(store, key, record)
			input := map[string]any{"action": "submit", "taskId": "execution", "status": "SUCCESS", "summary": "prior result"}
			_, begun := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": input})
			if begun["mode"] != "execute" {
				t.Fatal(begun)
			}
			if tc.ended {
				_, saved := callNativeOperation(h, caller, map[string]any{
					"mode": "unknown", "operationId": begun["operationId"], "arguments": input,
				})
				if saved["mode"] != "unknown" {
					t.Fatal(saved)
				}
			}
			record["status"] = tc.status
			record["execution"] = map[string]any{"generation": uint64(2), "process_id": "canonical-process",
				"instance_id": "native-instance", "state": "needs_verification"}
			if tc.status == "submitted" {
				record["submission_id"] = "another-submission"
			}
			putTask(store, key, record)
			input = map[string]any{"action": tc.action, "taskId": "execution"}
			if tc.action == "submit" {
				input["status"], input["summary"] = tc.result, "prior tool needs verification"
			}
			w, next := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": input})
			if w.Code != 200 || next["mode"] != tc.want {
				t.Fatalf("recovered decision: %d %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestNativeForceFinishIndependentOfUncertainMainOperation(t *testing.T) {
	for _, action := range []string{"plan", "amend", "complete", "cancel"} {
		t.Run(action, func(t *testing.T) {
			h, _, caller := nativeOperationFixture(t)
			args := map[string]any{"action": action, "taskId": "main"}
			if action == "amend" {
				args["replacementNodes"] = planRequest().Nodes
			}
			w, original := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
			if original["mode"] != "execute" {
				t.Fatal(w.Body.String())
			}
			_, admitted := callNativeOperation(h, caller, map[string]any{"mode": "admit", "arguments": map[string]any{"action": "get", "taskId": "main"}})
			if admitted["mode"] != "admitted" {
				t.Fatal("Leader cannot inspect task", admitted)
			}
			force := map[string]any{"action": "force_finish", "taskId": "main", "report": "Available findings", "reason": "Worker unavailable, C unfinished, report missing"}
			w, begun := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": force})
			if begun["mode"] != "execute" {
				t.Fatal(w.Body.String())
			}
			w = callForceFinish(h, caller)
			var receipt map[string]any
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &receipt) != nil {
				t.Fatal(w.Body.String())
			}
			_, retry := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": force})
			if retry["mode"] != "execute" || retry["operationId"] != begun["operationId"] {
				t.Fatal("lost response", retry)
			}
			w, done := callNativeOperation(h, caller, map[string]any{"mode": "finish", "arguments": force, "operationId": begun["operationId"], "result": receipt})
			if done["mode"] != "verified" {
				t.Fatal(w.Body.String())
			}
			_, prior := callNativeOperation(h, caller, map[string]any{"mode": "unknown", "arguments": args, "operationId": original["operationId"]})
			if prior["mode"] != "unknown" {
				t.Fatal("prior ledger overwritten", prior)
			}
		})
	}
}

func TestNativeForceFinishCanCorrectMissingArtifactBeforeCommit(t *testing.T) {
	h, _, caller := nativeOperationFixture(t)
	args := map[string]any{"action": "force_finish", "taskId": "main", "report": "Available findings", "reason": "Missing report", "artifacts": []string{"bad-id"}}
	_, start := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	if w := callForceFinish(h, caller, "bad-id"); w.Code != 404 {
		t.Fatal(w.Body.String())
	}
	_, _ = callNativeOperation(h, caller, map[string]any{"mode": "unknown", "arguments": args, "operationId": start["operationId"]})
	delete(args, "artifacts")
	_, retry := callNativeOperation(h, caller, map[string]any{"mode": "begin", "arguments": args})
	if retry["mode"] != "execute" {
		t.Fatal(retry)
	}
}
