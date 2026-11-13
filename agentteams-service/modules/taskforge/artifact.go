package taskforge

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrInvalidRequest marks caller-shaped errors that map to HTTP 400.
var ErrInvalidRequest = errors.New("taskforge: invalid request")

type Artifact struct {
	ID               string          `json:"artifact_id"`
	TaskID           string          `json:"task_id"`
	Name             string          `json:"name"`
	ObjectKey        string          `json:"object_key"`
	SHA256           string          `json:"sha256"`
	Size             int64           `json:"size"`
	Version          int64           `json:"version"`
	ContentType      string          `json:"content_type,omitempty"`
	Source           string          `json:"source"`
	RegisteredByType string          `json:"registered_by_type,omitempty"`
	RegisteredByID   string          `json:"registered_by_id,omitempty"`
	ContentRef       json.RawMessage `json:"content_ref,omitempty"`
	CreatedAt        time.Time       `json:"created_at"`
}

type AddArtifactInput struct {
	TaskID      string
	Name        string
	ObjectKey   string
	SHA256      string
	Size        int64
	ContentType string
	ActorType   string
	ActorID     string
	RequestID   string
	ContentRef  json.RawMessage
}

// AddArtifact registers an immutable object reference. The version is
// per-object-key (schema unique key), so re-registering the same key creates
// the next version rather than overwriting history.
func (s *Store) AddArtifact(ctx context.Context, in AddArtifactInput) (*Artifact, error) {
	if strings.TrimSpace(in.Name) == "" || strings.TrimSpace(in.ObjectKey) == "" {
		return nil, fmt.Errorf("%w: name and object_key are required", ErrInvalidRequest)
	}
	if len(in.SHA256) != 64 {
		return nil, fmt.Errorf("%w: sha256 must be 64 hex chars", ErrInvalidRequest)
	}
	if _, err := hex.DecodeString(in.SHA256); err != nil {
		return nil, fmt.Errorf("%w: sha256 must be hex", ErrInvalidRequest)
	}
	if in.Size < 0 {
		return nil, fmt.Errorf("%w: size must be >= 0", ErrInvalidRequest)
	}
	now := s.now()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("taskforge: begin: %w", err)
	}
	defer tx.Rollback()

	var projectUID, teamID string
	err = tx.QueryRowContext(ctx,
		"SELECT project_uid, COALESCE(executing_team_id,'') FROM tasks WHERE id = ? FOR UPDATE", in.TaskID).
		Scan(&projectUID, &teamID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("taskforge: lock task for artifact: %w", err)
	}
	var version int64
	if err := tx.QueryRowContext(ctx,
		"SELECT COALESCE(MAX(version),0)+1 FROM task_artifacts WHERE object_key = ?", in.ObjectKey).Scan(&version); err != nil {
		return nil, fmt.Errorf("taskforge: artifact version: %w", err)
	}
	artifactID, err := newID("art-")
	if err != nil {
		return nil, err
	}
	artifact := &Artifact{
		ID: artifactID, TaskID: in.TaskID, Name: in.Name, ObjectKey: in.ObjectKey,
		SHA256: in.SHA256, Size: in.Size, Version: version,
		ContentType: in.ContentType, Source: "worker",
		RegisteredByType: in.ActorType, RegisteredByID: in.ActorID, CreatedAt: now,
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO task_artifacts (artifact_id, task_id, team_uid, project_uid, name, object_key, sha256, size, version,
                            content_type, source, registered_by_type, registered_by_id, content_ref_json, created_at)
VALUES (?, ?, NULLIF(?, ''), NULLIF(?, ''), ?, ?, ?, ?, ?, NULLIF(?, ''), 'worker', NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''), ?)`,
		artifact.ID, artifact.TaskID, teamID, projectUID, artifact.Name, artifact.ObjectKey,
		artifact.SHA256, artifact.Size, artifact.Version, artifact.ContentType,
		artifact.RegisteredByType, artifact.RegisteredByID, rawJSON(in.ContentRef), now); err != nil {
		return nil, fmt.Errorf("taskforge: insert artifact: %w", err)
	}
	if err := appendAudit(ctx, tx, in.RequestID, "task.artifact.add", in.TaskID, projectUID, teamID,
		in.ActorType, in.ActorID, version, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("taskforge: commit: %w", err)
	}
	return artifact, nil
}

func (s *Store) ListArtifacts(ctx context.Context, taskID string, limit int) ([]*Artifact, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	rows, err := s.DB.QueryContext(ctx, `
SELECT artifact_id, task_id, name, object_key, sha256, size, version, COALESCE(content_type,''),
       source, COALESCE(registered_by_type,''), COALESCE(registered_by_id,''), content_ref_json, created_at
FROM task_artifacts WHERE task_id = ? ORDER BY created_at DESC, artifact_id ASC LIMIT ?`, taskID, limit)
	if err != nil {
		return nil, fmt.Errorf("taskforge: list artifacts: %w", err)
	}
	defer rows.Close()
	var out []*Artifact
	for rows.Next() {
		artifact := &Artifact{}
		var contentRef []byte
		if err := rows.Scan(&artifact.ID, &artifact.TaskID, &artifact.Name, &artifact.ObjectKey,
			&artifact.SHA256, &artifact.Size, &artifact.Version, &artifact.ContentType,
			&artifact.Source, &artifact.RegisteredByType, &artifact.RegisteredByID, &contentRef, &artifact.CreatedAt); err != nil {
			return nil, fmt.Errorf("taskforge: scan artifact: %w", err)
		}
		if len(contentRef) > 0 {
			artifact.ContentRef = json.RawMessage(contentRef)
		}
		out = append(out, artifact)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("taskforge: list artifacts: %w", err)
	}
	return out, nil
}
