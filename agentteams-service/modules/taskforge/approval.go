package taskforge

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrApprovalNotPending = errors.New("taskforge: approval is not pending")
	ErrSelfApproval       = errors.New("taskforge: self-approval is forbidden")
	ErrApproverType       = errors.New("taskforge: approver_type must be human or agent")
	ErrApproverRole       = errors.New("taskforge: approver role is not permitted")
)

// ApprovalRequest is the single approval store for task/workflow/ACL
// decisions. It deliberately carries provenance fields so the existing
// controller task-meta approval contract can be migrated without losing
// resolvedRole/resolvedVia/resolvedActor.
type ApprovalRequest struct {
	ID            string     `json:"approval_id"`
	SubjectType   string     `json:"subject_type"`
	SubjectID     string     `json:"subject_id"`
	Action        string     `json:"action"`
	RequesterType string     `json:"requester_type"`
	RequesterID   string     `json:"requester_id"`
	RequiredRole  string     `json:"required_role,omitempty"`
	Quorum        int        `json:"quorum"`
	ApproverType  string     `json:"approver_type,omitempty"`
	ApproverID    string     `json:"approver_id,omitempty"`
	Status        string     `json:"status"`
	ResolvedRole  string     `json:"resolved_role,omitempty"`
	ResolvedVia   string     `json:"resolved_via,omitempty"`
	ResolvedActor string     `json:"resolved_actor,omitempty"`
	RequestID     string     `json:"request_id,omitempty"`
	Reason        string     `json:"reason,omitempty"`
	Comment       string     `json:"comment,omitempty"`
	ExpiresAt     *time.Time `json:"expires_at,omitempty"`
	Version       int64      `json:"version"`
	CreatedAt     time.Time  `json:"created_at"`
	DecidedAt     *time.Time `json:"decided_at,omitempty"`
}

type CreateApprovalInput struct {
	SubjectType   string
	SubjectID     string
	Action        string
	RequesterType string
	RequesterID   string
	RequiredRole  string
	Quorum        int
	ExpiresAt     *time.Time
	RequestID     string
	Reason        string
}

func (s *Store) CreateApproval(ctx context.Context, in CreateApprovalInput) (*ApprovalRequest, error) {
	if in.SubjectType == "" || in.SubjectID == "" || in.Action == "" || in.RequesterType == "" || in.RequesterID == "" {
		return nil, fmt.Errorf("%w: subject/action/requester are required", ErrInvalidRequest)
	}
	if in.Quorum <= 0 {
		in.Quorum = 1
	}
	id, err := newULID()
	if err != nil {
		return nil, err
	}
	now := s.now()
	a := &ApprovalRequest{
		ID: id, SubjectType: in.SubjectType, SubjectID: in.SubjectID, Action: in.Action,
		RequesterType: in.RequesterType, RequesterID: in.RequesterID, RequiredRole: in.RequiredRole,
		Quorum: in.Quorum, Status: "pending", RequestID: in.RequestID, Reason: in.Reason,
		ExpiresAt: in.ExpiresAt, Version: 1, CreatedAt: now,
	}
	if _, err := s.DB.ExecContext(ctx, `
INSERT INTO approval_requests (approval_id, subject_type, subject_id, action, requester_type, requester_id,
  required_role, quorum, status, request_id, reason, expires_at, version, created_at)
VALUES (?, ?, ?, ?, ?, ?, NULLIF(?, ''), ?, 'pending', ?, NULLIF(?, ''), ?, ?, ?)`,
		a.ID, a.SubjectType, a.SubjectID, a.Action, a.RequesterType, a.RequesterID,
		a.RequiredRole, a.Quorum, a.RequestID, a.Reason, a.ExpiresAt, a.Version, now); err != nil {
		return nil, fmt.Errorf("taskforge: create approval: %w", err)
	}
	return a, nil
}

type DecideApprovalInput struct {
	ApprovalID    string
	ApproverType  string
	ApproverID    string
	Decision      string // approved|rejected
	Role          string
	Via           string
	Actor         string
	Comment       string
	ExpectVersion int64
}

