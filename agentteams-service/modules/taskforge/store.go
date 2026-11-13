package taskforge

// Minimal R3-2 task store: create + the ordinary transition table from
// 22-TaskForge-状态机与事件流设计 §2. Role/team authorization belongs to the
// HTTP layer; the store enforces the transition graph, actor class, lease and
// optimistic version, and writes task_events in the same transaction.

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

var (
	ErrNotFound          = errors.New("taskforge: not found")
	ErrProjectInactive   = errors.New("taskforge: project is not active")
	ErrInvalidTransition = errors.New("taskforge: invalid transition")
	ErrActorNotAllowed   = errors.New("taskforge: actor not allowed for action")
	ErrVersionConflict   = errors.New("taskforge: version conflict")
	ErrLeaseRequired     = errors.New("taskforge: lease required")
	ErrLeaseExpired      = errors.New("taskforge: lease expired")
	ErrLeaseMismatch     = errors.New("taskforge: lease mismatch")
	ErrNotAssignee       = errors.New("taskforge: actor is not the assignee")
	ErrResultRequired    = errors.New("taskforge: result_ref required")
	ErrReasonRequired    = errors.New("taskforge: reason required")
	ErrAssigneeRequired  = errors.New("taskforge: assignee required")
)

// Store is the TaskForge work-DB access layer.
type Store struct {
	DB  *sql.DB
	Now func() time.Time
}

func NewStore(db *sql.DB) *Store {
	return &Store{DB: db, Now: func() time.Time { return time.Now().UTC() }}
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now().UTC()
}

type CreateTaskInput struct {
	ID              string
	ProjectUID      string
	ExecutingTeamID string
	Title           string
	Description     string
	Priority        int
	ActorType       string
	ActorID         string
	RequestID       string
}

type TransitionInput struct {
	TaskID        string
	Action        string
	ActorType     string
	ActorID       string
	ExpectVersion int64
	AssigneeType  string
	AssigneeID    string
	ResultRef     string
	Reason        string
	LeaseID       string
	LeaseTTL      time.Duration
	RequestID     string
}

type transitionRule struct {
	from   []string
	to     string
	kind   string
	actors []string
}

