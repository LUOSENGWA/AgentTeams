package task

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Handler serves the task module internal API. The controller gateway
// forwards /internal/v1/tasks* here after authn, claims and audit.
type Handler struct {
	Store *Store
	Log   *slog.Logger
}

// Register mounts the task routes under /api/v1 (the controller-facing
// shape).
func (h *Handler) Register(m *http.ServeMux) { h.RegisterAt(m, "/api/v1") }

// RegisterAt mounts the task routes under prefix (the service internal face
// uses /internal/v1).
func (h *Handler) RegisterAt(m *http.ServeMux, prefix string) {
	// The controller gateway health-checks this path before proxying.
	m.HandleFunc("GET "+prefix+"/healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	m.HandleFunc("GET "+prefix+"/workflows/{uid}", h.getWorkflow)
	m.HandleFunc("POST "+prefix+"/workflows/{uid}/sync", h.syncWorkflow)
	m.HandleFunc("GET "+prefix+"/tasks", h.list)
	m.HandleFunc("GET "+prefix+"/tasks/{id}", h.get)
	m.HandleFunc("GET "+prefix+"/tasks/{id}/timeline", h.timeline)
	m.HandleFunc("GET "+prefix+"/tasks/{id}/checkpoints", h.checkpoints)
	m.HandleFunc("GET "+prefix+"/tasks/{id}/artifacts", h.artifacts)
	m.HandleFunc("POST "+prefix+"/tasks/{id}/claim", h.claim)
	for action := range actionRoutes {
		a := action
		m.HandleFunc("POST "+prefix+"/tasks/{id}/"+string(a), func(w http.ResponseWriter, r *http.Request) {
			h.transition(w, r, a)
		})
	}
}

var actionRoutes = map[Action]bool{
	ActionSubmit: true, ActionAccept: true, ActionReject: true,
	ActionCancel: true, ActionBlock: true, ActionRestore: true,
}

type taskView struct {
	ID              string    `json:"id"`
	ProjectUID      string    `json:"project_uid"`
	ExecutingTeamID string    `json:"executing_team_id,omitempty"`
	Title           string    `json:"title"`
	Description     string    `json:"description,omitempty"`
	Status          string    `json:"status"`
	Priority        int       `json:"priority"`
	AssigneeType    string    `json:"assignee_type,omitempty"`
	AssigneeID      string    `json:"assignee_id,omitempty"`
	CreatorType     string    `json:"creator_type,omitempty"`
	CreatorID       string    `json:"creator_id,omitempty"`
	BlockedReason   string    `json:"blocked_reason,omitempty"`
	SubmissionID    string    `json:"submission_id,omitempty"`
	LeaseHolderType string    `json:"lease_holder_type,omitempty"`
	LeaseHolderID   string    `json:"lease_holder_id,omitempty"`
	LeaseUntil      time.Time `json:"lease_until,omitempty"`
	Attempt         int64     `json:"attempt"`
	Version         int64     `json:"version"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

func toView(t *Task) taskView {
	v := taskView{
		ID: t.ID, ProjectUID: t.ProjectUID, ExecutingTeamID: t.ExecutingTeamID,
		Title: t.Title, Description: t.Description, Status: string(t.Status),
		Priority: t.Priority, AssigneeType: t.AssigneeType, AssigneeID: t.AssigneeID,
		CreatorType: t.CreatorType, CreatorID: t.CreatorID, BlockedReason: t.BlockedReason,
		SubmissionID: t.SubmissionID, LeaseHolderType: t.LeaseHolderType,
		LeaseHolderID: t.LeaseHolderID, Attempt: t.Attempt, Version: t.Version,
		CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt,
	}
	if !t.LeaseUntil.IsZero() {
		v.LeaseUntil = t.LeaseUntil
	}
	return v
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := h.Store.List(r.Context(), ListQuery{
		ProjectUID: r.URL.Query().Get("project_uid"),
		Status:     State(r.URL.Query().Get("status")),
		AssigneeID: r.URL.Query().Get("assignee_id"),
		Limit:      limit,
	})
	if err != nil {
		writeTaskError(w, err)
		return
	}
	out := make([]taskView, 0, len(list))
	for _, t := range list {
		out = append(out, toView(t))
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": out})
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	t, err := h.Store.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		writeTaskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toView(t))
}

func (h *Handler) timeline(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	events, err := h.Store.Timeline(r.Context(), r.PathValue("id"), limit)
	if err != nil {
		writeTaskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"events": events})
}

func (h *Handler) checkpoints(w http.ResponseWriter, r *http.Request) {
	list, err := h.Store.Checkpoints(r.Context(), r.PathValue("id"), 0)
	if err != nil {
		writeTaskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"checkpoints": list})
}

func (h *Handler) artifacts(w http.ResponseWriter, r *http.Request) {
	list, err := h.Store.Artifacts(r.Context(), r.PathValue("id"))
	if err != nil {
		writeTaskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"artifacts": list})
}

func (h *Handler) claim(w http.ResponseWriter, r *http.Request) {
	var body struct {
		HolderType string `json:"holder_type"`
		HolderID   string `json:"holder_id"`
		TTLSeconds int    `json:"ttl_seconds"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeTaskError(w, err)
		return
	}
	if body.HolderID == "" {
		writeTaskError(w, ErrMissingHolder)
		return
	}
	if body.HolderType == "" {
		body.HolderType = "worker"
	}
	ttl := time.Duration(body.TTLSeconds) * time.Second
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	or, err := parseIfMatch(r)
	if err != nil {
		writeTaskError(w, err)
		return
	}
	t, err := h.Store.Claim(r.Context(), r.PathValue("id"), body.HolderType, body.HolderID, ttl, or, actorOf(r))
	if err != nil {
		writeTaskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toView(t))
}

