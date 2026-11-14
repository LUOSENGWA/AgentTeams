package task

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/audit"
)

var (
	// ErrNotFound marks a missing task row.
	ErrNotFound = errors.New("task: not found")
	// ErrVersionConflict marks a stale If-Match / expected version.
	ErrVersionConflict = errors.New("task: version conflict")
	// ErrMissingSubmission marks a submit without a submission id.
	ErrMissingSubmission = errors.New("task: submit requires a submission id")
	// ErrMissingReason marks a block without a reason.
	ErrMissingReason = errors.New("task: block requires a reason")
)

// Task is the business row read and written by the store.
type Task struct {
	ID              string
	ProjectUID      string
	ExecutingTeamID string
	Title           string
	Description     string
	Status          State
	Priority        int
	AssigneeType    string
	AssigneeID      string
	CreatorType     string
	CreatorID       string
	BlockedReason   string
	SubmissionID    string
	Attempt         int64
	Version         int64
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// Actor carries the caller identity written to events and audit rows.
type Actor struct {
	Type           string
	ID             string
	OnBehalfOfType string
	OnBehalfOfID   string
	RequestID      string
	TokenJTI       string
	Client         string
}

// ListQuery filters List.
type ListQuery struct {
	ProjectUID string
	Status     State
	AssigneeID string
	Limit      int
}

// TransitionOpts are the action-specific inputs of Transition.
type TransitionOpts struct {
	ExpectedVersion int64
	SubmissionID    string
	Reason          string
	ApprovalID      string
	IdempotencyKey  string
}

// Store is the work-schema task store.
type Store struct {
	DB  *sql.DB
	Now func() time.Time
}

// NewStore returns a Store backed by db (the work pool).
func NewStore(db *sql.DB) *Store { return &Store{DB: db} }

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

const taskColumns = "id, project_uid, executing_team_id, title, description, status, priority, assignee_type, assignee_id, creator_type, creator_id, blocked_reason, submission_id, attempt, version, created_at, updated_at"

// Create inserts a planned task and its first event in one transaction.
func (s *Store) Create(ctx context.Context, t *Task, a Actor) (*Task, error) {
	if t == nil || strings.TrimSpace(t.ID) == "" || strings.TrimSpace(t.ProjectUID) == "" || strings.TrimSpace(t.Title) == "" {
		return nil, errors.New("task: create: id, project_uid and title are required")
	}
	now := s.now()
	t.Status = StatePlanned
	t.Version = 1
	t.CreatedAt, t.UpdatedAt = now, now
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO tasks (id, project_uid, executing_team_id, title, description, status, priority, assignee_type, assignee_id, creator_type, creator_id, version, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?)`,
			t.ID, t.ProjectUID, nullStr(t.ExecutingTeamID), t.Title, nullStr(t.Description), string(t.Status), t.Priority,
			nullStr(t.AssigneeType), nullStr(t.AssigneeID), nullStr(t.CreatorType), nullStr(t.CreatorID), now, now)
		if err != nil {
			return fmt.Errorf("task: create %q: %w", t.ID, err)
		}
		if err := insertEvent(ctx, tx, t, "", t.Status, "task.created", Action("create"), a, "", now); err != nil {
			return err
		}
		return auditRecord(ctx, tx, t, a, "task.create", now)
	})
	if err != nil {
		return nil, err
	}
	return t, nil
}

// Get reads one task by id.
func (s *Store) Get(ctx context.Context, id string) (*Task, error) {
	row := s.DB.QueryRowContext(ctx, "SELECT "+taskColumns+" FROM tasks WHERE id = ?", id)
	t, err := scanTask(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("task: get %q: %w", id, ErrNotFound)
	}
	if err != nil {
		return nil, fmt.Errorf("task: get %q: %w", id, err)
	}
	return t, nil
}

// List returns tasks matching q (newest first, limit default 50/max 200).
func (s *Store) List(ctx context.Context, q ListQuery) ([]*Task, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	sqlStr := "SELECT " + taskColumns + " FROM tasks WHERE 1=1"
	args := make([]any, 0, 4)
	if q.ProjectUID != "" {
		sqlStr += " AND project_uid = ?"
		args = append(args, q.ProjectUID)
	}
	if q.Status != "" {
		sqlStr += " AND status = ?"
		args = append(args, string(q.Status))
	}
	if q.AssigneeID != "" {
		sqlStr += " AND assignee_id = ?"
		args = append(args, q.AssigneeID)
	}
	sqlStr += " ORDER BY updated_at DESC, id DESC LIMIT ?"
	args = append(args, limit)
	rows, err := s.DB.QueryContext(ctx, sqlStr, args...)
	if err != nil {
		return nil, fmt.Errorf("task: list: %w", err)
	}
	defer rows.Close()
	out := make([]*Task, 0, limit)
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, fmt.Errorf("task: list scan: %w", err)
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("task: list rows: %w", err)
	}
	return out, nil
}

// Transition applies a named action under a row lock, bumps the version, and
// writes the event and audit row in the same transaction.
func (s *Store) Transition(ctx context.Context, id string, action Action, a Actor, o TransitionOpts) (*Task, error) {
	var result *Task
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		row := tx.QueryRowContext(ctx, "SELECT "+taskColumns+" FROM tasks WHERE id = ? FOR UPDATE", id)
		t, err := scanTask(row)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("task: transition %q: %w", id, ErrNotFound)
		}
		if err != nil {
			return fmt.Errorf("task: transition %q: %w", id, err)
		}
		// Duplicate submission returns the original result without a new event.
		if action == ActionSubmit && t.Status == StateSubmitted && t.SubmissionID != "" && t.SubmissionID == o.SubmissionID {
			result = t
			return nil
		}
		if o.ExpectedVersion != 0 && t.Version != o.ExpectedVersion {
			return fmt.Errorf("task: transition %q: %w", id, ErrVersionConflict)
		}
		var next State
		switch action {
		case ActionRestore:
			approved, err := hasApprovedRestore(ctx, tx, id, o.ApprovalID)
			if err != nil {
				return err
			}
			next, err = Restore(t.Status, approved)
			if err != nil {
				return fmt.Errorf("task: transition %q: %w", id, err)
			}
		default:
			next, err = Apply(t.Status, action)
			if err != nil {
				return fmt.Errorf("task: transition %q: %w", id, err)
			}
		}
		if action == ActionSubmit {
			if strings.TrimSpace(o.SubmissionID) == "" {
				return ErrMissingSubmission
			}
		}
		if action == ActionBlock && strings.TrimSpace(o.Reason) == "" {
			return ErrMissingReason
		}
		now := s.now()
		before := t.Status
		res, err := tx.ExecContext(ctx, `UPDATE tasks SET status = ?, version = version + 1, updated_at = ?, submission_id = COALESCE(?, submission_id), blocked_reason = COALESCE(?, blocked_reason) WHERE id = ? AND version = ?`,
			string(next), now, nullStr(o.SubmissionID), nullStr(o.Reason), id, t.Version)
		if err != nil {
			return fmt.Errorf("task: transition %q update: %w", id, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("task: transition %q rows: %w", id, err)
		}
		if n == 0 {
			return fmt.Errorf("task: transition %q: %w", id, ErrVersionConflict)
		}
		if action == ActionAccept {
			if _, err := tx.ExecContext(ctx, `UPDATE task_dependencies SET state = 'satisfied', updated_at = ? WHERE depends_on_task_id = ? AND state = 'pending'`, now, id); err != nil {
				return fmt.Errorf("task: accept release deps: %w", err)
			}
		}
		t.Status = next
		t.Version++
		t.UpdatedAt = now
		if o.SubmissionID != "" {
			t.SubmissionID = o.SubmissionID
		}
		if o.Reason != "" {
			t.BlockedReason = o.Reason
		}
		if err := insertEvent(ctx, tx, t, before, next, "task."+string(action), action, a, o.IdempotencyKey, now); err != nil {
			return err
		}
		if err := auditRecord(ctx, tx, t, a, "task."+string(action), now); err != nil {
			return err
		}
		result = t
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// withTx runs fn in a transaction and commits on success.
func (s *Store) withTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("task: begin transaction: %w", err)
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("task: commit transaction: %w", err)
	}
	return nil
}

func insertEvent(ctx context.Context, tx *sql.Tx, t *Task, from, to State, kind string, action Action, a Actor, idem string, now time.Time) error {
	var seq int64
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(seq), 0) + 1 FROM task_events WHERE task_id = ?", t.ID).Scan(&seq); err != nil {
		return fmt.Errorf("task: next event seq: %w", err)
	}
	payload, _ := json.Marshal(map[string]any{"status": string(to), "action": string(action)})
	_, err := tx.ExecContext(ctx, `INSERT INTO task_events (event_id, seq, task_id, project_uid, kind, from_status, to_status, actor_type, actor_id, on_behalf_of_type, on_behalf_of_id, action, payload_json, idempotency_key, source, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'live', ?)`,
		NewID(), seq, t.ID, t.ProjectUID, kind, nullStr(string(from)), string(to),
		nullStr(a.Type), nullStr(a.ID), nullStr(a.OnBehalfOfType), nullStr(a.OnBehalfOfID), string(action), payload, nullStr(idem), now)
	if err != nil {
		return fmt.Errorf("task: insert event: %w", err)
	}
	return nil
}

func hasApprovedRestore(ctx context.Context, tx *sql.Tx, taskID, approvalID string) (bool, error) {
	if strings.TrimSpace(approvalID) == "" {
		return false, nil
	}
	var n int
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM approvals WHERE approval_id = ? AND subject_type = 'task' AND subject_id = ? AND action = 'restore' AND status = 'approved'`, approvalID, taskID).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("task: check approval: %w", err)
	}
	return n == 1, nil
}