var transitionRules = map[string]transitionRule{
	"prepare": {from: []string{"planned"}, to: "prepared", kind: "prepared", actors: []string{"leader", "worker"}},
	"assign":  {from: []string{"planned", "prepared"}, to: "assigned", kind: "assigned", actors: []string{"human", "leader"}},
	"claim":   {from: []string{"planned", "assigned"}, to: "in_progress", kind: "claimed", actors: []string{"leader", "worker"}},
	"submit":  {from: []string{"planned", "assigned", "in_progress"}, to: "submitted", kind: "submitted", actors: []string{"worker"}},
	"accept":  {from: []string{"submitted"}, to: "completed", kind: "accepted", actors: []string{"human", "leader"}},
	"reject":  {from: []string{"submitted"}, to: "revision", kind: "rejected", actors: []string{"human", "leader"}},
	"block":   {from: []string{"submitted"}, to: "blocked", kind: "blocked", actors: []string{"human", "leader", "worker"}},
	"cancel":  {from: []string{"planned", "prepared", "assigned", "in_progress", "submitted"}, to: "cancelled", kind: "cancelled", actors: []string{"human", "leader", "worker"}},
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func newID(prefix string) (string, error) {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(buf), nil
}

// CreateTask inserts a planned task and its created event.
func (s *Store) CreateTask(ctx context.Context, in CreateTaskInput) (*Task, error) {
	if in.ProjectUID == "" || in.Title == "" {
		return nil, errors.New("taskforge: project_uid and title are required")
	}
	now := s.now()
	taskID := in.ID
	if taskID == "" {
		generated, err := newID("task-")
		if err != nil {
			return nil, err
		}
		taskID = generated
	}
	priority := in.Priority
	if priority == 0 {
		priority = 3
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("taskforge: begin: %w", err)
	}
	defer tx.Rollback()

	var projectStatus string
	err = tx.QueryRowContext(ctx, "SELECT status FROM projects WHERE project_uid = ? FOR UPDATE", in.ProjectUID).Scan(&projectStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("taskforge: lock project: %w", err)
	}
	if projectStatus != "active" {
		return nil, ErrProjectInactive
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO tasks (id, project_uid, executing_team_id, title, description, status, priority, creator_type, creator_id, version, created_at, updated_at) "+
			"VALUES (?, ?, NULLIF(?, ''), ?, ?, 'planned', ?, NULLIF(?, ''), NULLIF(?, ''), 1, ?, ?)",
		taskID, in.ProjectUID, in.ExecutingTeamID, in.Title, in.Description, priority, in.ActorType, in.ActorID, now, now); err != nil {
		return nil, fmt.Errorf("taskforge: insert task: %w", err)
	}
	if err := appendEvent(ctx, tx, taskID, in.ProjectUID, in.ExecutingTeamID, 1, "created", "", "planned", in.ActorType, in.ActorID, nil, now); err != nil {
		return nil, err
	}
	if err := appendOutbox(ctx, tx, taskID, in.ProjectUID, in.ExecutingTeamID, "created", "planned", in.ActorType, in.ActorID, now); err != nil {
		return nil, err
	}
	if err := appendAudit(ctx, tx, in.RequestID, "task.create", taskID, in.ProjectUID, in.ExecutingTeamID,
		in.ActorType, in.ActorID, 1, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("taskforge: commit: %w", err)
	}
	return s.GetTask(ctx, taskID)
}

// Task is the subset the store returns.
type Task struct {
	ID              string     `json:"id"`
	ProjectUID      string     `json:"project_uid"`
	ExecutingTeamID string     `json:"executing_team_id,omitempty"`
	Title           string     `json:"title"`
	Description     string     `json:"description,omitempty"`
	Status          string     `json:"status"`
	Priority        int        `json:"priority"`
	AssigneeType    string     `json:"assignee_type,omitempty"`
	AssigneeID      string     `json:"assignee_id,omitempty"`
	ResultRef       string     `json:"result_ref,omitempty"`
	DecisionStatus  string     `json:"decision_status,omitempty"`
	BlockedReason   string     `json:"blocked_reason,omitempty"`
	LeaseID         string     `json:"lease_id,omitempty"`
	LeaseHolderType string     `json:"lease_holder_type,omitempty"`
	LeaseHolderID   string     `json:"lease_holder_id,omitempty"`
	LeaseUntil      *time.Time `json:"lease_until,omitempty"`
	Attempt         int64      `json:"attempt"`
	Version         int64      `json:"version"`
	RetryOfTaskID   string     `json:"retry_of_task_id,omitempty"`
}

const taskSelect = `SELECT id, project_uid, COALESCE(executing_team_id,''), title, COALESCE(description,''), status, priority,
       COALESCE(assignee_type,''), COALESCE(assignee_id,''), COALESCE(result_ref,''), COALESCE(decision_status,''), COALESCE(blocked_reason,''),
       COALESCE(lease_id,''), COALESCE(lease_holder_type,''), COALESCE(lease_holder_id,''), lease_until, attempt, version,
       COALESCE(retry_of_task_id,'')
FROM tasks WHERE id = ?`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanTask(row rowScanner) (*Task, error) {
	t := &Task{}
	var leaseUntil sql.NullTime
	err := row.Scan(&t.ID, &t.ProjectUID, &t.ExecutingTeamID, &t.Title, &t.Description, &t.Status, &t.Priority,
		&t.AssigneeType, &t.AssigneeID, &t.ResultRef, &t.DecisionStatus, &t.BlockedReason,
		&t.LeaseID, &t.LeaseHolderType, &t.LeaseHolderID, &leaseUntil, &t.Attempt, &t.Version, &t.RetryOfTaskID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if leaseUntil.Valid {
		value := leaseUntil.Time
		t.LeaseUntil = &value
	}
	return t, nil
}

func (s *Store) GetTask(ctx context.Context, taskID string) (*Task, error) {
	t, err := scanTask(s.DB.QueryRowContext(ctx, taskSelect, taskID))
	if err != nil {
		return nil, fmt.Errorf("taskforge: get task %q: %w", taskID, err)
	}
	return t, nil
}

// ListTasks returns tasks newest-updated first, optionally filtered by project
// and status. limit defaults to 100 and is capped at 500.
func (s *Store) ListTasks(ctx context.Context, projectUID, status string, limit int) ([]*Task, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	query := `SELECT id, project_uid, COALESCE(executing_team_id,''), title, COALESCE(description,''), status, priority,
       COALESCE(assignee_type,''), COALESCE(assignee_id,''), COALESCE(result_ref,''), COALESCE(decision_status,''), COALESCE(blocked_reason,''),
       COALESCE(lease_id,''), COALESCE(lease_holder_type,''), COALESCE(lease_holder_id,''), lease_until, attempt, version,
       COALESCE(retry_of_task_id,'')
FROM tasks WHERE 1=1`
	args := []any{}
	if projectUID != "" {
		query += " AND project_uid = ?"
		args = append(args, projectUID)
	}
	if status != "" {
		query += " AND status = ?"
		args = append(args, status)
	}
	query += " ORDER BY updated_at DESC, id ASC LIMIT ?"
	args = append(args, limit)
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("taskforge: list tasks: %w", err)
	}
	defer rows.Close()
	var out []*Task
	for rows.Next() {
		task, err := scanTask(rows)
		if err != nil {
			return nil, fmt.Errorf("taskforge: scan task: %w", err)
		}
		out = append(out, task)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("taskforge: list tasks: %w", err)
	}
	return out, nil
}

// TaskEvent is one row of task_events.
type TaskEvent struct {
	EventID    string
	Seq        int64
	Kind       string
	FromStatus string
	ToStatus   string
	ActorType  string
	ActorID    string
	Payload    json.RawMessage
	CreatedAt  time.Time
}

// ListTaskEvents returns events in seq order after the given seq.
func (s *Store) ListTaskEvents(ctx context.Context, taskID string, afterSeq int64, limit int) ([]TaskEvent, error) {
	if limit <= 0 {
		limit = 200
	}
	if limit > 500 {
		limit = 500
	}
	rows, err := s.DB.QueryContext(ctx, `
SELECT event_id, seq, kind, COALESCE(from_status,''), COALESCE(to_status,''), COALESCE(actor_type,''), COALESCE(actor_id,''), payload_json, created_at
FROM task_events WHERE task_id = ? AND seq > ? ORDER BY seq ASC LIMIT ?`, taskID, afterSeq, limit)
	if err != nil {
		return nil, fmt.Errorf("taskforge: list events: %w", err)
	}
	defer rows.Close()
	var out []TaskEvent
	for rows.Next() {
		var event TaskEvent
		var payload []byte
		if err := rows.Scan(&event.EventID, &event.Seq, &event.Kind, &event.FromStatus, &event.ToStatus,
			&event.ActorType, &event.ActorID, &payload, &event.CreatedAt); err != nil {
			return nil, fmt.Errorf("taskforge: scan event: %w", err)
		}
		event.Payload = payload
		out = append(out, event)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("taskforge: list events: %w", err)
	}
	return out, nil
}

// Transition applies one action atomically: status/version update, optional
// lease/result/assignee fields, and one task_events row (new per-task seq).
func (s *Store) Transition(ctx context.Context, in TransitionInput) (*Task, error) {
	rule, ok := transitionRules[in.Action]
	if !ok {
		return nil, ErrInvalidTransition
	}
	if !contains(rule.actors, in.ActorType) {
		return nil, ErrActorNotAllowed
	}
	now := s.now()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("taskforge: begin: %w", err)
	}
	defer tx.Rollback()

	var (
		status, projectUID, teamID, assigneeType, assigneeID string
		leaseID, leaseHolderType, leaseHolderID              string
		version                                              int64
		leaseUntil                                           sql.NullTime
	)
	err = tx.QueryRowContext(ctx,
		`SELECT status, version, project_uid, COALESCE(executing_team_id,''), COALESCE(assignee_type,''), COALESCE(assignee_id,''),
		        COALESCE(lease_id,''), COALESCE(lease_holder_type,''), COALESCE(lease_holder_id,''), lease_until
		 FROM tasks WHERE id = ? FOR UPDATE`, in.TaskID).
		Scan(&status, &version, &projectUID, &teamID, &assigneeType, &assigneeID, &leaseID, &leaseHolderType, &leaseHolderID, &leaseUntil)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("taskforge: lock task: %w", err)
	}
	if !contains(rule.from, status) {
		return nil, fmt.Errorf("%w: %s -> %s (%s)", ErrInvalidTransition, status, rule.to, in.Action)
	}
	if in.ExpectVersion > 0 && in.ExpectVersion != version {
		return nil, ErrVersionConflict
	}

	updates := []string{"status = ?", "version = version + 1", "updated_at = ?"}
	args := []any{rule.to, now}
	switch in.Action {
	case "assign":
		if in.AssigneeID == "" {
			return nil, ErrAssigneeRequired
		}
		updates = append(updates, "assignee_type = NULLIF(?, '')", "assignee_id = NULLIF(?, '')")
		args = append(args, in.AssigneeType, in.AssigneeID)
		assigneeType, assigneeID = in.AssigneeType, in.AssigneeID
	case "claim":
		if status == "assigned" && assigneeID != "" && in.ActorID != assigneeID {
			return nil, ErrNotAssignee
		}
		holder := in.ActorID
		if holder == "" {
			holder = in.AssigneeID
		}
		newLease, err := newID("lease-")
		if err != nil {
			return nil, err
		}
		ttl := in.LeaseTTL
		if ttl <= 0 {
			ttl = 5 * time.Minute
		}
		until := now.Add(ttl)
		updates = append(updates,
			"lease_id = ?", "lease_holder_type = NULLIF(?, '')", "lease_holder_id = NULLIF(?, '')",
			"lease_until = ?", "attempt = attempt + 1")
		args = append(args, newLease, in.ActorType, holder, until)
		leaseID, leaseHolderType, leaseHolderID = newLease, in.ActorType, holder
		leaseUntil = sql.NullTime{Time: until, Valid: true}
	case "submit":
		if in.ResultRef == "" {
			return nil, ErrResultRequired
		}
		if leaseID == "" {
			return nil, ErrLeaseRequired
		}
		if in.LeaseID != "" && in.LeaseID != leaseID {
			return nil, ErrLeaseMismatch
		}
		if in.ActorID != "" && leaseHolderID != "" && in.ActorID != leaseHolderID {
			return nil, ErrLeaseMismatch
		}
		if leaseUntil.Valid && now.After(leaseUntil.Time) {
			return nil, ErrLeaseExpired
		}
		updates = append(updates, "result_ref = ?", "lease_id = NULL", "lease_holder_type = NULL",
			"lease_holder_id = NULL", "lease_until = NULL")
		args = append(args, in.ResultRef)
		leaseID, leaseHolderType, leaseHolderID = "", "", ""
		leaseUntil = sql.NullTime{}
	case "reject", "block":
		if in.Reason == "" {
			return nil, ErrReasonRequired
		}
		updates = append(updates, "blocked_reason = ?", "decision_status = ?")
		args = append(args, in.Reason, in.Action+"ed")
		updates = append(updates, "lease_id = NULL", "lease_holder_type = NULL", "lease_holder_id = NULL", "lease_until = NULL")
		leaseID, leaseHolderType, leaseHolderID = "", "", ""
		leaseUntil = sql.NullTime{}
	case "accept", "cancel":
		updates = append(updates, "lease_id = NULL", "lease_holder_type = NULL", "lease_holder_id = NULL", "lease_until = NULL")
		leaseID, leaseHolderType, leaseHolderID = "", "", ""
		leaseUntil = sql.NullTime{}
		if in.Action == "accept" {
			updates = append(updates, "decision_status = 'accepted'")
		} else if in.Reason != "" {
			updates = append(updates, "blocked_reason = ?")
			args = append(args, in.Reason)
		}
	}
	args = append(args, in.TaskID, version)
	res, err := tx.ExecContext(ctx, "UPDATE tasks SET "+joinUpdates(updates)+" WHERE id = ? AND version = ?", args...)
	if err != nil {
		return nil, fmt.Errorf("taskforge: update task: %w", err)
	}
	if affected, _ := res.RowsAffected(); affected != 1 {
		return nil, ErrVersionConflict
	}

	seq, err := nextSeq(ctx, tx, in.TaskID)
	if err != nil {
		return nil, err
	}
	payload := map[string]any{"action": in.Action}
	if in.Reason != "" {
		payload["reason"] = in.Reason
	}
	if in.ResultRef != "" {
		payload["result_ref"] = in.ResultRef
	}
	if in.LeaseID != "" || leaseID != "" {
		payload["lease_id"] = leaseID
	}
	if in.AssigneeID != "" {
		payload["assignee_id"] = in.AssigneeID
	}
	if err := appendEvent(ctx, tx, in.TaskID, projectUID, teamID, seq, rule.kind, status, rule.to, in.ActorType, in.ActorID, payload, now); err != nil {
		return nil, err
	}
	if err := appendOutbox(ctx, tx, in.TaskID, projectUID, teamID, rule.kind, rule.to, in.ActorType, in.ActorID, now); err != nil {
		return nil, err
	}
	if err := appendAudit(ctx, tx, in.RequestID, "task."+in.Action, in.TaskID, projectUID, teamID,
		in.ActorType, in.ActorID, version+1, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("taskforge: commit: %w", err)
	}
	return s.GetTask(ctx, in.TaskID)
}