func (h *Handler) transition(w http.ResponseWriter, r *http.Request, action Action) {
	var body struct {
		SubmissionID string `json:"submission_id"`
		Reason       string `json:"reason"`
		ApprovalID   string `json:"approval_id"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeBody(r, &body); err != nil {
			writeTaskError(w, err)
			return
		}
	}
	or, err := parseIfMatch(r)
	if err != nil {
		writeTaskError(w, err)
		return
	}
	t, err := h.Store.Transition(r.Context(), r.PathValue("id"), action, actorOf(r), TransitionOpts{
		ExpectedVersion: or, SubmissionID: body.SubmissionID, Reason: body.Reason, ApprovalID: body.ApprovalID,
	})
	if err != nil {
		writeTaskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toView(t))
}

// ErrMissingHolder marks a claim without a holder id.
var ErrMissingHolder = errors.New("task: claim requires holder_id")

func parseIfMatch(r *http.Request) (int64, error) {
	v := strings.TrimSpace(r.Header.Get("If-Match"))
	if v == "" {
		return 0, nil
	}
	v = strings.Trim(v, `"`)
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return 0, errors.New("task: invalid If-Match")
	}
	return n, nil
}

func actorOf(r *http.Request) Actor {
	return Actor{
		Type: r.Header.Get("X-Atf-Actor-Type"), ID: r.Header.Get("X-Atf-Actor"),
		OnBehalfOfType: r.Header.Get("X-Atf-On-Behalf-Of-Type"), OnBehalfOfID: r.Header.Get("X-Atf-On-Behalf-Of"),
		RequestID: r.Header.Get("X-Request-Id"), TokenJTI: r.Header.Get("X-Atf-Token-Jti"), Client: r.UserAgent(),
	}
}

func decodeBody(r *http.Request, dst any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	if err := dec.Decode(dst); err != nil {
		return errors.New("task: invalid request body")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeTaskError(w http.ResponseWriter, err error) {
	status, code := http.StatusInternalServerError, "internal"
	switch {
	case errors.Is(err, errUnauthenticated):
		status, code = http.StatusUnauthorized, "unauthenticated"
	case errors.Is(err, ErrNotFound):
		status, code = http.StatusNotFound, "not_found"
	case errors.Is(err, ErrVersionConflict):
		status, code = http.StatusConflict, "version_conflict"
	case errors.Is(err, ErrLeaseHeld):
		status, code = http.StatusConflict, "lease_held"
	case errors.Is(err, ErrLeaseExpired):
		status, code = http.StatusConflict, "lease_expired"
	case errors.Is(err, ErrApprovalRequired):
		status, code = http.StatusConflict, "approval_required"
	case errors.Is(err, ErrMissingSubmission), errors.Is(err, ErrMissingReason), errors.Is(err, ErrMissingHolder),
		strings.Contains(err.Error(), "invalid If-Match"), strings.Contains(err.Error(), "invalid request body"):
		status, code = http.StatusBadRequest, "invalid_request"
	default:
		var te *TransitionError
		if errors.As(err, &te) {
			status, code = http.StatusConflict, "invalid_transition"
		}
	}
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": err.Error()}})
}

func (h *Handler) getWorkflow(w http.ResponseWriter, r *http.Request) {
	view, err := h.Store.GetProjectWorkflow(r.Context(), r.PathValue("uid"))
	if err != nil {
		writeTaskError(w, err)
		return
	}
	nodes := make([]map[string]any, 0, len(view.Nodes))
	for _, n := range view.Nodes {
		nodes = append(nodes, map[string]any{"node_key": n.NodeKey, "title": n.Title, "status": n.Status, "task_id": n.TaskID})
	}
	edges := make([]map[string]any, 0, len(view.Edges))
	for _, e := range view.Edges {
		edges = append(edges, map[string]any{"from": e.From, "to": e.To})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"instance_id": view.InstanceID, "status": view.Status, "nodes": nodes, "edges": edges,
	})
}

func (h *Handler) syncWorkflow(w http.ResponseWriter, r *http.Request) {
	var legacy map[string]any
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20))
	if err := dec.Decode(&legacy); err != nil {
		writeTaskError(w, errors.New("task: invalid request body"))
		return
	}
	uid := r.PathValue("uid")
	actor := actorOf(r)
	rep, err := h.Store.ImportProjectWorkflow(r.Context(), uid, legacy, actor)
	if err != nil {
		writeTaskError(w, err)
		return
	}
	out := map[string]any{
		"instance_id": rep.InstanceID, "instance_created": rep.InstanceCreated,
		"tasks": rep.Tasks, "nodes": rep.Nodes, "edges": rep.Edges, "skipped": rep.Skipped,
	}
	if r.URL.Query().Get("tasks") == "1" {
		trep, err := h.Store.ImportProjectTasks(r.Context(), uid, legacy, actor)
		if err != nil {
			writeTaskError(w, err)
			return
		}
		out["task_import"] = map[string]any{
			"tasks": trep.Tasks, "inserted": trep.Inserted, "existing": trep.Existing,
			"dependencies": trep.Dependencies, "skipped": trep.Skipped, "status_mismatch": trep.StatusMismatch,
		}
	}
	writeJSON(w, http.StatusOK, out)
}
