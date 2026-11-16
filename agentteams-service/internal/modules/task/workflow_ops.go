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

// WorkflowTemplate is one template header plus the current version body.
type WorkflowTemplate struct {
	ID         string
	Key        string
	Name       string
	Scope      string
	Version    int
	Definition json.RawMessage
}

// UpsertWorkflowTemplate creates a template or appends a new version. The
// definition is immutable per version; re-upserting identical bytes is a
// no-op.
func (s *Store) UpsertWorkflowTemplate(ctx context.Context, id, key, name, scope string, definition []byte, a Actor) (*WorkflowTemplate, error) {
	if key == "" || name == "" {
		return nil, invalidRequest("task: workflow template key and name are required")
	}
	if scope == "" {
		scope = "global"
	}
	if len(definition) == 0 {
		// Read path treats a missing definition as '{}' (COALESCE); mirror
		// that on write so a metadata-only upsert does not hit the
		// NOT NULL column.
		definition = []byte("{}")
	}
	if id == "" {
		id = NewID()
	}
	hash := sha256hex(definition)
	var ver int
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		now := s.now()
		var current int
		var currentHash string
		err := tx.QueryRowContext(ctx, "SELECT current_version FROM workflow_templates WHERE template_id = ?", id).Scan(&current)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			principal := a.ID
			if principal == "" {
				principal = NewID()
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO workflow_templates (template_id, template_key, name, scope, status, current_version, created_by_type, created_by_principal_uid, created_at, updated_at) VALUES (?, ?, ?, ?, 'draft', 1, 'system', ?, ?, ?)",
				id, key, name, scope, principal, now, now); err != nil {
				return fmt.Errorf("task: insert workflow template: %w", err)
			}
			if err := insertTemplateVersion(ctx, tx, id, 1, definition, hash, a, now); err != nil {
				return err
			}
			ver = 1
			return nil
		case err != nil:
			return fmt.Errorf("task: read workflow template: %w", err)
		}
		if err := tx.QueryRowContext(ctx, "SELECT definition_hash FROM workflow_template_versions WHERE template_id = ? AND version = ?", id, current).Scan(&currentHash); err != nil {
			return fmt.Errorf("task: read template version: %w", err)
		}
		if currentHash == hash {
			ver = current
			return nil
		}
		next := current + 1
		if _, err := tx.ExecContext(ctx, "UPDATE workflow_templates SET name = ?, current_version = ?, updated_at = ? WHERE template_id = ?", name, next, now, id); err != nil {
			return fmt.Errorf("task: update workflow template: %w", err)
		}
		if err := insertTemplateVersion(ctx, tx, id, next, definition, hash, a, now); err != nil {
			return err
		}
		ver = next
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.GetWorkflowTemplate(ctx, id, ver)
}

func insertTemplateVersion(ctx context.Context, tx *sql.Tx, id string, version int, definition []byte, hash string, a Actor, now time.Time) error {
	principal := a.ID
	if principal == "" {
		principal = NewID()
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO workflow_template_versions (template_id, version, schema_version, definition_json, definition_hash, status, created_by_type, created_by_principal_uid, created_at) VALUES (?, ?, 1, ?, ?, 'draft', 'system', ?, ?)",
		id, version, definition, hash, principal, now); err != nil {
		return fmt.Errorf("task: insert template version: %w", err)
	}
	return nil
}

// GetWorkflowTemplate reads one version (0 = current).
func (s *Store) GetWorkflowTemplate(ctx context.Context, id string, version int) (*WorkflowTemplate, error) {
	var t WorkflowTemplate
	var def []byte
	// Always load the identity row: version-pinned reads (version > 0) must
	// return the template fields, not just the version payload.
	if err := s.DB.QueryRowContext(ctx, "SELECT template_id, template_key, name, scope, current_version FROM workflow_templates WHERE template_id = ?", id).
		Scan(&t.ID, &t.Key, &t.Name, &t.Scope, &t.Version); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("task: get workflow template: %w", err)
	}
	if version <= 0 {
		version = t.Version
	}
	if err := s.DB.QueryRowContext(ctx, "SELECT COALESCE(definition_json, '{}') FROM workflow_template_versions WHERE template_id = ? AND version = ?", id, version).Scan(&def); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("task: get template version: %w", err)
	}
	t.Version = version
	t.Definition = def
	return &t, nil
}

