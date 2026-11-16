package task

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

type checkpointState struct {
	Status        string `json:"status"`
	Title         string `json:"title"`
	Description   string `json:"description"`
	Priority      int    `json:"priority"`
	AssigneeType  string `json:"assignee_type"`
	AssigneeID    string `json:"assignee_id"`
	SubmissionID  string `json:"submission_id"`
	BlockedReason string `json:"blocked_reason"`
	Version       int64  `json:"version"`
}

// CheckpointDetail is one checkpoint plus its stored state.
type CheckpointDetail struct {
	CheckpointID string
	Seq          int64
	Kind         string
	Name         string
	StateHash    string
	State        json.RawMessage
	Pinned       bool
	CreatedAt    time.Time
}

// RestoreDiff is the dry-run / restore result.
type RestoreDiff struct {
	DryRun       bool           `json:"dry_run"`
	CheckpointID string         `json:"checkpoint_id"`
	FromStatus   string         `json:"from_status"`
	ToStatus     string         `json:"to_status"`
	Changed      map[string]any `json:"changed,omitempty"`
	Version      int64          `json:"version"`
}

// ErrCheckpointNotFound marks a missing checkpoint.
var ErrCheckpointNotFound = errors.New("task: checkpoint not found")

func snapshotTask(t *Task) ([]byte, string) {
	st := checkpointState{
		Status: string(t.Status), Title: t.Title, Description: t.Description, Priority: t.Priority,
		AssigneeType: t.AssigneeType, AssigneeID: t.AssigneeID, SubmissionID: t.SubmissionID,
		BlockedReason: t.BlockedReason, Version: t.Version,
	}
	raw, _ := json.Marshal(st)
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:])
}

func insertTaskOutbox(ctx context.Context, tx *sql.Tx, t *Task, kind string, payload map[string]any, now time.Time) error {
	if payload == nil {
		payload = map[string]any{}
	}
	payload["task_id"] = t.ID
	payload["status"] = string(t.Status)
	payload["version"] = t.Version
	return insertTaskOutboxRow(ctx, tx, t.ProjectUID, t.ID, kind, payload, now)
}

// insertTaskOutboxRow is the generic transaction-closure outbox writer (no
// task struct required, e.g. approval events).
func insertTaskOutboxRow(ctx context.Context, tx *sql.Tx, projectUID, taskID, kind string, payload map[string]any, now time.Time) error {
	if payload == nil {
		payload = map[string]any{}
	}
	raw, _ := json.Marshal(payload)
	var tid any
	if taskID != "" {
		tid = taskID
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO task_outbox (id, project_uid, task_id, event_kind, payload_json, status, attempts, available_at, created_at, updated_at) VALUES (?, ?, ?, ?, ?, 'pending', 0, ?, ?, ?)`,
		NewID(), projectUID, tid, kind, string(raw), now, now, now); err != nil {
		return fmt.Errorf("task: insert outbox: %w", err)
	}
	return nil
}

func insertCheckpoint(ctx context.Context, tx *sql.Tx, t *Task, kind, name, restoreOf string, a Actor, now time.Time) (*CheckpointDetail, error) {
	var seq int64
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(seq), 0) + 1 FROM task_checkpoints WHERE task_id = ?", t.ID).Scan(&seq); err != nil {
		return nil, fmt.Errorf("task: next checkpoint seq: %w", err)
	}
	raw, hash := snapshotTask(t)
	id := NewID()
	var expires any
	if kind == "auto" {
		expires = now.Add(90 * 24 * time.Hour)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO task_checkpoints (checkpoint_id, project_uid, task_id, seq, kind, name, state_json, state_hash, restore_of_checkpoint_id, created_by_type, created_by_id, pinned, expires_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`,
		id, nullStr(t.ProjectUID), t.ID, seq, kind, nullStr(name), string(raw), hash, nullStr(restoreOf), nullStr(a.Type), nullStr(a.ID), expires, now); err != nil {
		return nil, fmt.Errorf("task: insert checkpoint: %w", err)
	}
	return &CheckpointDetail{CheckpointID: id, Seq: seq, Kind: kind, Name: name, StateHash: hash, State: raw, CreatedAt: now}, nil
}

