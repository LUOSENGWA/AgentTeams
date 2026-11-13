package taskforge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// TaskPolicy is the deterministic lifecycle policy for a scope. ScopeType is
// team/project/global; task_type "*" is the fallback.
type TaskPolicy struct {
	ID                       string          `json:"policy_id"`
	ScopeType                string          `json:"scope_type"`
	ScopeID                  string          `json:"scope_id"`
	TaskType                 string          `json:"task_type"`
	AutoPrepare              bool            `json:"auto_prepare"`
	AutoAssign               bool            `json:"auto_assign"`
	AutoAccept               bool            `json:"auto_accept"`
	MaxAttempts              int             `json:"max_attempts"`
	LeaseTTLSeconds          int             `json:"lease_ttl_seconds"`
	AcceptanceTimeoutSeconds int             `json:"acceptance_timeout_seconds"`
	RetryBackoffSeconds      int             `json:"retry_backoff_seconds"`
	EscalationRole           string          `json:"escalation_role,omitempty"`
	Notification             json.RawMessage `json:"notification,omitempty"`
	Approval                 json.RawMessage `json:"approval,omitempty"`
	Version                  int64           `json:"version"`
	CreatedAt                time.Time       `json:"created_at"`
	UpdatedAt                time.Time       `json:"updated_at"`
}

func (p *TaskPolicy) Validate() error {
	if p.ScopeType != "global" && p.ScopeType != "team" && p.ScopeType != "project" {
		return fmt.Errorf("%w: scope_type must be global/team/project", ErrInvalidRequest)
	}
	if strings.TrimSpace(p.ScopeID) == "" {
		return fmt.Errorf("%w: scope_id is required", ErrInvalidRequest)
	}
	if p.TaskType == "" {
		p.TaskType = "*"
	}
	if p.MaxAttempts <= 0 || p.LeaseTTLSeconds <= 0 || p.AcceptanceTimeoutSeconds < 0 || p.RetryBackoffSeconds < 0 {
		return fmt.Errorf("%w: policy durations/attempts must be positive", ErrInvalidRequest)
	}
	return nil
}

func (s *Store) CreatePolicy(ctx context.Context, p *TaskPolicy) (*TaskPolicy, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	if p.ID == "" {
		id, err := newULID()
		if err != nil {
			return nil, err
		}
		p.ID = id
	}
	now := s.now()
	p.CreatedAt, p.UpdatedAt, p.Version = now, now, 1
	if _, err := s.DB.ExecContext(ctx, `
INSERT INTO task_policies (policy_id, scope_type, scope_id, task_type, auto_prepare, auto_assign, auto_accept,
  max_attempts, lease_ttl_seconds, acceptance_timeout_seconds, retry_backoff_seconds, escalation_role,
  notification_json, approval_json, version, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''), ?, ?, ?)`,
		p.ID, p.ScopeType, p.ScopeID, p.TaskType, boolInt(p.AutoPrepare), boolInt(p.AutoAssign), boolInt(p.AutoAccept),
		p.MaxAttempts, p.LeaseTTLSeconds, p.AcceptanceTimeoutSeconds, p.RetryBackoffSeconds, p.EscalationRole,
		rawJSON(p.Notification), rawJSON(p.Approval), p.Version, now, now); err != nil {
		return nil, fmt.Errorf("taskforge: create policy: %w", err)
	}
	return p, nil
}

func (s *Store) GetPolicy(ctx context.Context, id string) (*TaskPolicy, error) {
	return scanPolicy(s.DB.QueryRowContext(ctx, policySelect+` WHERE policy_id = ?`, id))
}

// ResolvePolicy returns the most specific policy: task type exact, then
// "*", for the given scope; global fallback is optional.
func (s *Store) ResolvePolicy(ctx context.Context, scopeType, scopeID, taskType string) (*TaskPolicy, error) {
	if taskType == "" {
		taskType = "*"
	}
	rows, err := s.DB.QueryContext(ctx, policySelect+`
WHERE scope_type = ? AND scope_id = ? AND task_type IN (?, '*')
ORDER BY CASE WHEN task_type = ? THEN 0 ELSE 1 END, version DESC LIMIT 1`,
		scopeType, scopeID, taskType, taskType)
	if err != nil {
		return nil, fmt.Errorf("taskforge: resolve policy: %w", err)
	}
	defer rows.Close()
	if !rows.Next() {
		return nil, ErrNotFound
	}
	return scanPolicy(rows)
}

const policySelect = `SELECT policy_id, scope_type, scope_id, task_type, auto_prepare, auto_assign, auto_accept,
  max_attempts, lease_ttl_seconds, acceptance_timeout_seconds, retry_backoff_seconds, COALESCE(escalation_role,''),
  notification_json, approval_json, version, created_at, updated_at FROM task_policies`

func scanPolicy(row rowScanner) (*TaskPolicy, error) {
	p := &TaskPolicy{}
	var autoPrepare, autoAssign, autoAccept int
	var notification, approval []byte
	if err := row.Scan(&p.ID, &p.ScopeType, &p.ScopeID, &p.TaskType, &autoPrepare, &autoAssign, &autoAccept,
		&p.MaxAttempts, &p.LeaseTTLSeconds, &p.AcceptanceTimeoutSeconds, &p.RetryBackoffSeconds, &p.EscalationRole,
		&notification, &approval, &p.Version, &p.CreatedAt, &p.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("taskforge: scan policy: %w", err)
	}
	p.AutoPrepare, p.AutoAssign, p.AutoAccept = autoPrepare != 0, autoAssign != 0, autoAccept != 0
	if len(notification) > 0 {
		p.Notification = json.RawMessage(notification)
	}
	if len(approval) > 0 {
		p.Approval = json.RawMessage(approval)
	}
	return p, nil
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func rawJSON(v json.RawMessage) any {
	if len(v) == 0 {
		return nil
	}
	return string(v)
}
