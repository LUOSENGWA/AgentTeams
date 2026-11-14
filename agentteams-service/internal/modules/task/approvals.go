package task

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Approval is one approval row (the generic work.approvals table).
type Approval struct {
	ApprovalID  string
	SubjectType string
	SubjectID   string
	Action      string
	RequestedBy string
	Status      string
	Comment     string
	Version     int64
	CreatedAt   time.Time
}

// RequestTaskRestore creates a pending restore approval for a task.
func (s *Store) RequestTaskRestore(ctx context.Context, taskID, requestedBy string) (*Approval, error) {
	if taskID == "" {
		return nil, errors.New("task: task id is required")
	}
	if requestedBy == "" {
		requestedBy = NewID()
	}
	now := s.now()
	a := &Approval{
		ApprovalID: NewID(), SubjectType: "task", SubjectID: taskID,
		Action: "restore", RequestedBy: requestedBy, Status: "pending", Version: 1, CreatedAt: now,
	}
	if _, err := s.DB.ExecContext(ctx, "INSERT INTO approvals (approval_id, subject_type, subject_id, action, requested_by_uid, status, version, created_at) VALUES (?, 'task', ?, 'restore', ?, 'pending', 1, ?)",
		a.ApprovalID, taskID, requestedBy, now); err != nil {
		return nil, fmt.Errorf("task: create restore approval: %w", err)
	}
	return a, nil
}

// GetApproval reads one approval.
func (s *Store) GetApproval(ctx context.Context, approvalID string) (*Approval, error) {
	var a Approval
	var comment sql.NullString
	err := s.DB.QueryRowContext(ctx, "SELECT approval_id, subject_type, subject_id, action, requested_by_uid, status, COALESCE(comment, ''), version, created_at FROM approvals WHERE approval_id = ?", approvalID).
		Scan(&a.ApprovalID, &a.SubjectType, &a.SubjectID, &a.Action, &a.RequestedBy, &a.Status, &comment, &a.Version, &a.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("task: get approval: %w", err)
	}
	a.Comment = comment.String
	return &a, nil
}

// DecideApproval moves a pending approval to approved/rejected with a version
// CAS (a second decision conflicts).
func (s *Store) DecideApproval(ctx context.Context, approvalID, approver, decision, comment string) (*Approval, error) {
	if decision != "approved" && decision != "rejected" {
		return nil, errors.New("task: decision must be approved|rejected")
	}
	if approver == "" {
		approver = NewID()
	}
	now := s.now()
	res, err := s.DB.ExecContext(ctx, "UPDATE approvals SET status = ?, approver_uid = ?, comment = ?, version = version + 1, decided_at = ? WHERE approval_id = ? AND status = 'pending'",
		decision, approver, nullStr(comment), now, approvalID)
	if err != nil {
		return nil, fmt.Errorf("task: decide approval: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n == 0 {
		if _, err := s.GetApproval(ctx, approvalID); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("task: decide approval: %w", ErrVersionConflict)
	}
	return s.GetApproval(ctx, approvalID)
}

// ListApprovals lists approvals (optional subject/status filters).
func (s *Store) ListApprovals(ctx context.Context, subjectType, subjectID, status string, limit int) ([]*Approval, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	q := "SELECT approval_id, subject_type, subject_id, action, requested_by_uid, status, COALESCE(comment,''), version, created_at FROM approvals WHERE 1=1"
	args := []any{}
	if subjectType != "" {
		q += " AND subject_type = ?"
		args = append(args, subjectType)
	}
	if subjectID != "" {
		q += " AND subject_id = ?"
		args = append(args, subjectID)
	}
	if status != "" {
		q += " AND status = ?"
		args = append(args, status)
	}
	q += " ORDER BY created_at DESC LIMIT ?"
	args = append(args, limit)
	rows, err := s.DB.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("task: list approvals: %w", err)
	}
	defer rows.Close()
	var out []*Approval
	for rows.Next() {
		var a Approval
		if err := rows.Scan(&a.ApprovalID, &a.SubjectType, &a.SubjectID, &a.Action, &a.RequestedBy, &a.Status, &a.Comment, &a.Version, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, &a)
	}
	return out, rows.Err()
}