func (s *Store) DecideApproval(ctx context.Context, in DecideApprovalInput) (*ApprovalRequest, error) {
	if in.ApproverType != "human" && in.ApproverType != "agent" {
		return nil, ErrApproverType
	}
	if in.Decision != "approved" && in.Decision != "rejected" {
		return nil, fmt.Errorf("%w: decision must be approved/rejected", ErrInvalidRequest)
	}
	if strings.TrimSpace(in.ApproverID) == "" {
		return nil, fmt.Errorf("%w: approver_id is required", ErrInvalidRequest)
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("taskforge: begin: %w", err)
	}
	defer tx.Rollback()
	a, err := scanApproval(tx.QueryRowContext(ctx, approvalSelect+` WHERE approval_id = ? FOR UPDATE`, in.ApprovalID))
	if err != nil {
		return nil, err
	}
	if a.Status != "pending" {
		return nil, ErrApprovalNotPending
	}
	if a.RequesterID == in.ApproverID {
		return nil, ErrSelfApproval
	}
	if a.RequiredRole != "" && in.Role != a.RequiredRole {
		return nil, ErrApproverRole
	}
	if a.ApproverID != "" && a.ApproverID != in.ApproverID {
		return nil, ErrApproverRole
	}
	if in.ExpectVersion > 0 && a.Version != in.ExpectVersion {
		return nil, ErrVersionConflict
	}
	now := s.now()
	decidedAt := now
	res, err := tx.ExecContext(ctx, `
UPDATE approval_requests SET status = ?, approver_type = ?, approver_id = ?, resolved_role = NULLIF(?, ''),
  resolved_via = NULLIF(?, ''), resolved_actor = NULLIF(?, ''), comment = NULLIF(?, ''),
  decided_at = ?, version = version + 1 WHERE approval_id = ? AND status = 'pending' AND version = ?`,
		in.Decision, in.ApproverType, in.ApproverID, in.Role, in.Via, in.Actor, in.Comment,
		decidedAt, in.ApprovalID, a.Version)
	if err != nil {
		return nil, fmt.Errorf("taskforge: decide approval: %w", err)
	}
	rows, _ := res.RowsAffected()
	if rows != 1 {
		return nil, ErrVersionConflict
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("taskforge: commit approval: %w", err)
	}
	a.Status, a.ApproverType, a.ApproverID = in.Decision, in.ApproverType, in.ApproverID
	a.ResolvedRole, a.ResolvedVia, a.ResolvedActor, a.Comment = in.Role, in.Via, in.Actor, in.Comment
	a.DecidedAt, a.Version = &decidedAt, a.Version+1
	return a, nil
}

func (s *Store) ListApprovals(ctx context.Context, subjectType, subjectID, status string, limit int) ([]*ApprovalRequest, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	query := approvalSelect + ` WHERE 1=1`
	args := []any{}
	if subjectType != "" {
		query += " AND subject_type = ?"
		args = append(args, subjectType)
	}
	if subjectID != "" {
		query += " AND subject_id = ?"
		args = append(args, subjectID)
	}
	if status != "" {
		query += " AND status = ?"
		args = append(args, status)
	}
	query += " ORDER BY created_at DESC, approval_id ASC LIMIT ?"
	args = append(args, limit)
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("taskforge: list approvals: %w", err)
	}
	defer rows.Close()
	var out []*ApprovalRequest
	for rows.Next() {
		a, err := scanApproval(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

const approvalSelect = `SELECT approval_id, subject_type, subject_id, action, requester_type, requester_id,
  COALESCE(required_role,''), quorum, COALESCE(approver_type,''), COALESCE(approver_id,''), status,
  COALESCE(resolved_role,''), COALESCE(resolved_via,''), COALESCE(resolved_actor,''), request_id,
  COALESCE(reason,''), COALESCE(comment,''), expires_at, version, created_at, decided_at
FROM approval_requests`

func scanApproval(row rowScanner) (*ApprovalRequest, error) {
	a := &ApprovalRequest{}
	var expires, decided sql.NullTime
	if err := row.Scan(&a.ID, &a.SubjectType, &a.SubjectID, &a.Action, &a.RequesterType, &a.RequesterID,
		&a.RequiredRole, &a.Quorum, &a.ApproverType, &a.ApproverID, &a.Status,
		&a.ResolvedRole, &a.ResolvedVia, &a.ResolvedActor, &a.RequestID,
		&a.Reason, &a.Comment, &expires, &a.Version, &a.CreatedAt, &decided); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("taskforge: scan approval: %w", err)
	}
	if expires.Valid {
		v := expires.Time
		a.ExpiresAt = &v
	}
	if decided.Valid {
		v := decided.Time
		a.DecidedAt = &v
	}
	return a, nil
}
