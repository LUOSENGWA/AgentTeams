package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	authpkg "github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/auth"
)

// Matrix/Tuwunel rejects PDUs above 65,535 bytes. Leave headroom for the
// Matrix event envelope, signatures and progress_only metadata.
const (
	matrixPDULimitBytes           = 65535
	matrixNotificationBudgetBytes = 60000
)

// matrixSendError preserves the HTTP-level cause that used to be collapsed
// into a generic "notification unavailable" error (F-044c).
type matrixSendError struct {
	StatusCode int
	ErrCode    string
	ErrorText  string
	Body       string
	PDUBytes   int
}

func (e *matrixSendError) Error() string {
	status := e.StatusCode
	if status == 0 {
		status = -1
	}
	text := strings.TrimSpace(e.ErrorText)
	if text == "" {
		text = strings.TrimSpace(e.Body)
	}
	if len(text) > 240 {
		text = text[:240] + "..."
	}
	return fmt.Sprintf("matrix send failed status=%d errcode=%s pdu_bytes=%d: %s", status, e.ErrCode, e.PDUBytes, text)
}

func matrixContentBytes(content map[string]any) int {
	b, err := json.Marshal(content)
	if err != nil {
		return 0
	}
	return len(b)
}

// matrixChannelMeta carries only the fields the runtime verifies before it
// fetches the full coordination receipt from GET /api/v1/coordination/events/{id}.
// Full task specs and model-visible text remain in the receipt (control), so
// the Matrix notification stays small regardless of task size (F-044a).
func matrixChannelMeta(e coordinationEvent) map[string]any {
	original := e.RequesterRoute
	if e.Kind == "handoff" {
		original = e.SourceRoute
	}
	meta := map[string]any{
		"room_id": e.RoomID, "sender_id": e.Actor, "agent_matrix_user_id": e.Recipient,
		"event_id": e.ID, "api_projection": true,
		"task_id": e.TaskID, "main_task_id": e.MainTaskID, "project_id": e.ProjectID,
		"teamharness_requester_route": original,
		"teamharness_coordination": map[string]any{
			"id": e.ID, "kind": e.Kind, "task_id": e.TaskID, "main_task_id": e.MainTaskID,
			"project_id": e.ProjectID, "delivery_id": e.DeliveryID, "submission_id": e.SubmissionID,
			"plan_type": e.PlanType, "dispatch_mode": e.DispatchMode,
		},
	}
	if e.Kind == "handoff" {
		meta["teamharness_coordinator_route"] = map[string]any{"channel": "matrix", "target_user": e.Actor, "target_session": e.RoomID}
	}
	if e.Kind == "assistant_digest" {
		meta["assistant_team"] = coordinationString(e.SourceRoute, "team")
		meta["assistant_manager"] = coordinationString(e.SourceRoute, "manager")
		meta["assistant_user"] = coordinationString(e.SourceRoute, "user")
		meta["assistant_request_id"] = e.OriginEventID
	}
	return meta
}

func matrixCoordinationPayload(e coordinationEvent) map[string]any {
	meta := matrixChannelMeta(e)
	original := e.RequesterRoute
	if e.Kind == "handoff" {
		original = e.SourceRoute
	}
	user := coordinationString(original, "target_user")
	if user == "" {
		user = e.Actor
	}
	return map[string]any{
		"user_id":         user,
		"session_id":      coordinationSession(e),
		"channel_meta":    meta,
		"request_context": map[string]any{"teamharness_coordination": meta},
	}
}

func compactMatrixNotification(e coordinationEvent) map[string]any {
	payload := matrixCoordinationPayload(e)
	payload["text"] = "Notification payload omitted from the Matrix message for PDU safety. Full coordination payload is available from GET /api/v1/coordination/events/" + e.ID + "."
	body := e.Recipient + " 协作事件 " + e.ID + " 的任务内容已通过 controller receipt 提供，请在任务房间读取后继续。"
	if e.TaskID != "" || e.MainTaskID != "" {
		task := e.TaskID
		if task == "" {
			task = e.MainTaskID
		}
		body = e.Recipient + " 协作事件 " + e.ID + "（taskId: " + task + "）的任务内容已通过 controller receipt 提供，请在任务房间读取后继续。"
	}
	return map[string]any{
		"msgtype":                     "m.text",
		"body":                        body,
		"m.mentions":                  map[string]any{"user_ids": []string{e.Recipient}},
		"org.agentteams.coordination": payload,
	}
}

// fitMatrixNotification guarantees the serialized Matrix content stays under
// the safe budget; when it does not, the payload is reduced to the compact
// receipt pointer (the runtime fetches the full payload from the controller).
func fitMatrixNotification(e coordinationEvent, content map[string]any) map[string]any {
	if matrixContentBytes(content) <= matrixNotificationBudgetBytes {
		return content
	}
	return compactMatrixNotification(e)
}

func matrixSendFailurePermanent(err error) bool {
	me, ok := err.(*matrixSendError)
	if !ok {
		return false
	}
	switch me.StatusCode {
	case http.StatusRequestEntityTooLarge, http.StatusUnauthorized, http.StatusForbidden, http.StatusBadRequest, http.StatusNotFound:
		return true
	}
	if me.ErrCode == "M_TOO_LARGE" || me.ErrCode == "M_UNKNOWN_TOKEN" || me.ErrCode == "M_USER_DEACTIVATED" || me.ErrCode == "M_FORBIDDEN" {
		return true
	}
	return false
}

// matrixAuthRefreshable reports whether a manager token should be refreshed
// once before the failure is treated as permanent.
func matrixAuthRefreshable(err error, role string) bool {
	me, ok := err.(*matrixSendError)
	if !ok || role != authpkg.RoleManager {
		return false
	}
	return me.StatusCode == http.StatusUnauthorized || me.StatusCode == http.StatusForbidden || me.ErrCode == "M_UNKNOWN_TOKEN" || me.ErrCode == "M_USER_DEACTIVATED"
}
