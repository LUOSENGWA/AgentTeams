package taskforge

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Checkpoint is one task-state snapshot.
type Checkpoint struct {
	ID        string          `json:"checkpoint_id"`
	TaskID    string          `json:"task_id"`
	Seq       int64           `json:"seq"`
	Kind      string          `json:"kind"`
	Name      string          `json:"name,omitempty"`
	State     json.RawMessage `json:"state"`
	StateHash string          `json:"state_hash"`
	RestoreOf string          `json:"restore_of_checkpoint_id,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
}

type checkpointState struct {
	Title          string `json:"title"`
	Description    string `json:"description,omitempty"`
	Status         string `json:"status"`
	Priority       int    `json:"priority"`
	AssigneeType   string `json:"assignee_type,omitempty"`
	AssigneeID     string `json:"assignee_id,omitempty"`
	ResultRef      string `json:"result_ref,omitempty"`
	DecisionStatus string `json:"decision_status,omitempty"`
	BlockedReason  string `json:"blocked_reason,omitempty"`
}

func stateFromTask(task *Task) ([]byte, string, error) {
	state := checkpointState{
		Title: task.Title, Description: task.Description, Status: task.Status,
		Priority: task.Priority, AssigneeType: task.AssigneeType, AssigneeID: task.AssigneeID,
		ResultRef: task.ResultRef, DecisionStatus: task.DecisionStatus, BlockedReason: task.BlockedReason,
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:]), nil
}

func taskState(ctx context.Context, tx *sql.Tx, taskID string) (*Task, error) {
	row := tx.QueryRowContext(ctx, `
SELECT id, project_uid, COALESCE(executing_team_id,''), title, COALESCE(description,''), status, priority,
       COALESCE(assignee_type,''), COALESCE(assignee_id,''), COALESCE(result_ref,''), COALESCE(decision_status,''),
       COALESCE(blocked_reason,''), COALESCE(lease_id,''), COALESCE(lease_holder_type,''), COALESCE(lease_holder_id,''),
       lease_until, attempt, version, COALESCE(retry_of_task_id,'')
FROM tasks WHERE id = ? FOR UPDATE`, taskID)
	return scanTask(row)
}

// CreateCheckpoint snapshots the task's business fields. Manual callers pass
// kind="manual"; future auto hooks pass "auto".
func (s *Store) CreateCheckpoint(ctx context.Context, taskID, kind, name, actorType, actorID, requestID string) (*Checkpoint, error) {
	if kind == "" {
		kind = "manual"
	}
	if kind != "manual" && kind != "auto" {
		return nil, fmt.Errorf("%w: checkpoint kind must be manual or auto", ErrInvalidRequest)
	}
	now := s.now()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("taskforge: begin: %w", err)
	}
	defer tx.Rollback()
	task, err := taskState(ctx, tx, taskID)
	if err != nil {
		return nil, err
	}
	checkpoint, err := createCheckpointTx(ctx, tx, task, kind, name, "", actorType, actorID, now)
	if err != nil {
		return nil, err
	}
	seq, err := nextSeq(ctx, tx, taskID)
	if err != nil {
		return nil, err
	}
	payload := map[string]any{"checkpoint_id": checkpoint.ID, "kind": kind}
	if err := appendEvent(ctx, tx, taskID, task.ProjectUID, task.ExecutingTeamID, seq, "checkpoint_created", task.Status, task.Status, actorType, actorID, payload, now); err != nil {
		return nil, err
	}
	if err := appendAudit(ctx, tx, requestID, "task.checkpoint.create", taskID, task.ProjectUID, task.ExecutingTeamID, actorType, actorID, task.Version, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("taskforge: commit: %w", err)
	}
	return checkpoint, nil
}

func createCheckpointTx(ctx context.Context, tx *sql.Tx, task *Task, kind, name, restoreOf, actorType, actorID string, now time.Time) (*Checkpoint, error) {
	raw, hash, err := stateFromTask(task)
	if err != nil {
		return nil, fmt.Errorf("taskforge: encode checkpoint state: %w", err)
	}
	var seq int64
	if err := tx.QueryRowContext(ctx,
		"SELECT COALESCE(MAX(seq),0)+1 FROM task_checkpoints WHERE task_id = ?", task.ID).Scan(&seq); err != nil {
		return nil, fmt.Errorf("taskforge: checkpoint seq: %w", err)
	}
	id, err := newID("ckpt-")
	if err != nil {
		return nil, err
	}
	checkpoint := &Checkpoint{ID: id, TaskID: task.ID, Seq: seq, Kind: kind, Name: name, State: raw, StateHash: hash, RestoreOf: restoreOf, CreatedAt: now}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO task_checkpoints (checkpoint_id, team_uid, project_uid, task_id, seq, kind, name, state_json, state_hash,
                              parent_checkpoint_id, restore_of_checkpoint_id, created_by_type, created_by_id, pinned, created_at)
VALUES (?, NULLIF(?, ''), NULLIF(?, ''), ?, ?, ?, NULLIF(?, ''), ?, ?, NULL, NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''), 0, ?)`,
		checkpoint.ID, task.ExecutingTeamID, task.ProjectUID, task.ID, checkpoint.Seq, kind, name,
		raw, hash, restoreOf, actorType, actorID, now); err != nil {
		return nil, fmt.Errorf("taskforge: insert checkpoint: %w", err)
	}
	return checkpoint, nil
}