// ListWorkflowTemplates lists templates (newest first).
func (s *Store) ListWorkflowTemplates(ctx context.Context) ([]WorkflowTemplate, error) {
	rows, err := s.DB.QueryContext(ctx, "SELECT template_id, template_key, name, scope, current_version FROM workflow_templates ORDER BY updated_at DESC")
	if err != nil {
		return nil, fmt.Errorf("task: list workflow templates: %w", err)
	}
	defer rows.Close()
	var out []WorkflowTemplate
	for rows.Next() {
		var t WorkflowTemplate
		if err := rows.Scan(&t.ID, &t.Key, &t.Name, &t.Scope, &t.Version); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// WorkflowApproval is one reviewer decision on an approval node.
type WorkflowApproval struct {
	ApprovalID string
	InstanceID string
	NodeKey    string
	ReviewerID string
	Decision   string
	Comment    string
	DecidedAt  time.Time
}

// DecideWorkflowApproval records a decision for the project instance.
func (s *Store) DecideWorkflowApproval(ctx context.Context, projectUID, instanceID, nodeKey, reviewerID, decision, comment string) (*WorkflowApproval, error) {
	switch decision {
	case "approved", "rejected", "changes_requested":
	default:
		return nil, invalidRequest("task: decision must be approved|rejected|changes_requested")
	}
	if nodeKey == "" {
		return nil, invalidRequest("task: node_key is required")
	}
	if instanceID == "" {
		id, err := s.instanceForProject(ctx, projectUID)
		if err != nil {
			return nil, err
		}
		instanceID = id
	}
	if reviewerID == "" {
		reviewerID = NewID()
	}
	now := s.now()
	a := &WorkflowApproval{
		ApprovalID: NewID(), InstanceID: instanceID, NodeKey: nodeKey,
		ReviewerID: reviewerID, Decision: decision, Comment: comment, DecidedAt: now,
	}
	if _, err := s.DB.ExecContext(ctx, "INSERT INTO workflow_approvals (approval_id, project_uid, instance_id, node_key, reviewer_uid, decision, comment, decided_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
		a.ApprovalID, projectUID, instanceID, nodeKey, reviewerID, decision, nullStr(comment), now); err != nil {
		return nil, fmt.Errorf("task: insert workflow approval: %w", err)
	}
	return a, nil
}

// ListWorkflowApprovals lists decisions for an instance (newest first).
func (s *Store) ListWorkflowApprovals(ctx context.Context, instanceID string) ([]WorkflowApproval, error) {
	rows, err := s.DB.QueryContext(ctx, "SELECT approval_id, instance_id, node_key, reviewer_uid, decision, COALESCE(comment, ''), decided_at FROM workflow_approvals WHERE instance_id = ? ORDER BY decided_at DESC", instanceID)
	if err != nil {
		return nil, fmt.Errorf("task: list workflow approvals: %w", err)
	}
	defer rows.Close()
	var out []WorkflowApproval
	for rows.Next() {
		var a WorkflowApproval
		if err := rows.Scan(&a.ApprovalID, &a.InstanceID, &a.NodeKey, &a.ReviewerID, &a.Decision, &a.Comment, &a.DecidedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// WorkflowCheckpoint is one instance state snapshot.
type WorkflowCheckpoint struct {
	CheckpointID string
	InstanceID   string
	Seq          int64
	Kind         string
	Name         string
	StateHash    string
	CreatedAt    time.Time
}

// CreateWorkflowCheckpoint stores a state snapshot; seq is per instance.
func (s *Store) CreateWorkflowCheckpoint(ctx context.Context, projectUID, instanceID, kind, name string, state []byte) (*WorkflowCheckpoint, error) {
	if instanceID == "" {
		id, err := s.instanceForProject(ctx, projectUID)
		if err != nil {
			return nil, err
		}
		instanceID = id
	}
	if kind == "" {
		kind = "auto"
	}
	switch kind {
	case "auto", "manual", "pre_restore", "imported":
	default:
		return nil, errors.New("task: checkpoint kind must be auto|manual|pre_restore|imported")
	}
	now := s.now()
	var seq int64
	var cp WorkflowCheckpoint
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(seq), 0) + 1 FROM workflow_checkpoints WHERE instance_id = ?", instanceID).Scan(&seq); err != nil {
			return fmt.Errorf("task: next checkpoint seq: %w", err)
		}
		cp = WorkflowCheckpoint{
			CheckpointID: NewID(), InstanceID: instanceID, Seq: seq, Kind: kind,
			Name: name, StateHash: sha256hex(state), CreatedAt: now,
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO workflow_checkpoints (checkpoint_id, project_uid, instance_id, seq, kind, name, state_json, state_hash, created_by_type, created_by_principal_uid, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'system', ?, ?)",
			cp.CheckpointID, projectUID, instanceID, seq, kind, nullStr(name), state, cp.StateHash, NewID(), now)
		if err != nil {
			return fmt.Errorf("task: insert workflow checkpoint: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &cp, nil
}

// ListWorkflowCheckpoints lists snapshots (newest first).
func (s *Store) ListWorkflowCheckpoints(ctx context.Context, instanceID string) ([]WorkflowCheckpoint, error) {
	rows, err := s.DB.QueryContext(ctx, "SELECT checkpoint_id, instance_id, seq, kind, COALESCE(name, ''), state_hash, created_at FROM workflow_checkpoints WHERE instance_id = ? ORDER BY seq DESC", instanceID)
	if err != nil {
		return nil, fmt.Errorf("task: list workflow checkpoints: %w", err)
	}
	defer rows.Close()
	var out []WorkflowCheckpoint
	for rows.Next() {
		var cp WorkflowCheckpoint
		if err := rows.Scan(&cp.CheckpointID, &cp.InstanceID, &cp.Seq, &cp.Kind, &cp.Name, &cp.StateHash, &cp.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, cp)
	}
	return out, rows.Err()
}

func (s *Store) instanceForProject(ctx context.Context, projectUID string) (string, error) {
	var id string
	if err := s.DB.QueryRowContext(ctx, "SELECT instance_id FROM workflow_instances WHERE project_uid = ? AND scope = 'project' AND instance_key = 'default'", projectUID).Scan(&id); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", fmt.Errorf("%w: workflow instance for %s", ErrNotFound, projectUID)
		}
		return "", fmt.Errorf("task: resolve workflow instance: %w", err)
	}
	return id, nil
}

func sha256hex(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