// trimAutoCheckpoints keeps the newest 20 auto checkpoints per task.
func trimAutoCheckpoints(ctx context.Context, tx *sql.Tx, taskID string) error {
	rows, err := tx.QueryContext(ctx, "SELECT checkpoint_id FROM task_checkpoints WHERE task_id = ? AND kind = 'auto' AND pinned = 0 ORDER BY seq DESC", taskID)
	if err != nil {
		return fmt.Errorf("task: trim checkpoints: %w", err)
	}
	defer rows.Close()
	var keep, drop []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		if len(keep) < 20 {
			keep = append(keep, id)
		} else {
			drop = append(drop, id)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range drop {
		if _, err := tx.ExecContext(ctx, "DELETE FROM task_checkpoints WHERE checkpoint_id = ?", id); err != nil {
			return fmt.Errorf("task: trim checkpoint %s: %w", id, err)
		}
	}
	return nil
}

// CreateCheckpoint snapshots the current task state (manual or imported).
func (s *Store) CreateCheckpoint(ctx context.Context, taskID, kind, name string, a Actor) (*CheckpointDetail, error) {
	if kind == "" {
		kind = "manual"
	}
	switch kind {
	case "auto", "manual", "pre_restore", "imported":
	default:
		return nil, invalidRequest("task: checkpoint kind must be auto|manual|pre_restore|imported")
	}
	now := s.now()
	var out *CheckpointDetail
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		row := tx.QueryRowContext(ctx, "SELECT "+taskColumns+" FROM tasks WHERE id = ? FOR UPDATE", taskID)
		t, err := scanTask(row)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		cp, err := insertCheckpoint(ctx, tx, t, kind, name, "", a, now)
		if err != nil {
			return err
		}
		if err := insertEvent(ctx, tx, t, t.Status, t.Status, "task.checkpoint_created", Action("checkpoint"), a, "", now); err != nil {
			return err
		}
		if err := auditRecord(ctx, tx, t, a, "task.checkpoint.create", now); err != nil {
			return err
		}
		out = cp
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// GetCheckpoint reads one checkpoint of a task.
func (s *Store) GetCheckpoint(ctx context.Context, taskID, checkpointID string) (*CheckpointDetail, error) {
	var cp CheckpointDetail
	var raw []byte
	err := s.DB.QueryRowContext(ctx, "SELECT checkpoint_id, seq, kind, COALESCE(name, ''), state_hash, state_json, pinned, created_at FROM task_checkpoints WHERE task_id = ? AND checkpoint_id = ?", taskID, checkpointID).
		Scan(&cp.CheckpointID, &cp.Seq, &cp.Kind, &cp.Name, &cp.StateHash, &raw, &cp.Pinned, &cp.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrCheckpointNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("task: get checkpoint: %w", err)
	}
	cp.State = raw
	return &cp, nil
}

// RestoreCheckpoint restores task fields from a checkpoint. Changing a
// blocked task back to an active state requires an approved restore
// approval. DryRun returns the diff without writing.
func (s *Store) RestoreCheckpoint(ctx context.Context, taskID, checkpointID, approvalID string, dryRun bool, a Actor) (*RestoreDiff, *Task, error) {
	now := s.now()
	var diff *RestoreDiff
	var out *Task
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		row := tx.QueryRowContext(ctx, "SELECT "+taskColumns+" FROM tasks WHERE id = ? FOR UPDATE", taskID)
		t, err := scanTask(row)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		var raw []byte
		var cpState checkpointState
		err = tx.QueryRowContext(ctx, "SELECT state_json FROM task_checkpoints WHERE task_id = ? AND checkpoint_id = ?", taskID, checkpointID).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrCheckpointNotFound
		}
		if err != nil {
			return fmt.Errorf("task: restore read checkpoint: %w", err)
		}
		if err := json.Unmarshal(raw, &cpState); err != nil {
			return fmt.Errorf("task: restore decode checkpoint: %w", err)
		}
		from := string(t.Status)
		to := cpState.Status
		changed := map[string]any{}
		if t.Title != cpState.Title {
			changed["title"] = []any{t.Title, cpState.Title}
		}
		if t.Description != cpState.Description {
			changed["description"] = []any{t.Description, cpState.Description}
		}
		if t.AssigneeType != cpState.AssigneeType || t.AssigneeID != cpState.AssigneeID {
			changed["assignee"] = []any{t.AssigneeType + ":" + t.AssigneeID, cpState.AssigneeType + ":" + cpState.AssigneeID}
		}
		if t.Priority != cpState.Priority {
			changed["priority"] = []any{t.Priority, cpState.Priority}
		}
		if from != to {
			changed["status"] = []any{from, to}
		}
		diff = &RestoreDiff{DryRun: dryRun, CheckpointID: checkpointID, FromStatus: from, ToStatus: to, Changed: changed, Version: t.Version}
		if dryRun {
			out = t
			return nil
		}
		if from != to {
			if from != string(StateBlocked) {
				return stateConflict("task: checkpoint restore can only change blocked status")
			}
			if err := checkRestoreApproval(ctx, tx, taskID, approvalID); err != nil {
				return err
			}
			next, err := Restore(t.Status, true)
			if err != nil {
				return err
			}
			to = string(next)
		}
		if _, err := insertCheckpoint(ctx, tx, t, "pre_restore", "before restore", checkpointID, a, now); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `UPDATE tasks SET title = ?, description = ?, priority = ?, assignee_type = ?, assignee_id = ?, status = ?, version = version + 1, updated_at = ? WHERE id = ? AND version = ?`,
			cpState.Title, nullStr(cpState.Description), cpState.Priority, nullStr(cpState.AssigneeType), nullStr(cpState.AssigneeID), to, now, taskID, t.Version)
		if err != nil {
			return fmt.Errorf("task: restore update: %w", err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrVersionConflict
		}
		before := t.Status
		t.Status = State(to)
		t.Title, t.Description, t.Priority = cpState.Title, cpState.Description, cpState.Priority
		t.AssigneeType, t.AssigneeID = cpState.AssigneeType, cpState.AssigneeID
		t.Version++
		t.UpdatedAt = now
		if err := insertEvent(ctx, tx, t, before, t.Status, "task.checkpoint_restored", ActionRestore, a, "", now); err != nil {
			return err
		}
		if err := auditRecord(ctx, tx, t, a, "task.checkpoint.restore", now); err != nil {
			return err
		}
		if err := insertTaskOutbox(ctx, tx, t, "task.checkpoint_restored", map[string]any{"checkpoint_id": checkpointID, "from": string(before)}, now); err != nil {
			return err
		}
		diff.ToStatus = to
		diff.Version = t.Version
		out = t
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return diff, out, nil
}