// GetCheckpoint reads one checkpoint, optionally verifying the task id.
func (s *Store) GetCheckpoint(ctx context.Context, checkpointID string) (*Checkpoint, error) {
	checkpoint := &Checkpoint{}
	err := s.DB.QueryRowContext(ctx, `
SELECT checkpoint_id, task_id, seq, kind, COALESCE(name,''), state_json, state_hash,
       COALESCE(restore_of_checkpoint_id,''), created_at
FROM task_checkpoints WHERE checkpoint_id = ?`, checkpointID).
		Scan(&checkpoint.ID, &checkpoint.TaskID, &checkpoint.Seq, &checkpoint.Kind, &checkpoint.Name,
			&checkpoint.State, &checkpoint.StateHash, &checkpoint.RestoreOf, &checkpoint.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("taskforge: get checkpoint: %w", err)
	}
	return checkpoint, nil
}

func (s *Store) ListCheckpoints(ctx context.Context, taskID string, limit int) ([]*Checkpoint, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	rows, err := s.DB.QueryContext(ctx, `
SELECT checkpoint_id, task_id, seq, kind, COALESCE(name,''), state_json, state_hash,
       COALESCE(restore_of_checkpoint_id,''), created_at
FROM task_checkpoints WHERE task_id = ? ORDER BY seq DESC LIMIT ?`, taskID, limit)
	if err != nil {
		return nil, fmt.Errorf("taskforge: list checkpoints: %w", err)
	}
	defer rows.Close()
	var out []*Checkpoint
	for rows.Next() {
		checkpoint := &Checkpoint{}
		if err := rows.Scan(&checkpoint.ID, &checkpoint.TaskID, &checkpoint.Seq, &checkpoint.Kind,
			&checkpoint.Name, &checkpoint.State, &checkpoint.StateHash, &checkpoint.RestoreOf, &checkpoint.CreatedAt); err != nil {
			return nil, fmt.Errorf("taskforge: scan checkpoint: %w", err)
		}
		out = append(out, checkpoint)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("taskforge: list checkpoints: %w", err)
	}
	return out, nil
}

// RestoreResult is returned by RestoreCheckpoint; DryRun never writes.
type RestoreResult struct {
	DryRun               bool   `json:"dry_run"`
	Changed              bool   `json:"changed"`
	Current              *Task  `json:"current,omitempty"`
	Target               *Task  `json:"target,omitempty"`
	PreRestoreCheckpoint string `json:"pre_restore_checkpoint_id,omitempty"`
}

// RestoreCheckpoint restores the business fields of a checkpoint. The lease is
// always cleared, version increments, and a pre_restore snapshot is kept.
func (s *Store) RestoreCheckpoint(ctx context.Context, taskID, checkpointID string, dryRun bool, actorType, actorID, requestID string) (*RestoreResult, error) {
	source, err := s.GetCheckpoint(ctx, checkpointID)
	if err != nil {
		return nil, err
	}
	if source.TaskID != taskID {
		return nil, fmt.Errorf("%w: checkpoint belongs to another task", ErrInvalidRequest)
	}
	var target checkpointState
	if err := json.Unmarshal(source.State, &target); err != nil {
		return nil, fmt.Errorf("taskforge: decode checkpoint state: %w", err)
	}
	now := s.now()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("taskforge: begin: %w", err)
	}
	defer tx.Rollback()
	current, err := taskState(ctx, tx, taskID)
	if err != nil {
		return nil, err
	}
	changed := current.Status != target.Status || current.Title != target.Title ||
		current.Description != target.Description || current.Priority != target.Priority ||
		current.AssigneeType != target.AssigneeType || current.AssigneeID != target.AssigneeID ||
		current.ResultRef != target.ResultRef || current.DecisionStatus != target.DecisionStatus ||
		current.BlockedReason != target.BlockedReason
	if dryRun {
		return &RestoreResult{DryRun: true, Changed: changed, Current: current}, nil
	}
	pre, err := createCheckpointTx(ctx, tx, current, "pre_restore", "before restore "+source.ID, source.ID, actorType, actorID, now)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE tasks SET title = ?, description = ?, priority = ?, status = ?, assignee_type = NULLIF(?, ''),
                 assignee_id = NULLIF(?, ''), result_ref = NULLIF(?, ''), decision_status = NULLIF(?, ''),
                 blocked_reason = NULLIF(?, ''), lease_id = NULL, lease_holder_type = NULL,
                 lease_holder_id = NULL, lease_until = NULL, version = version + 1, updated_at = ?
WHERE id = ?`,
		target.Title, target.Description, target.Priority, target.Status, target.AssigneeType,
		target.AssigneeID, target.ResultRef, target.DecisionStatus, target.BlockedReason, now, taskID); err != nil {
		return nil, fmt.Errorf("taskforge: restore task: %w", err)
	}
	seq, err := nextSeq(ctx, tx, taskID)
	if err != nil {
		return nil, err
	}
	payload := map[string]any{
		"checkpoint_id": source.ID, "pre_restore_checkpoint_id": pre.ID,
		"from_status": current.Status, "to_status": target.Status,
	}
	if err := appendEvent(ctx, tx, taskID, current.ProjectUID, current.ExecutingTeamID, seq, "restored", current.Status, target.Status, actorType, actorID, payload, now); err != nil {
		return nil, err
	}
	if err := appendOutbox(ctx, tx, taskID, current.ProjectUID, current.ExecutingTeamID, "restored", target.Status, actorType, actorID, now); err != nil {
		return nil, err
	}
	if err := appendAudit(ctx, tx, requestID, "task.restore", taskID, current.ProjectUID, current.ExecutingTeamID, actorType, actorID, current.Version+1, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("taskforge: commit: %w", err)
	}
	restored, err := s.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	return &RestoreResult{Changed: changed, Target: restored, PreRestoreCheckpoint: pre.ID}, nil
}