func auditRecord(ctx context.Context, tx *sql.Tx, t *Task, a Actor, action string, now time.Time) error {
	v := t.Version
	return audit.Record(ctx, tx, audit.Event{
		RequestID: a.RequestID, ActorType: a.Type, ActorID: a.ID,
		OnBehalfOfType: a.OnBehalfOfType, OnBehalfOfID: a.OnBehalfOfID,
		ProjectUID: t.ProjectUID, TaskID: t.ID, Action: action, Decision: "allow",
		TokenJTI: a.TokenJTI, Client: a.Client, ResourceVersion: &v,
	}, now)
}

type rowScanner interface{ Scan(dest ...any) error }

func scanTask(r rowScanner) (*Task, error) {
	var t Task
	var execTeam, desc, at, aid, ct, cid, blocked, submission sql.NullString
	var status string
	err := r.Scan(&t.ID, &t.ProjectUID, &execTeam, &t.Title, &desc, &status, &t.Priority, &at, &aid, &ct, &cid, &blocked, &submission, &t.Attempt, &t.Version, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		return nil, err
	}
	t.ExecutingTeamID, t.Description = execTeam.String, desc.String
	t.AssigneeType, t.AssigneeID = at.String, aid.String
	t.CreatorType, t.CreatorID = ct.String, cid.String
	t.BlockedReason, t.SubmissionID = blocked.String, submission.String
	t.Status = State(status)
	return &t, nil
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// NewID returns a 26-character ULID (48-bit ms timestamp + 80-bit random).
func NewID() string {
	ms := uint64(time.Now().UnixMilli())
	var b [26]byte
	for i := 9; i >= 0; i-- {
		b[i] = crockford[ms&31]
		ms >>= 5
	}
	var rnd [10]byte
	_, _ = rand.Read(rnd[:])
	for i := 0; i < 16; i++ {
		var v byte
		if i%2 == 0 {
			v = rnd[i/2] >> 5
		} else {
			v = rnd[i/2] & 31
		}
		b[10+i] = crockford[v]
	}
	return string(b[:])
}