func joinUpdates(updates []string) string {
	out := ""
	for i, update := range updates {
		if i > 0 {
			out += ", "
		}
		out += update
	}
	return out
}

func nextSeq(ctx context.Context, tx *sql.Tx, taskID string) (int64, error) {
	var seq int64
	if err := tx.QueryRowContext(ctx,
		"SELECT COALESCE(MAX(seq), 0) + 1 FROM task_events WHERE task_id = ?", taskID).Scan(&seq); err != nil {
		return 0, fmt.Errorf("taskforge: next event seq: %w", err)
	}
	return seq, nil
}

// shouldNotify mirrors 22 号 §4.3: only key task-card transitions go to the
// outbox; prepared/claimed stay internal task_events.
func shouldNotify(kind string) bool {
	switch kind {
	case "created", "assigned", "submitted", "accepted", "rejected", "cancelled", "blocked", "restored", "retried":
		return true
	default:
		return false
	}
}

func appendOutbox(ctx context.Context, tx *sql.Tx, taskID, projectUID, teamID, kind, to, actorType, actorID string, now time.Time) error {
	if !shouldNotify(kind) {
		return nil
	}
	eventID, err := newID("obx-")
	if err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]any{
		"kind": kind, "task_id": taskID, "project_uid": projectUID,
		"team_uid": teamID, "to_status": to, "actor_type": actorType, "actor_id": actorID,
	})
	if err != nil {
		return fmt.Errorf("taskforge: encode outbox: %w", err)
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO outbox (event_id, scope, team_uid, project_uid, task_id, event_type, destination, payload_json, status, attempts, created_at, updated_at) "+
			"VALUES (?, 'task', NULLIF(?, ''), NULLIF(?, ''), ?, ?, 'matrix_room', ?, 'pending', 0, ?, ?)",
		eventID, teamID, projectUID, taskID, kind, payload, now, now); err != nil {
		return fmt.Errorf("taskforge: append outbox: %w", err)
	}
	return nil
}

