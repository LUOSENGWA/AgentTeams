package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"strings"

	authpkg "github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/auth"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/httputil"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/service"
)

// A separate framework ledger fences ambiguous canonical CLI calls without
// blocking their own Task transactions with a generic started operation.
type canonicalFilesPutIntent struct {
	Name   string `json:"name,omitempty"`
	Kind   string `json:"kind,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
}
type canonicalNativeOperation struct {
	sourceActor     string                   // Current authenticated Matrix identity, resolved for this request only.
	Generation      uint64                   `json:"generation,omitempty"`
	Action          string                   `json:"action"`
	SourceEventID   string                   `json:"source_event_id,omitempty"`
	SubmissionID    string                   `json:"submission_id,omitempty"`
	ReworkID        string                   `json:"rework_id,omitempty"`
	CorrectionID    string                   `json:"correction_id,omitempty"`
	CompletionRound string                   `json:"completion_round,omitempty"`
	ID              string                   `json:"id"`
	Intent          string                   `json:"intent"`
	State           string                   `json:"state"`
	TaskKey         string                   `json:"task_key,omitempty"`
	TaskID          string                   `json:"task_id,omitempty"`
	Team            string                   `json:"team,omitempty"`
	FilesPut        *canonicalFilesPutIntent `json:"files_put,omitempty"`
	Result          map[string]any           `json:"result,omitempty"`
}
type canonicalNativeRequest struct {
	Mode                string            `json:"mode"`
	Arguments           map[string]any    `json:"arguments"`
	ContentFingerprints map[string]string `json:"contentFingerprints,omitempty"`
	OperationID         string            `json:"operationId,omitempty"`
	Result              map[string]any    `json:"result,omitempty"`
}

func canonicalNativeHash(value any) string {
	data, _ := json.Marshal(value)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func canonicalNativeLedgerKey(actor []string) string {
	return "control/task-native/" + canonicalNativeHash(actor) + ".json"
}

func writeNativePlanAssigneeReject(w http.ResponseWriter, status int, message string) {
	httputil.WriteJSON(w, status, map[string]any{
		"ok": false, "effect": "none", "error": "invalid_task_plan_assignee", "message": message,
	})
}

func (h *ProjectHandler) nativeOperationScope(w http.ResponseWriter, r *http.Request, input canonicalNativeRequest) (string, canonicalNativeOperation, bool) {
	caller := authpkg.CallerFromContext(r.Context())
	scope := canonicalNativeOperation{Action: coordinationString(input.Arguments, "action"), SubmissionID: coordinationString(input.Arguments, "submissionId")}
	if scope.Action == "files_put" && input.Mode == "begin" {
		name := strings.TrimSpace(coordinationString(input.Arguments, "name"))
		source := strings.TrimSpace(coordinationString(input.Arguments, "source"))
		if name == "" && source != "" {
			name = path.Base(source)
		}
		kind := strings.TrimSpace(coordinationString(input.Arguments, "kind"))
		if kind == "" {
			kind = "intermediate"
		}
		sha := ""
		if input.ContentFingerprints != nil {
			sha = input.ContentFingerprints[source]
			if sha == "" {
				sha = input.ContentFingerprints[name]
			}
		}
		if name != "" {
			scope.FilesPut = &canonicalFilesPutIntent{Name: name, Kind: kind, SHA256: sha}
		}
	}
	activeInstance := ""
	if caller == nil || (caller.Role != authpkg.RoleManager && caller.Role != authpkg.RoleTeamLeader && caller.Role != authpkg.RoleWorker) || (caller.ServiceAccountNamespace != "" && caller.ServiceAccountNamespace != h.namespace) {
		writeError(w, 403, "registered Task actor required")
		return "", scope, false
	}
	actor := []string{h.namespace, caller.Role, caller.Username}
	if caller.Role != authpkg.RoleManager {
		if h.coordination == nil {
			writeError(w, 503, "registered Task actor unavailable")
			return "", scope, false
		}
		worker, err := h.coordination.worker(r.Context(), caller.Username)
		if err != nil {
			writeError(w, 403, "registered Task actor required")
			return "", scope, false
		}
		actor[1], actor[2] = "worker", worker.Name
		state, _, err := (&service.WorkerMatrixStore{Storage: h.oss}).Load(r.Context(), worker.Spec.EffectiveWorkerName(worker.Name))
		process := r.Header.Get("X-AgentTeams-Process-ID")
		if err != nil {
			writeError(w, 503, "registered native start unavailable")
			return "", scope, false
		}
		if process == "" || state.ActiveStart.ProcessID != process || state.ActiveStart.InstanceID == "" {
			httputil.WriteJSON(w, http.StatusConflict, map[string]any{"ok": false, "effect": "none",
				"error": "invalid_native_process", "message": "Native process was replaced; wait for the current worker process and retry."})
			return "", scope, false
		}
		activeInstance = state.ActiveStart.InstanceID
		if input.Mode == "begin" && scope.Action == "plan" && caller.Role == authpkg.RoleTeamLeader {
			nodes, _ := input.Arguments["nodes"].([]any)
			for _, raw := range nodes {
				node, _ := raw.(map[string]any)
				assignee := strings.TrimPrefix(strings.TrimSpace(coordinationString(node, "assignedTo")), "user:")
				if assignee == "" {
					writeNativePlanAssigneeReject(w, 403, "Every plan node requires an assignedTo Worker registered in your Team.")
					return "", scope, false
				}
				target, resolveErr := h.coordination.worker(r.Context(), assignee)
				if resolveErr != nil {
					writeNativePlanAssigneeReject(w, 403, "Plan assignee must be a registered Worker (use the exact Worker name from the Team; do not use a display name or an unregistered alias).")
					return "", scope, false
				}
				if target.Name == worker.Name {
					writeNativePlanAssigneeReject(w, 403, "Choose an independent registered Worker from your Team for the self-assigned node.")
					return "", scope, false
				}
				if _, teamErr := h.coordination.memberTeam(r.Context(), target.Name, "worker", caller.Team); teamErr != nil {
					writeNativePlanAssigneeReject(w, 403, "Plan assignee is outside your Team; choose a Worker member of this Team.")
					return "", scope, false
				}
				var event coordinationEvent
				if readyErr := h.coordination.targetWorker(&event, target); readyErr != nil {
					writeNativePlanAssigneeReject(w, 409, "Plan assignee is not ready for task coordination; wait for the Worker to be Running and retry.")
					return "", scope, false
				}
			}
		}
	}
	if coordinationString(input.Arguments, "action") == "create" {
		source := coordinationMap(input.Arguments, "_nativeSource")
		event, room, user := coordinationString(source, "eventId"), coordinationString(source, "roomId"), coordinationString(source, "userId")
		if (caller.Role != authpkg.RoleManager && caller.Role != authpkg.RoleTeamLeader) || !strings.HasPrefix(event, "$") || !strings.HasPrefix(room, "!") || !strings.HasPrefix(user, "@") || h.coordination == nil {
			writeError(w, 403, "verified original request required")
			return "", scope, false
		}
		actorName := actor[2]
		if caller.Role == authpkg.RoleManager {
			manager, err := h.coordination.manager(r.Context(), caller.Username)
			if err != nil {
				writeError(w, 403, "registered Manager required")
				return "", scope, false
			}
			actorName = manager.Name
		}
		original, status := h.coordination.taskSourceRequestFor(r.Context(), taskSourceKind(caller), actorName, room, event, user)
		if status != 0 {
			writeError(w, status, "original request authority unavailable")
			return "", scope, false
		}
		actor[2] = actorName
		// Source scope deliberately excludes Leader/arguments: changing the model's
		// proposed plan or dispatch target cannot evade an unresolved source call.
		actor = append(actor, "source", room, user, event)
		scope.SourceEventID = event
		scope.sourceActor = actorName
		if input.Mode == "begin" {
			related, _ := source["relatedSources"].([]any)
			if len(related) > 50 {
				writeError(w, http.StatusBadRequest, "too many related request sources")
				return "", scope, false
			}
			for _, raw := range related {
				id, _ := raw.(string)
				if !strings.HasPrefix(id, "$") || id == event {
					writeError(w, http.StatusBadRequest, "distinct related request event IDs required")
					return "", scope, false
				}
				body, status := h.coordination.taskSourceRequestFor(r.Context(), taskSourceKind(caller), actorName, room, id, user)
				if status != 0 {
					writeError(w, status, "related request authority unavailable")
					return "", scope, false
				}
				if body == original {
					httputil.WriteJSON(w, http.StatusConflict, map[string]any{"ok": false, "effect": "none", "error": "repeated_task_request", "message": repeatedTaskRequestMessage})
					return "", scope, false
				}
			}
			resolved, status, message := h.resolveTaskHandoff(r.Context(), caller, coordinationString(input.Arguments, "leader"), event, room, user, "")
			if status != 0 {
				httputil.WriteJSON(w, status, map[string]any{"ok": false, "effect": "none", "error": "invalid_task_handoff", "message": message})
				return "", scope, false
			}
			scope.TaskID = sourceMainTaskID(resolved.ActorName, resolved.StorageTeam, resolved.RecipientName, event)
			scope.Team = resolved.StorageTeam
			scope.TaskKey = path.Join("teams", scope.Team, "shared/tasks", scope.TaskID, "meta.json")
		}
	} else {
		id := coordinationString(input.Arguments, "taskId")
		if !isSafeTaskID(id) {
			writeError(w, 400, "valid task identity required")
			return "", scope, false
		}
		if team := coordinationString(input.Arguments, "team"); team != "" {
			query := r.URL.Query()
			query.Set("team", team)
			r.URL.RawQuery = query.Encode()
		}
		key, team, ok := h.resolveTaskMetaCommitKey(w, r, id)
		if !ok {
			return "", scope, false
		}
		scope.TaskID, scope.Team, scope.TaskKey = id, team, key
		// Read the execution generation through the state backend seam
		// (task/v1 design, the recovery cutover pattern): the file backend reads the same
		// OSS object as before; the R1 backend reconstructs the document
		// from the service row, where task documents live on cutover
		// stacks and the OSS object never exists.
		raw, _, err := h.taskState.ReadTask(r.Context(), key)
		var task struct {
			Kind         string `json:"task_kind"`
			MainTaskID   string `json:"main_task_id"`
			Status       string `json:"status"`
			SubmissionID string `json:"submission_id"`
			ResultStatus string `json:"result_status"`
			CorrectionID string `json:"task_correction_id"`
			Execution    struct {
				Generation uint64 `json:"generation"`
				State      string `json:"state"`
				ProcessID  string `json:"process_id"`
				InstanceID string `json:"instance_id"`
			} `json:"execution"`
		}
		if err != nil || json.Unmarshal(raw, &task) != nil {
			writeError(w, 503, "Task execution authority unavailable")
			return "", scope, false
		}
		// A prior ledger entry for this actor means this call is a recovery /
		// verification / replay of that operation. Let the native ledger path
		// decide (recovered/verify/admitted); state prechecks below must only
		// guard a fresh begin that could otherwise fence a later legitimate
		// retry or recovery. e3atk25 expose that prechecks must not block retries.
		ledgerPending := false
		if input.Mode == "begin" && h.oss != nil {
			// The ledger actor is scoped to the exact task; compute the same key
			// the handler will use before deciding whether this begin is fresh.
			ledgerActor := append(append([]string{}, actor...), "task", team, id)
			if data, err := h.oss.GetObject(r.Context(), canonicalNativeLedgerKey(ledgerActor)); err == nil {
				var prior canonicalNativeOperation
				if json.Unmarshal(data, &prior) != nil || prior.ID == "" {
					ledgerPending = true
				} else if prior.State != "verified" || prior.Action == scope.Action {
					// Unverified entries keep the recovery/fence path; same-action
					// verified entries are replays/recoveries (e.g. duplicate plan or
					// files_put) that the ledger itself owns. Only a verified entry for
					// a different action is a fresh begin intent, so state prechecks
					// must run for it (F-G023-030: premature complete after a verified
					// plan used to skip the precheck and fence on a CLI 409).
					ledgerPending = true
				}
			}
		}
		// A submit before the execution has begun cannot commit: SubmitTask
		// rejects an assigned/planned execution. Return effect none before the
		// ledger records anything, otherwise the failed attempt would occupy a
		// generation-0 unknown slot and fence the later submit after begin.
		if !ledgerPending && input.Mode == "begin" && scope.Action == "submit" && task.Kind == "execution" &&
			(task.Status == "assigned" || task.Status == "planned") {
			httputil.WriteJSON(w, http.StatusConflict, map[string]any{"ok": false, "effect": "none",
				"error": "invalid_task_state", "message": "Task execution has not begun; wait for begin and retry submit."})
			return "", scope, false
		}
		// A submit while the execution is in_progress but its native start is not
		// ready cannot commit: SubmitTask's ownedTaskExecution rejects a
		// missing/queued state, a different process, or a different instance.
		// Mirror those checks here so a race returns effect none instead of a CLI
		// 409 that would occupy the actor's single ledger slot as unknown and fence
		// every retry (e3atk25 OPS-01).
		if !ledgerPending && input.Mode == "begin" && scope.Action == "submit" && task.Kind == "execution" && task.Status == "in_progress" {
			ex := task.Execution
			headerProcess := r.Header.Get("X-AgentTeams-Process-ID")
			stateReady := ex.State == "" || ex.State == "active" || ex.State == "needs_verification"
			processReady := ex.ProcessID == "" || headerProcess == "" || ex.ProcessID == headerProcess
			instanceReady := ex.InstanceID == "" || activeInstance == "" || ex.InstanceID == activeInstance
			generationReady := ex.Generation > 0 || (ex.State == "" && ex.ProcessID == "" && ex.InstanceID == "")
			if !stateReady || !processReady || !instanceReady || !generationReady {
				httputil.WriteJSON(w, http.StatusConflict, map[string]any{"ok": false, "effect": "none",
					"error": "invalid_task_execution", "message": "Execution is not ready for submission (native start/state/instance mismatch); wait for begin to complete and retry."})
				return "", scope, false
			}
		}
		// files_put publication also needs a started, matching execution; mirror
		// PublishTaskFile's ownership preconditions before the ledger records a
		// fresh begin so a readiness race returns effect none instead of a CLI
		// 409 that would leave an unknown files_put fence (e3atk29 AT-CL-10).
		if !ledgerPending && input.Mode == "begin" && scope.Action == "files_put" && task.Kind == "execution" &&
			(task.Status == "in_progress" || task.Status == "submitted") {
			ex := task.Execution
			headerProcess := r.Header.Get("X-AgentTeams-Process-ID")
			reporting := strings.EqualFold(coordinationString(input.Arguments, "kind"), "output")
			stateReady := ex.State == "" || ex.State == "active" || (reporting && ex.State == "needs_verification")
			processReady := ex.ProcessID == "" || headerProcess == "" || ex.ProcessID == headerProcess
			instanceReady := ex.InstanceID == "" || activeInstance == "" || ex.InstanceID == activeInstance
			generationReady := ex.Generation > 0 || (ex.State == "" && ex.ProcessID == "" && ex.InstanceID == "")
			if !stateReady || !processReady || !instanceReady || !generationReady {
				httputil.WriteJSON(w, http.StatusConflict, map[string]any{"ok": false, "effect": "none",
					"error": "invalid_task_execution", "message": "Execution is not ready for file publication (native start/state/instance mismatch); wait for begin to complete and retry."})
				return "", scope, false
			}
		}
		// A complete while any execution node is still incomplete cannot commit:
		// CompleteTask requires every node to be completed. Reject before the
		// ledger records anything so a premature complete does not leave an
		// unknown fence that blocks the post-work retry.
		if !ledgerPending && input.Mode == "begin" && scope.Action == "complete" &&
			strings.TrimSpace(coordinationString(input.Arguments, "forceFinishReason")) == "" {
			var main map[string]any
			if err := json.Unmarshal(raw, &main); err == nil {
				nodes, _ := main["tasks"].([]any)
				for _, item := range nodes {
					node, _ := item.(map[string]any)
					if coordinationString(node, "status") != "completed" {
						httputil.WriteJSON(w, http.StatusConflict, map[string]any{"ok": false, "effect": "none",
							"error": "invalid_task_state", "message": "Every execution node must be completed before completion."})
						return "", scope, false
					}
				}
				if message := h.validateOPS01Deliverables(r.Context(), main, key, team); message != "" {
					httputil.WriteJSON(w, http.StatusConflict, map[string]any{"ok": false, "effect": "none",
						"error": "invalid_task_state", "message": message})
					return "", scope, false
				}
			}
		}
		// Accept requires the exact submitted candidate. A speculative accept
		// before submit (or with a stale submission id) cannot commit and would
		// occupy the actor's single native-operation slot as unknown, fencing
		// every later leader mutation including complete.
		if !ledgerPending && input.Mode == "begin" && scope.Action == "accept" && task.Kind == "execution" {
			if task.Status == "completed" {
				httputil.WriteJSON(w, http.StatusConflict, map[string]any{"ok": false, "effect": "none",
					"error": "invalid_task_state", "message": "Execution is already completed and accepted; continue to complete."})
				return "", scope, false
			}
			if task.Status == "assigned" || task.Status == "planned" || task.Status == "in_progress" {
				httputil.WriteJSON(w, http.StatusConflict, map[string]any{"ok": false, "effect": "none",
					"error": "invalid_task_state", "message": "Accept requires a submitted candidate; wait for the execution to submit."})
				return "", scope, false
			}
			if task.Status == "submitted" && (scope.SubmissionID == "" || scope.SubmissionID != task.SubmissionID) {
				httputil.WriteJSON(w, http.StatusConflict, map[string]any{"ok": false, "effect": "none",
					"error": "invalid_task_submission", "message": "Accept requires the execution's exact submitted candidate id."})
				return "", scope, false
			}
		}
		// Reject requires an exact submitted candidate; rejecting an unfinished
		// or already completed execution cannot commit and would fence the
		// leader's actor slot.
		if !ledgerPending && input.Mode == "begin" && scope.Action == "reject" && task.Kind == "execution" {
			if task.Status != "submitted" {
				httputil.WriteJSON(w, http.StatusConflict, map[string]any{"ok": false, "effect": "none",
					"error": "invalid_task_state", "message": "Reject requires a submitted candidate."})
				return "", scope, false
			}
			if scope.SubmissionID == "" || scope.SubmissionID != task.SubmissionID {
				httputil.WriteJSON(w, http.StatusConflict, map[string]any{"ok": false, "effect": "none",
					"error": "invalid_task_submission", "message": "Reject requires the execution's exact submitted candidate id."})
				return "", scope, false
			}
		}
		// A main task can be planned only once. A duplicate plan (for example a
		// retry after the first plan already dispatched nodes) cannot commit and
		// must not occupy the actor slot or fence the later complete. A prior
		// actor ledger is handled by the ledger path (unknown/started fences keep
		// verify/admit semantics; a verified different-intent replay is rejected
		// before a new operation is created below).
		if !ledgerPending && input.Mode == "begin" && scope.Action == "plan" && task.Kind == "main" {
			var main map[string]any
			if err := json.Unmarshal(raw, &main); err == nil {
				var nodes []any
				if rawNodes, ok := main["tasks"].([]any); ok {
					nodes = rawNodes
				}
				if task.Status != "planned" || len(nodes) > 0 || coordinationString(main, "plan_id") != "" {
					httputil.WriteJSON(w, http.StatusConflict, map[string]any{"ok": false, "effect": "none",
						"error": "invalid_task_state", "message": "Task already has a plan; do not plan again."})
					return "", scope, false
				}
			}
		}
		if input.Mode == "begin" && scope.Action == "accept" && caller.Role == authpkg.RoleTeamLeader &&
			task.Kind == "execution" && task.Status == "submitted" &&
			scope.SubmissionID != "" && scope.SubmissionID == task.SubmissionID &&
			task.ResultStatus != "" && !taskReviewCanAcceptResult(task.ResultStatus) {
			httputil.WriteJSON(w, http.StatusConflict, map[string]any{"ok": false, "effect": "none",
				"error": "invalid_task_target", "message": "This candidate requires rejection or revision. Accept requires a successful result."})
			return "", scope, false
		}
		if input.Mode == "begin" && scope.Action == "amend" {
			var amendment taskAmendRequest
			encoded, _ := json.Marshal(input.Arguments)
			_ = json.Unmarshal(encoded, &amendment)
			if task.Kind == "main" {
				if len(amendment.ReplacementNodes) == 0 {
					httputil.WriteJSON(w, http.StatusConflict, map[string]any{"ok": false, "effect": "none", "error": "invalid_task_target",
						"message": "amend requires an execution node for a spec update; supply replacementNodes to add a correction to a planned main Task"})
					return "", scope, false
				}
				plan := taskPlanRequest{Nodes: amendment.ReplacementNodes}
				if err := normalizeTaskPlan(&plan); err != nil {
					httputil.WriteJSON(w, http.StatusConflict, map[string]any{"ok": false, "effect": "none", "error": "invalid_task_target", "message": err.Error()})
					return "", scope, false
				}
				amendment.ReplacementNodes = plan.Nodes
				scope.CorrectionID = mainTaskAmendmentID(id, amendment)
			} else if task.Kind == "execution" && (task.Status == "submitted" || taskStatusIsTerminal(task.Status)) {
				httputil.WriteJSON(w, http.StatusConflict, map[string]any{"ok": false, "effect": "none", "error": "invalid_task_target",
					"message": "execution already submitted or closed; use an exact candidate review, rework, or amend the main Task with correction nodes"})
				return "", scope, false
			}
		}
		if input.Mode == "begin" && scope.Action == "rework" && (caller.Role != authpkg.RoleTeamLeader || task.Kind != "execution" || task.Status != "completed" || !isSafeTaskID(task.MainTaskID) || scope.SubmissionID == "" || scope.SubmissionID != task.SubmissionID) {
			httputil.WriteJSON(w, http.StatusConflict, map[string]any{"ok": false, "effect": "none", "error": "invalid_task_target",
				"message": "rework requires the assigned Leader and the exact accepted execution submission"})
			return "", scope, false
		}
		if scope.Action == "rework" {
			scope.ReworkID = reworkIntentID(task.MainTaskID, id, taskReworkRequest{
				SubmissionID: scope.SubmissionID, Spec: coordinationString(input.Arguments, "spec"), Note: coordinationString(input.Arguments, "note"),
			})
		}
		scope.Generation = task.Execution.Generation
		if scope.Action == "complete" || scope.Action == "get" {
			scope.CompletionRound = task.CorrectionID
		}
		actor = append(actor, "task", team, id)
		if scope.Action == "force_finish" {
			var main map[string]any
			if task.Kind != "main" || json.Unmarshal(raw, &main) != nil {
				writeError(w, 409, "force_finish requires a main task")
				return "", scope, false
			}
			if !h.ownsMainTask(w, r, main) {
				return "", scope, false
			}
			// A lost plan or completion receipt must not block forced completion. Keep
			// that ledger intact and isolate each reopened task round.
			actor = append(actor, "force_finish", task.CorrectionID)
		}
	}
	return canonicalNativeLedgerKey(actor), scope, true
}

// ops01RequiredDeliverables is the dev-only OPS-01 report-ownership/content floor
// enforced by the native complete precheck. Content semantics remain covered by
// the task rubric/audit; this guard blocks placement/empty-deliverable failures
// (e.g. a writer report outside the accepted implementation result).
var ops01RequiredDeliverables = []struct {
	Name    string
	MinSize int64
}{
	{Name: "recovery_report.md", MinSize: 200},
	{Name: "recover.py", MinSize: 100},
	{Name: "out/results.jsonl", MinSize: 50},
}

// validateOPS01Deliverables checks that an OPS-01 main task has at least one
// accepted execution result whose artifacts contain the required deliverables
// at non-trivial sizes. It returns "" when the task is not OPS-01 or the guard
// passes; otherwise it returns an actionable effect-none message. It reads the
// same child execution meta records used by the acceptedResults projection.
func (h *ProjectHandler) validateOPS01Deliverables(ctx context.Context, main map[string]any, key, team string) string {
	if !strings.HasPrefix(strings.TrimSpace(coordinationString(main, "title")), "OPS-01") {
		return ""
	}
	nodes, _ := main["tasks"].([]any)
	for _, item := range nodes {
		node, _ := item.(map[string]any)
		if coordinationString(node, "status") != "completed" {
			continue
		}
		childID := coordinationString(node, "task_id")
		if !isSafeTaskID(childID) || childID == coordinationString(main, "task_id") {
			continue
		}
		data, _, err := h.taskState.ReadTask(ctx, path.Join(path.Dir(path.Dir(key)), childID, "meta.json"))
		if err != nil {
			continue
		}
		var child map[string]any
		if json.Unmarshal(data, &child) != nil || coordinationString(child, "status") != "completed" || coordinationString(child, "task_kind") != "execution" {
			continue
		}
		var submission taskSubmission
		encoded, _ := json.Marshal(child["task_submission"])
		if json.Unmarshal(encoded, &submission) != nil || submission.ID == "" || submission.ID != coordinationString(child, "submission_id") {
			continue
		}
		var index taskFileIndex
		encoded, _ = json.Marshal(child["task_files"])
		_ = json.Unmarshal(encoded, &index)
		files := map[string]publishedTaskFile{}
		for _, artifactID := range submission.Request.Artifacts {
			file, ok := index.Artifacts[artifactID]
			if ok && file.Kind == "output" && validTaskFileName(file.Name) {
				files[file.Name] = file
			}
		}
		complete := true
		for _, required := range ops01RequiredDeliverables {
			file, found := files[required.Name]
			if !found || file.Size < required.MinSize {
				complete = false
				break
			}
		}
		if complete {
			return ""
		}
	}
	return "OPS-01 deliverables incomplete: one accepted implementation result must contain recovery_report.md (>=200 bytes), recover.py (>=100 bytes) and out/results.jsonl (>=50 bytes); place/copy them in the dev result, then retry complete. Do not force_finish."
}

// filesPutArtifact checks whether an uncertain files_put already committed its
// immutable artifact. files_put is content-addressed: if the exact name/kind/
// digest is present in Task files, the operation committed; if absent, it is
// provably unapplied and its unknown ledger slot may be reopened instead of
// fencing every later mutation (e3atk29 AT-CL-10).
func (h *ProjectHandler) filesPutArtifact(r *http.Request, taskKey string, want *canonicalFilesPutIntent) (map[string]any, bool) {
	if want == nil || want.Name == "" || want.SHA256 == "" {
		return nil, false
	}
	raw, err := h.oss.GetObject(r.Context(), taskKey)
	if err != nil {
		return nil, false
	}
	var record map[string]json.RawMessage
	if json.Unmarshal(raw, &record) != nil {
		return nil, false
	}
	var index taskFileIndex
	if json.Unmarshal(record["task_files"], &index) != nil {
		return nil, false
	}
	for _, artifact := range index.Artifacts {
		if artifact.Name == want.Name && artifact.Kind == want.Kind &&
			(artifact.SHA256 == want.SHA256 || artifact.Version == want.SHA256) {
			return map[string]any{"artifactId": artifact.ArtifactID, "name": artifact.Name, "kind": artifact.Kind,
				"version": artifact.Version, "sha256": artifact.SHA256, "size": artifact.Size}, true
		}
	}
	return nil, false
}

func (h *ProjectHandler) nativeOperationAuthority(r *http.Request, operation canonicalNativeOperation) (map[string]any, error) {
	if operation.TaskKey == "" {
		return map[string]any{"task": nil}, nil
	}
	// Read through the state backend seam (task/v1 design, the recovery cutover
	// pattern): the file backend reads the same OSS object as before; the
	// R1 backend reconstructs the document from the service row, where
	// task documents live on cutover stacks and the OSS object never
	// exists. Without the seam the fence could never verify a committed
	// effect on an R1 stack — the create receipt dead-ended at "Task
	// receipt not durably present" and the ledger stayed poisoned
	// .
	data, _, err := h.taskState.ReadTask(r.Context(), operation.TaskKey)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]any{"task": nil}, nil
	}
	var record map[string]any
	if err != nil || json.Unmarshal(data, &record) != nil {
		return nil, errors.New("Task authority unavailable")
	}
	if operation.Action == "rework" {
		mainID := coordinationString(record, "main_task_id")
		if !isSafeTaskID(mainID) {
			return nil, errors.New("main task identity unavailable")
		}
		mainKey := path.Join(path.Dir(path.Dir(operation.TaskKey)), mainID, "meta.json")
		main, _, _, _, err := h.readTaskPlan(r.Context(), mainKey, "")
		if err != nil {
			return nil, err
		}
		attempt := coordinationMap(coordinationMap(main, "task_attempts"), operation.TaskID)
		return map[string]any{"task": publicTaskResource(mainID, operation.Team, main), "reworkId": coordinationString(attempt, "rework_id")}, nil
	}
	authority := map[string]any{"task": publicTaskResource(operation.TaskID, operation.Team, record)}
	if operation.CorrectionID != "" && coordinationMap(record, "task_plan_amendments")[operation.CorrectionID] != nil {
		authority["correctionId"] = operation.CorrectionID
	}
	return authority, nil
}

func (h *ProjectHandler) NativeTaskOperation(w http.ResponseWriter, r *http.Request) {
	var input canonicalNativeRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, taskMetaCommitMaxBytes))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF || input.Arguments == nil || (input.Mode != "begin" && input.Mode != "finish" && input.Mode != "unknown" && input.Mode != "admit") {
		writeError(w, 400, "valid native operation required")
		return
	}
	if input.Mode != "admit" {
		switch coordinationString(input.Arguments, "action") {
		case "create", "plan", "begin", "submit", "accept", "reject", "complete", "cancel", "force_finish", "amend", "rework", "files_put":
		default:
			writeError(w, 400, "canonical mutation required")
			return
		}
	}
	key, scope, ok := h.nativeOperationScope(w, r, input)
	if !ok {
		return
	}
	store, ok := h.oss.(interface {
		conditionalWriter
		createIfAbsentWriter
	})
	if !ok {
		writeError(w, 503, "conditional native operation storage required")
		return
	}
	data, err := h.oss.GetObject(r.Context(), key)
	absent := errors.Is(err, os.ErrNotExist)
	if err != nil && !absent {
		writeError(w, 503, "native operation ledger unavailable")
		return
	}
	var saved canonicalNativeOperation
	if !absent && (json.Unmarshal(data, &saved) != nil || saved.ID == "") {
		writeError(w, 503, "invalid native operation ledger")
		return
	}
	intent := canonicalNativeHash([]any{input.Arguments, input.ContentFingerprints, scope.Generation})
	if scope.CompletionRound != "" && scope.Action == "complete" {
		intent = canonicalNativeHash([]any{input.Arguments, input.ContentFingerprints, scope.Generation, scope.CompletionRound})
	}
	if input.Mode == "admit" || input.Mode == "begin" {
		if !absent && saved.State != "verified" {
			authority, err := h.nativeOperationAuthority(r, saved)
			if err != nil {
				writeError(w, 503, "Task authority unavailable; keep verification fence")
				return
			}
			// The main-plan CAS stores the exact change before dispatch. Recover
			// it from that record if the native tool's response was lost.
			var planChangeReceipt map[string]any
			if saved.CorrectionID != "" && authority["correctionId"] == saved.CorrectionID {
				planChangeReceipt = map[string]any{"task": authority["task"], "effect": "committed", "correctionId": saved.CorrectionID, "dispatchStatus": "pending"}
			} else if saved.ReworkID != "" && authority["reworkId"] == saved.ReworkID {
				planChangeReceipt = map[string]any{"task": authority["task"], "reworkId": saved.ReworkID, "reworkedTaskId": saved.TaskID, "dispatchStatus": "pending"}
			}
			if planChangeReceipt != nil {
				saved.State = "verified"
				saved.Result = planChangeReceipt
				next, _ := json.Marshal(saved)
				if err := store.PutObjectIfMatchStrict(r.Context(), key, next, contentETag(data)); err != nil {
					writeError(w, 409, "native operation changed; reread the plan change receipt")
					return
				}
				if input.Mode == "admit" {
					httputil.WriteJSON(w, 200, map[string]any{"mode": "admitted", "action": saved.Action, "result": saved.Result})
				} else if saved.Intent == intent {
					httputil.WriteJSON(w, 200, map[string]any{"mode": "recovered", "operationId": saved.ID, "result": saved.Result})
				} else {
					httputil.WriteJSON(w, 200, map[string]any{"mode": "verify", "operationId": saved.ID, "authority": authority})
				}
				return
			}
			if (saved.ReworkID != "" || saved.CorrectionID != "") && input.Mode == "begin" && saved.Intent == intent {
				// Retrying the exact request is safe before its plan CAS: even a
				// concurrent original request can commit only this same round.
				httputil.WriteJSON(w, 200, map[string]any{"mode": "execute", "operationId": saved.ID})
				return
			}
			// Both completion paths check the immutable report and selected artifacts.
			if input.Mode == "begin" && saved.Intent == intent &&
				(scope.Action == "force_finish" || scope.Action == "complete" && saved.State == "unknown") {
				httputil.WriteJSON(w, 200, map[string]any{"mode": "execute", "operationId": saved.ID})
				return
			}
			// PlanTask commits the plan and every node in one conditional write
			// before dispatch. A first plan whose finish never arrived is exactly as
			// uncertain as a finished-but-unverified one, so both reopen once the
			// authoritative task proves no plan was applied.
			// A "started" plan may still be applying right now: reopening it on a
			// concurrent begin would dispatch the same plan twice. Only an explicit
			// "unknown" (finish never acknowledged) may be reopened after the
			// authoritative Task proves nothing was applied.
			retryPlan := saved.State == "unknown" && saved.Action == "plan" &&
				saved.TaskKey == scope.TaskKey && saved.TaskID == scope.TaskID &&
				authpkg.CallerFromContext(r.Context()).Role == authpkg.RoleTeamLeader &&
				(input.Mode == "admit" && scope.Action == "get" || input.Mode == "begin" && scope.Action == "plan")
			if retryPlan {
				// Task documents live in the state backend (service rows on cutover
				// stacks; the OSS object never exists there), so verify through the
				// backend seam instead of reading OSS directly.
				raw, _, rerr := h.taskState.ReadTask(r.Context(), saved.TaskKey)
				var task map[string]any
				if rerr != nil || json.Unmarshal(raw, &task) != nil {
					writeError(w, 503, "Task plan authority unavailable")
					return
				}
				nodes, valid := task["tasks"].([]any)
				retryPlan = task["task_id"] == saved.TaskID && task["task_kind"] == "main" &&
					task["status"] == "planned" && task["task_plan"] == nil &&
					(task["tasks"] == nil || valid && len(nodes) == 0)
			}
			authoritativeTask, _ := authority["task"].(taskResource)
			// files_put is content-addressed: an unknown slot can be resolved by
			// checking the authoritative task files. If the artifact is present,
			// replaying the same call returns its receipt; otherwise the slot is
			// provably unapplied and a fresh begin may proceed (e3atk29).
			reopenFilesPut := false
			if saved.Action == "files_put" && saved.FilesPut != nil && saved.State == "unknown" &&
				saved.TaskKey == scope.TaskKey && saved.TaskID == scope.TaskID {
				receipt, present := h.filesPutArtifact(r, saved.TaskKey, saved.FilesPut)
				if input.Mode == "begin" && present && saved.Intent == intent && scope.Action == "files_put" {
					saved.State, saved.Result = "verified", receipt
					encoded, _ := json.Marshal(saved)
					if err := store.PutObjectIfMatchStrict(r.Context(), key, encoded, contentETag(data)); err != nil {
						writeError(w, http.StatusServiceUnavailable, "native operation ledger unavailable")
						return
					}
					httputil.WriteJSON(w, 200, map[string]any{"mode": "recovered", "operationId": saved.ID, "result": receipt})
					return
				}
				if input.Mode == "begin" || input.Mode == "admit" {
					reopenFilesPut = true
				}
			}
			// Allow the Leader to inspect an uncertain main task. Every write
			// still goes through begin, including an independent force_finish.
			if input.Mode == "admit" && scope.Action == "get" && authoritativeTask.Kind == "main" &&
				saved.TaskKey == scope.TaskKey && authpkg.CallerFromContext(r.Context()).Role == authpkg.RoleTeamLeader {
				httputil.WriteJSON(w, 200, map[string]any{"mode": "admitted"})
				return
			}
			// A rejected file selection can be corrected before a final report
			// exists. The main task CAS still permits only one immutable report.
			retryForceFinish := input.Mode == "begin" && scope.Action == "force_finish" &&
				saved.Action == "force_finish" && saved.State == "unknown" && authoritativeTask.CompletionID == "" &&
				authoritativeTask.Status != "completed" && authoritativeTask.Status != "cancelled"
			// Legacy spec-only main amendments are rejected before mutation.
			rejectedAmend := saved.State == "unknown" && saved.Action == "amend" && saved.CorrectionID == "" &&
				saved.TaskKey == scope.TaskKey && saved.TaskID == scope.TaskID &&
				authoritativeTask.Kind == "main"
			// Older clients recorded an invalid accept as uncertain. The same
			// immutable non-success candidate proves it could not have committed.
			rejectedAccept := saved.State == "unknown" && saved.Action == "accept" &&
				saved.TaskKey == scope.TaskKey && saved.TaskID == scope.TaskID &&
				authoritativeTask.Kind == "execution" && authoritativeTask.Status == "submitted" && authoritativeTask.Review == nil &&
				saved.SubmissionID != "" && saved.SubmissionID == authoritativeTask.SubmissionID &&
				authoritativeTask.ResultStatus != "" && !taskReviewCanAcceptResult(authoritativeTask.ResultStatus) &&
				(input.Mode == "admit" && scope.Action == "get" ||
					input.Mode == "begin" && scope.Action == "reject" && scope.SubmissionID == saved.SubmissionID)
			sameGenerationSubmission := saved.Generation == scope.Generation &&
				(input.Mode == "admit" && scope.Action == "get" ||
					input.Mode == "begin" && (scope.Action == "begin" || scope.Action == "submit"))
			// A recovered Worker can report a blocker without resolving or
			// replaying an earlier tool. A submission cannot notify anyone
			// before its conditional Task record commit.
			recoveredBlocker := saved.Generation < scope.Generation && input.Mode == "begin" &&
				scope.Action == "submit" && coordinationString(input.Arguments, "status") == "BLOCKED" &&
				authoritativeTask.AssignmentID != ""
			retrySubmit := saved.State == "unknown" && saved.Action == "submit" &&
				saved.TaskKey == scope.TaskKey && saved.TaskID == scope.TaskID &&
				authoritativeTask.Kind == "execution" && authoritativeTask.Status == "in_progress" &&
				authoritativeTask.SubmissionID == "" && (sameGenerationSubmission || recoveredBlocker)
			if retrySubmit && recoveredBlocker {
				raw, err := h.oss.GetObject(r.Context(), scope.TaskKey)
				var task map[string]json.RawMessage
				if err != nil || json.Unmarshal(raw, &task) != nil {
					writeError(w, 503, "Task execution authority unavailable")
					return
				}
				execution, ok := h.ownedTaskExecution(w, r, task, true)
				if !ok {
					return
				}
				if execution.Generation != scope.Generation {
					writeError(w, 409, "task execution changed")
					return
				}
			}
			// A begin whose finish never arrived is provable from the authoritative
			// Task: status in_progress on the same Task means the begin effect
			// committed, so the worker may resume instead of replaying the CLI. A
			// status still assigned/planned proves the uncertain begin never
			// committed; reopen that ledger slot so the worker can retry after
			// recovery instead of being fenced out for the rest of the generation.
			retryBegin := false
			var beginResult map[string]any
			if (saved.State == "unknown" || saved.State == "started") && saved.Action == "begin" &&
				saved.TaskKey == scope.TaskKey && saved.TaskID == scope.TaskID &&
				(authpkg.CallerFromContext(r.Context()).Role == authpkg.RoleWorker || authpkg.CallerFromContext(r.Context()).Role == authpkg.RoleTeamLeader) {
				if task, ok := authority["task"].(taskResource); ok && task.ID == saved.TaskID {
					if task.Status == "in_progress" {
						retryBegin = true
						beginResult = map[string]any{"ok": true, "task": task}
					} else if task.Status == "assigned" || task.Status == "planned" {
						retryBegin = true
					}
				}
			}
			// A review_missing rejection happens before the review/accept effect,
			// so an uncertain accept on a still-submitted Task is provably
			// unapplied. Reopen it after the reviewer records the missing review;
			// otherwise the first review_missing 409 fenced the Leader out of every
			// later accept of the same candidate.
			retryAccept := false
			if (saved.State == "unknown" || saved.State == "started") && saved.Action == "accept" &&
				saved.TaskKey == scope.TaskKey && saved.TaskID == scope.TaskID &&
				authpkg.CallerFromContext(r.Context()).Role == authpkg.RoleTeamLeader {
				if task, ok := authority["task"].(taskResource); ok && task.ID == saved.TaskID && task.Status == "submitted" && task.ResultStatus == "" {
					retryAccept = true
				}
			}
			if retryBegin || retryAccept {
				saved.State, saved.Result = "verified", beginResult
				encoded, _ := json.Marshal(saved)
				if err := store.PutObjectIfMatchStrict(r.Context(), key, encoded, contentETag(data)); err != nil {
					writeError(w, http.StatusServiceUnavailable, "native operation ledger unavailable")
					return
				}
				// The ledger was rewritten above; bind the next conditional write to
				// the version this response just produced instead of the stale read
				// ETag that would fail the reopened operation with a 409.
				data = encoded
				if retryBegin {
					// Only a begin proven committed by the authoritative Task may be
					// answered with a receipt: the harness treats mode=recovered as
					// usable only when the result confirms the requested effect. An
					// unapplied begin reopens the slot so the incoming operation
					// executes (mode=execute) instead of returning a nil receipt.
					if beginResult != nil && input.Mode == "begin" && (scope.Action == "begin" || scope.Action == "get") {
						httputil.WriteJSON(w, 200, map[string]any{"mode": "recovered", "operationId": saved.ID, "result": beginResult})
						return
					}
					// Begin took effect, or never did: let the incoming operation start
					// a fresh slot rather than replaying a possibly side-effecting run.
					saved.Intent, saved.Result = "", nil
				} else {
					saved.Intent = ""
				}
			}
			// Symmetric to reopening a provably-unapplied slot: when the
			// authoritative Task proves the uncertain mutation already committed,
			// close the fence instead of answering mode=verify forever. The R1
			// gateway writes through the service row, so the authoritative receipt
			// is the service task view; the canonical Harness confirms that view.
			// A first plan whose CLI returned an ambiguous error may still have
			// committed. When the authoritative main Task shows a plan, close the
			// unknown plan fence for later begins (accept/complete/etc.) instead of
			// blocking the Leader forever; an actual plan replay stays verify so a
			// committed plan is never dispatched twice (e3atk32).
			planApplied := !retryBegin && !retryAccept && !retrySubmit && saved.Action == "plan" &&
				(saved.State == "unknown" || saved.State == "started") &&
				saved.TaskKey == scope.TaskKey && saved.TaskID == scope.TaskID &&
				authoritativeTask.Kind == "main" && authoritativeTask.PlanID != ""
			fenceClosed := false
			if planApplied && !(input.Mode == "begin" && scope.Action == "plan") {
				receipt := map[string]any{"task": authority["task"], "effect": "committed", "planId": authoritativeTask.PlanID, "dispatchStatus": "unknown"}
				saved.State, saved.Result = "verified", receipt
				encoded, _ := json.Marshal(saved)
				if err := store.PutObjectIfMatchStrict(r.Context(), key, encoded, contentETag(data)); err != nil {
					writeError(w, http.StatusServiceUnavailable, "native operation ledger unavailable")
					return
				}
				data = encoded
				fenceClosed = true
			}
			if !retryBegin && !retryAccept && !retrySubmit && (saved.State == "unknown" || saved.State == "started") &&
				saved.TaskKey == scope.TaskKey && saved.TaskID == scope.TaskID {
				receipt := canonicalAppliedReceipt(saved.Action, saved.SubmissionID, authoritativeTask)
				if receipt != nil && (saved.Action != "submit" || saved.Generation == scope.Generation) {
					saved.State, saved.Result = "verified", receipt
					encoded, _ := json.Marshal(saved)
					if err := store.PutObjectIfMatchStrict(r.Context(), key, encoded, contentETag(data)); err != nil {
						writeError(w, http.StatusServiceUnavailable, "native operation ledger unavailable")
						return
					}
					data = encoded
					fenceClosed = true
				}
			}
			if !retryForceFinish && !retryPlan && !rejectedAmend && !rejectedAccept && !retrySubmit && !retryAccept && !retryBegin && !fenceClosed && !reopenFilesPut {
				httputil.WriteJSON(w, 200, map[string]any{"mode": "verify", "operationId": saved.ID, "authority": authority})
				return
			}
		}
		if input.Mode == "admit" {
			// files_put is content-addressed, so an admit probe can reconcile a
			// CLI 409 without replaying: the exact artifact present proves the
			// publication committed (return its receipt); absent proves it did
			// not apply (return effect none so the agent can retry/correct instead
			// of holding an opaque canonical fence). Only when the exact name,
			// kind and digest were recorded at begin (F-G023-024).
			if saved.Action == "files_put" && saved.FilesPut != nil && saved.FilesPut.Name != "" &&
				saved.FilesPut.SHA256 != "" && saved.TaskKey != "" && saved.State != "verified" {
				if receipt, present := h.filesPutArtifact(r, saved.TaskKey, saved.FilesPut); present {
					httputil.WriteJSON(w, 200, map[string]any{"mode": "admitted", "action": "files_put", "result": receipt})
					return
				}
				httputil.WriteJSON(w, 200, map[string]any{"mode": "admitted", "action": "files_put",
					"result": map[string]any{"ok": false, "effect": "none", "error": "files_put_not_applied",
						"message": "File publication did not commit; no artifact matches the requested name/kind/content. Retry or correct the request."}})
				return
			}
			if saved.Generation != scope.Generation || (saved.Action == "complete" && saved.CompletionRound != scope.CompletionRound) {
				saved.Result = nil
			}
			httputil.WriteJSON(w, 200, map[string]any{"mode": "admitted", "result": saved.Result, "action": saved.Action, "sourceEventId": saved.SourceEventID, "submissionId": saved.SubmissionID})
			return
		}
		if !absent && saved.Intent == intent && saved.Result != nil {
			httputil.WriteJSON(w, 200, map[string]any{"mode": "recovered", "operationId": saved.ID, "result": saved.Result})
			return
		}
		// A verified files_put ledger for a different intent must not start a new
		// files_put when the execution is no longer ready for that publication
		// kind. Without this check the new intent skipped the fresh-begin
		// readiness precheck above and reached PublishTaskFile, which returned a
		// CLI 409 (e3atk47 dev files_put, F-G023-024). Same-intent retries are
		// recovered above; unknown/started fences keep their reopen semantics.
		if input.Mode == "begin" && scope.Action == "files_put" && !absent && saved.Action == "files_put" &&
			saved.State == "verified" && saved.Generation == scope.Generation && saved.Intent != intent &&
			saved.TaskKey == scope.TaskKey && saved.TaskID == scope.TaskID {
			activeInstance := ""
			if caller := authpkg.CallerFromContext(r.Context()); caller != nil && caller.Role != authpkg.RoleManager && h.coordination != nil {
				if worker, werr := h.coordination.worker(r.Context(), caller.Username); werr == nil {
					if state, _, lerr := (&service.WorkerMatrixStore{Storage: h.oss}).Load(r.Context(), worker.Spec.EffectiveWorkerName(worker.Name)); lerr == nil {
						activeInstance = state.ActiveStart.InstanceID
					}
				}
			}
			rawTask, _, rerr := h.taskState.ReadTask(r.Context(), saved.TaskKey)
			var record struct {
				Kind      string `json:"task_kind"`
				Status    string `json:"status"`
				Execution struct {
					Generation uint64 `json:"generation"`
					State      string `json:"state"`
					ProcessID  string `json:"process_id"`
					InstanceID string `json:"instance_id"`
				} `json:"execution"`
			}
			if rerr == nil && json.Unmarshal(rawTask, &record) == nil && record.Kind == "execution" &&
				(record.Status == "in_progress" || record.Status == "submitted") {
				ex := record.Execution
				headerProcess := r.Header.Get("X-AgentTeams-Process-ID")
				reporting := strings.EqualFold(coordinationString(input.Arguments, "kind"), "output")
				stateReady := ex.State == "" || ex.State == "active" || (reporting && ex.State == "needs_verification")
				processReady := ex.ProcessID == "" || headerProcess == "" || ex.ProcessID == headerProcess
				instanceReady := ex.InstanceID == "" || activeInstance == "" || ex.InstanceID == activeInstance
				generationReady := ex.Generation > 0 || (ex.State == "" && ex.ProcessID == "" && ex.InstanceID == "")
				if !stateReady || !processReady || !instanceReady || !generationReady {
					httputil.WriteJSON(w, http.StatusConflict, map[string]any{"ok": false, "effect": "none",
						"error": "invalid_task_execution", "message": "Execution is not ready for file publication (native start/state/instance mismatch); wait for begin to complete and retry."})
					return
				}
			}
		}
		// A verified plan ledger for a different intent must not start a second
		// plan once the authoritative main Task already carries a plan. Without
		// this check the new intent fell through to a fresh execute, reached the
		// CLI, and surfaced a canonical 409 (e3atk45, F-G023-022). Same-intent
		// replays are recovered above; unknown/started fences keep their verify
		// semantics so a committed plan is never dispatched twice (e3atk32).
		if input.Mode == "begin" && scope.Action == "plan" && !absent && saved.Action == "plan" &&
			saved.State == "verified" && saved.Generation == scope.Generation && saved.Intent != intent &&
			saved.TaskKey == scope.TaskKey && saved.TaskID == scope.TaskID {
			rawTask, _, rerr := h.taskState.ReadTask(r.Context(), saved.TaskKey)
			var main map[string]any
			if rerr == nil && json.Unmarshal(rawTask, &main) == nil {
				nodes, _ := main["tasks"].([]any)
				if coordinationString(main, "task_kind") == "main" &&
					(coordinationString(main, "plan_id") != "" || main["task_plan"] != nil ||
						len(nodes) > 0 || coordinationString(main, "status") != "planned") {
					httputil.WriteJSON(w, http.StatusConflict, map[string]any{"ok": false, "effect": "none",
						"error": "invalid_task_state", "message": "Task already has a plan; do not plan again."})
					return
				}
			}
		}
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			writeError(w, 503, "native operation identity unavailable")
			return
		}
		scope.ID, scope.Intent, scope.State = hex.EncodeToString(id[:]), intent, "started"
		next, _ := json.Marshal(scope)
		if absent {
			err = store.PutObjectIfNoneMatchStrict(r.Context(), key, next)
		} else {
			err = store.PutObjectIfMatchStrict(r.Context(), key, next, contentETag(data))
		}
		if err != nil {
			writeError(w, 409, "native operation changed; reread before execution")
			return
		}
		httputil.WriteJSON(w, 200, map[string]any{"mode": "execute", "operationId": scope.ID})
		return
	}
	// Verify the original acknowledgement after a restart without reusing its
	// native preparation paths. Other unknown mutations keep their replay fence.
	if input.Mode == "finish" && saved.Action == "begin" && scope.Action == "begin" {
		intent = canonicalNativeHash([]any{input.Arguments, input.ContentFingerprints, saved.Generation})
	}
	if absent || input.OperationID != saved.ID || intent != saved.Intent {
		writeError(w, 409, "native operation ownership changed")
		return
	}
	if input.Mode == "unknown" {
		// A lost finish response must not discard a receipt already durably saved.
		if saved.State != "verified" {
			saved.State = "unknown"
		}
	} else if input.Result["outcome"] == "input_changed" {
		if !h.nativeInputRefreshReceipt(w, r, saved, input, scope.sourceActor) {
			return
		}
		saved.State, saved.Result = "verified", input.Result
	} else {
		// The legacy controller receipt wraps the task envelope as result.task;
		// under the R1 cutover the CLI result is the flat service task view. The
		// same authoritative identity is read from either spelling.
		task := canonicalResultTask(input.Result)
		if input.Result == nil || input.Result["ok"] == false {
			writeError(w, 409, "verified canonical receipt required")
			return
		}
		authority, err := h.nativeOperationAuthority(r, saved)
		if err != nil {
			writeError(w, 503, "Task receipt authority unavailable")
			return
		}
		encoded, _ := json.Marshal(authority["task"])
		var actual map[string]any
		_ = json.Unmarshal(encoded, &actual)
		if actual == nil {
			writeError(w, 409, "Task receipt not durably present")
			return
		}
		if saved.Action == "files_put" {
			raw, err := h.oss.GetObject(r.Context(), saved.TaskKey)
			var record map[string]json.RawMessage
			if err != nil || json.Unmarshal(raw, &record) != nil {
				writeError(w, 503, "artifact authority unavailable")
				return
			}
			files, err := h.taskFileResources(r.Context(), saved.TaskKey, saved.TaskID, record)
			matched := false
			for _, file := range files {
				if file.ArtifactID != "" && file.ArtifactID == coordinationString(input.Result, "artifactId") && file.Version == coordinationString(input.Result, "version") {
					matched = true
				}
			}
			if err != nil || !matched {
				writeError(w, 409, "artifact receipt not durably present")
				return
			}
		} else if saved.Action == "rework" {
			mainID := coordinationString(actual, "id")
			if mainID == "" || saved.ReworkID == "" || task["id"] != mainID || input.Result["reworkedTaskId"] != saved.TaskID ||
				input.Result["reworkId"] != saved.ReworkID || authority["reworkId"] != saved.ReworkID {
				writeError(w, 409, "rework receipt not durably present")
				return
			}
		} else {
			if coordinationString(task, "id") != saved.TaskID {
				writeError(w, 409, "Task receipt identity changed")
				return
			}
			if saved.CorrectionID != "" && (input.Result["correctionId"] != saved.CorrectionID || authority["correctionId"] != saved.CorrectionID) {
				writeError(w, 409, "correction receipt not durably present")
				return
			}
			field := map[string]string{"plan": "planId", "submit": "submissionId", "complete": "completionId", "force_finish": "completionId", "begin": "assignmentId"}[saved.Action]
			if field != "" {
				receiptID, actualID := coordinationString(task, field), coordinationString(actual, field)
				if actualID == "" && (saved.Action == "complete" || saved.Action == "force_finish") && coordinationString(actual, "status") == "completed" {
					// The R1 service row carries no protocol completionId residual: a
					// completed authoritative main Task is the completion receipt, so the
					// derived canonical receipt identity is accepted here.
				} else if receiptID == "" || receiptID != actualID {
					writeError(w, 409, "canonical receipt identity changed")
					return
				}
			}
			if saved.Action == "accept" || saved.Action == "reject" {
				review := coordinationMap(input.Result, "review")
				current := coordinationMap(actual, "review")
				legacyReceipt := coordinationString(review, "id") != "" &&
					coordinationString(review, "id") == coordinationString(current, "id") &&
					coordinationString(review, "submissionId") == saved.SubmissionID
				switch {
				case legacyReceipt:
					// The durable protocol review residual is the legacy receipt.
				case canonicalServiceDecisionReceipt(saved.Action, saved.SubmissionID, review, actual):
					// The R1 gateway synthesizes review.id
					// "service-<action>:<submission>"; the authoritative decided
					// service row is the proof for that exact candidate.
				case len(review) == 0 && canonicalServiceDecisionApplied(saved.Action, saved.SubmissionID, task, actual):
					// Flat service view without the legacy envelope.
				default:
					writeError(w, 409, "candidate decision authority changed")
					return
				}
			}
			if saved.Action == "force_finish" {
				reason := strings.TrimSpace(coordinationString(input.Arguments, "reason"))
				if actual["status"] != "completed" || actual["resultStatus"] != "SUCCESS" || reason == "" ||
					actual["forceFinishReason"] != reason || task["forceFinishReason"] != reason {
					writeError(w, 409, "forced completion is not durable")
					return
				}
			}
			if saved.Action == "cancel" && coordinationString(actual, "status") != "cancelled" {
				writeError(w, 409, "cancellation is not durable")
				return
			}
			if saved.Action == "create" && coordinationString(actual, "originEventId") != saved.SourceEventID {
				writeError(w, 409, "original source authority changed")
				return
			}
		}
		saved.State, saved.Result = "verified", input.Result
	}
	next, _ := json.Marshal(saved)
	if err := store.PutObjectIfMatchStrict(r.Context(), key, next, contentETag(data)); err != nil {
		writeError(w, 409, "native operation changed; retain verification fence")
		return
	}
	httputil.WriteJSON(w, 200, map[string]any{"mode": saved.State, "operationId": saved.ID})
}

// A successful input refresh is explicit no-effect authority, not a CLI error.
// Reuse the same Matrix frontier reader as CreateTask and verify the returned
// prefix; a concurrently newer message need not invalidate the earlier receipt.
func (h *ProjectHandler) nativeInputRefreshReceipt(w http.ResponseWriter, r *http.Request, saved canonicalNativeOperation, input canonicalNativeRequest, sourceActor string) bool {
	if saved.Action != "create" || input.Result["ok"] != true || input.Result["noTaskRegistered"] != true || coordinationString(input.Result, "sourceEventId") != saved.SourceEventID {
		writeError(w, 409, "verified input refresh control result required")
		return false
	}
	if _, err := h.oss.GetObject(r.Context(), saved.TaskKey); !errors.Is(err, os.ErrNotExist) {
		writeError(w, 409, "source Task absence is not verified")
		return false
	}
	source := coordinationMap(input.Arguments, "_nativeSource")
	frontier := coordinationString(source, "frontierEventId")
	if frontier == "" {
		frontier = saved.SourceEventID
	}
	kind := taskSourceKind(authpkg.CallerFromContext(r.Context()))
	updates, status := h.coordination.taskNewerInputsFor(r.Context(), kind, sourceActor, coordinationString(source, "roomId"), coordinationString(source, "userId"), frontier)
	if status != 0 {
		writeError(w, status, "source frontier authority unavailable")
		return false
	}
	returned, ok := input.Result["inputs"].([]any)
	if !ok || len(returned) == 0 || len(returned) > len(updates) {
		writeError(w, 409, "input refresh identities changed")
		return false
	}
	expected, _ := json.Marshal(updates[:len(returned)])
	actual, _ := json.Marshal(returned)
	if !sameJSONValue(expected, actual) {
		writeError(w, 409, "input refresh source content changed")
		return false
	}
	return true
}

// canonicalResultTask normalizes one canonical Tool receipt task. The legacy
// controller receipt wraps it as result.task (camelCase taskResource); under the
// R1 cutover the CLI returns the flat service task view (snake_case). Callers
// must not depend on which backend produced the receipt.
func canonicalResultTask(result map[string]any) map[string]any {
	if task := coordinationMap(result, "task"); len(task) > 0 {
		return task
	}
	id := coordinationString(result, "id")
	if id == "" {
		return nil
	}
	first := func(keys ...string) string {
		for _, key := range keys {
			if value := coordinationString(result, key); value != "" {
				return value
			}
		}
		return ""
	}
	return map[string]any{
		"id":           id,
		"status":       coordinationString(result, "status"),
		"kind":         first("kind", "task_kind"),
		"submissionId": first("submissionId", "submission_id"),
		"completionId": first("completionId", "completion_id"),
		"mainTaskId":   first("mainTaskId", "main_task_id"),
	}
}

// canonicalServiceTaskView is the receipt the controller returns from the
// authoritative R1 task row when a canonical mutation's effect is proven
// applied. It carries only identities the row actually holds.
func canonicalServiceTaskView(task taskResource) map[string]any {
	view := map[string]any{"id": task.ID, "status": task.Status}
	for key, value := range map[string]string{
		"kind": task.Kind, "submissionId": task.SubmissionID, "mainTaskId": task.MainTaskID,
	} {
		if value != "" {
			view[key] = value
		}
	}
	return map[string]any{"ok": true, "task": view}
}

// canonicalAppliedReceipt returns a durable receipt when the authoritative Task
// proves the uncertain mutation already committed. It is the symmetric half of
// the retryBegin/retryAccept reopening: without it an applied-but-unconfirmed
// canonical call stays fenced forever and later admissions answer mode=verify
// even though the effect is visible on the Task.
func canonicalAppliedReceipt(action, submission string, task taskResource) map[string]any {
	if task.ID == "" || task.Status == "" {
		return nil
	}
	matchesCandidate := submission == "" || task.SubmissionID == submission
	switch action {
	case "submit":
		if (task.Status == "submitted" || task.Status == "completed") && task.SubmissionID != "" {
			return canonicalServiceTaskView(task)
		}
	case "accept":
		if task.Status == "completed" && task.SubmissionID != "" && matchesCandidate {
			return canonicalServiceTaskView(task)
		}
	case "reject":
		if (task.Status == "revision" || task.Status == "blocked") && task.SubmissionID != "" && matchesCandidate {
			return canonicalServiceTaskView(task)
		}
	case "complete":
		if task.Status == "completed" {
			return canonicalServiceTaskView(task)
		}
	case "cancel":
		if task.Status == "cancelled" {
			return canonicalServiceTaskView(task)
		}
	}
	return nil
}

// canonicalServiceDecisionApplied is the R1 receipt proof for accept/reject:
// the authoritative service row shows the decision on the same candidate even
// though the protocol review residual is not reconstructed there. Unknown or
// mismatched identities keep the fence (fail closed).

// canonicalServiceDecisionReceipt recognizes the controller-synthesized R1
// decision receipt. The R1 gateway replies with the legacy envelope but the
// service row carries no protocol review residual, so review.id is the
// synthesized identity "service-<action>:<submission>". Accept it only for the
// exact candidate, only with the matching decision/status, and only when the
// authoritative task view shows the decided state (candidate matching is never
// weakened).
func canonicalServiceDecisionReceipt(action, submission string, review, actual map[string]any) bool {
	if len(review) == 0 || submission == "" || (action != "accept" && action != "reject") {
		return false
	}
	if coordinationString(review, "id") != "service-"+action+":"+submission ||
		coordinationString(review, "submissionId") != submission {
		return false
	}
	accepted, _ := review["accepted"].(bool)
	if accepted != (action == "accept") {
		return false
	}
	actualSubmission := coordinationString(actual, "submissionId")
	if actualSubmission == "" {
		actualSubmission = coordinationString(actual, "submission_id")
	}
	if actualSubmission != submission {
		return false
	}
	status := coordinationString(actual, "status")
	if coordinationString(review, "status") != status {
		return false
	}
	if action == "accept" {
		return status == "completed"
	}
	return status == "revision" || status == "blocked"
}

func canonicalServiceDecisionApplied(action, submission string, receipt, actual map[string]any) bool {
	if submission == "" {
		return false
	}
	for _, view := range []map[string]any{receipt, actual} {
		candidate := coordinationString(view, "submissionId")
		if candidate == "" {
			candidate = coordinationString(view, "submission_id")
		}
		if candidate != submission {
			return false
		}
	}
	switch action {
	case "accept":
		return coordinationString(actual, "status") == "completed"
	case "reject":
		status := coordinationString(actual, "status")
		return status == "revision" || status == "blocked"
	}
	return false
}
