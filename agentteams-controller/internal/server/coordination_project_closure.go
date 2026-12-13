package server

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"time"

	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/taskforge"
)

// queueExplicitProjectClosure implements the H-7 B decision: a project that
// owns a project room is an explicit user project. Once every task row of
// that project is completed, notify its leader with project_ready so the
// leader can call projectflow complete_project with the final report.
//
// Optional projects (no project room) keep the existing behaviour: a
// main-only task only gets main_task_ready, never project_ready.
func (h *CoordinationHandler) queueExplicitProjectClosure(ctx context.Context, team, projectID, leader string) error {
	if h == nil || h.deps.TaskForgeClient == nil || strings.TrimSpace(projectID) == "" || strings.TrimSpace(leader) == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cl := taskforge.Claims{
		ActorType:  taskforge.ActorSystem,
		ActorID:    "controller-project-closure",
		TeamID:     team,
		ProjectUID: projectID,
		Audience:   h.deps.TaskForgeClaimsAudience,
		IssuedAt:   time.Now().Unix(),
	}
	roomsRaw, err := h.deps.TaskForgeClient.GetProjectRooms(ctx, cl, projectID)
	if err != nil {
		return err
	}
	var rooms struct {
		Rooms []struct {
			RoomID string `json:"room_id"`
			Kind   string `json:"kind"`
		} `json:"rooms"`
	}
	if json.Unmarshal(roomsRaw, &rooms) != nil {
		return nil
	}
	projectRoom := projectRoomID(rooms.Rooms)
	if projectRoom == "" {
		return nil
	}
	tasksRaw, err := h.deps.TaskForgeClient.ListProjectTasks(ctx, cl, projectID)
	if err != nil {
		return err
	}
	var body struct {
		Tasks []struct {
			TaskID       string `json:"task_id"`
			ParentTaskID string `json:"parent_task_id"`
			Status       string `json:"status"`
		} `json:"tasks"`
	}
	if json.Unmarshal(tasksRaw, &body) != nil || len(body.Tasks) == 0 {
		return nil
	}
	nodes := make([]any, 0, len(body.Tasks))
	for _, t := range body.Tasks {
		if t.Status != "completed" {
			return nil
		}
		nodes = append(nodes, map[string]any{
			"task_id":        t.TaskID,
			"parent_task_id": t.ParentTaskID,
			"status":         t.Status,
		})
	}
	p := map[string]any{"project_id": projectID, "status": "active", "tasks": nodes}
	if !coordinationReady(p) {
		return nil
	}
	e := coordinationEvent{
		Kind:          "project_ready",
		ProjectID:     projectID,
		Team:          team,
		StorageTeam:   team,
		RecipientName: leader,
		ActorName:     leader,
		ProjectTasks:  nodes,
		ProjectRoomID: projectRoom,
	}
	if err := h.queueClosure(ctx, e, p); err != nil {
		log.Printf("H7B queue project=%s err=%v", projectID, err)
		return err
	}
	log.Printf("H7B project_ready queued project=%s room=%s tasks=%d", projectID, projectRoom, len(body.Tasks))
	return nil
}

func projectRoomID(rooms []struct {
	RoomID string `json:"room_id"`
	Kind   string `json:"kind"`
}) string {
	for _, r := range rooms {
		if r.Kind == "project" {
			return r.RoomID
		}
	}
	return ""
}