func appendAudit(ctx context.Context, tx *sql.Tx, requestID, action, taskID, projectUID, teamID, actorType, actorID string, version int64, now time.Time) error {
	if requestID == "" {
		generated, err := newID("req-")
		if err != nil {
			return err
		}
		requestID = generated
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO audit_events (request_id, actor_type, actor_id, team_uid, project_uid, task_id, action, resource_version, decision, source, created_at) "+
			"VALUES (?, ?, ?, NULLIF(?, ''), NULLIF(?, ''), ?, ?, ?, 'allow', 'taskforge', ?)",
		requestID, actorType, actorID, teamID, projectUID, taskID, action, version, now); err != nil {
		return fmt.Errorf("taskforge: append audit: %w", err)
	}
	return nil
}

func appendEvent(ctx context.Context, tx *sql.Tx, taskID, projectUID, teamID string, seq int64, kind, from, to, actorType, actorID string, payload map[string]any, now time.Time) error {
	eventID, err := newID("evt-")
	if err != nil {
		return err
	}
	var payloadJSON []byte
	if payload != nil {
		payloadJSON, err = json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("taskforge: encode event: %w", err)
		}
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO task_events (event_id, seq, task_id, team_uid, project_uid, kind, from_status, to_status, actor_type, actor_id, payload_json, source, created_at) "+
			"VALUES (?, ?, ?, NULLIF(?, ''), NULLIF(?, ''), ?, NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''), ?, 'live', ?)",
		eventID, seq, taskID, teamID, projectUID, kind, from, to, actorType, actorID, payloadJSON, now); err != nil {
		return fmt.Errorf("taskforge: append event: %w", err)
	}
	return nil
}
