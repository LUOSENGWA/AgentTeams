package server

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"time"

	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/oss"
)

type mainTaskRequest struct {
	TaskID string `json:"taskId"`
	Title  string `json:"title"`
	Spec   string `json:"spec"`
}

// The Manager assigns the request before the Leader has an execution plan.
func (h *CoordinationHandler) registerHandoffTasks(ctx context.Context, e coordinationEvent) error {
	if len(e.Tasks) == 0 {
		return nil
	}
	if e.Kind != "handoff" || len(e.Tasks) > 50 {
		return errCoordinationRejected
	}
	seen := map[string]bool{}
	for _, request := range e.Tasks {
		if !coordinationSafeID.MatchString(request.TaskID) || seen[request.TaskID] || request.Title == "" || request.Spec == "" {
			return errCoordinationRejected
		}
		seen[request.TaskID] = true
	}
	for _, request := range e.Tasks {
		key := path.Join("teams", e.StorageTeam, "shared/tasks", request.TaskID, "meta.json")
		task := map[string]any{
			"task_id": request.TaskID, "task_kind": "main", "team_id": e.StorageTeam,
			"title": request.Title, "spec": request.Spec, "status": "planned", "assigned_to": e.Recipient,
			"source_room_id": coordinationString(e.SourceRoute, "target_session"), "requester": coordinationString(e.SourceRoute, "target_user"),
			"task_origin":           map[string]any{"event_id": e.OriginEventID, "room_id": coordinationString(e.SourceRoute, "target_session"), "requester": coordinationString(e.SourceRoute, "target_user"), "dispatch_agent": e.ActorName, "dispatch_agent_role": e.ActorRole, "dispatch_agent_matrix_id": e.Actor},
			"reply_route":           map[string]any{"channel": "matrix", "target_user": e.Actor, "target_session": e.RoomID},
			"requester_reply_route": e.SourceRoute, "tasks": []any{}, "handoff_id": e.ID,
			"created_at":         time.Now().UTC().Format(time.RFC3339),
			"task_notifications": map[string]taskNotificationIntent{"handoff": {Event: e, ActorRole: e.ActorRole, ActorName: e.ActorName, Team: e.Team, Status: "pending"}},
		}
		body, _ := json.Marshal(task)
		err := h.deps.OSS.PutObjectIfAbsent(ctx, key, body)
		if errors.Is(err, oss.ErrPreconditionFailed) {
			existing, readErr := h.read(ctx, key)
			if readErr != nil {
				return readErr
			}
			if existing["handoff_id"] != e.ID || existing["spec"] != request.Spec || existing["title"] != request.Title || existing["assigned_to"] != e.Recipient || existing["source_room_id"] != coordinationString(e.SourceRoute, "target_session") || existing["requester"] != coordinationString(e.SourceRoute, "target_user") {
				return oss.ErrPreconditionFailed
			}
		} else if err != nil {
			return err
		}
	}
	return nil
}
