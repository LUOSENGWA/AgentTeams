package task

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"
)

var sha256Pattern = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

// ArtifactInput is the body of POST /tasks/{id}/artifacts (21 §4.2).
type ArtifactInput struct {
	Name        string `json:"name"`
	ObjectKey   string `json:"object_key"`
	ContentType string `json:"content_type"`
	Sha256      string `json:"sha256"`
	Size        int64  `json:"size"`
}

// RegisterArtifact validates and stores one artifact reference (sha256 is
// mandatory per the contract; bytes stay in object storage).
func (s *Store) RegisterArtifact(ctx context.Context, taskID string, in ArtifactInput, a Actor) (*Artifact, error) {
	t, err := s.Get(ctx, taskID)
	if err != nil {
		return nil, err
	}
	in.Name = strings.TrimSpace(in.Name)
	in.ObjectKey = strings.TrimSpace(in.ObjectKey)
	in.Sha256 = strings.ToLower(strings.TrimSpace(in.Sha256))
	if in.Name == "" {
		return nil, fmt.Errorf("%w: name is required", ErrArtifactInvalid)
	}
	if strings.HasPrefix(in.ObjectKey, "/") || strings.Contains(in.ObjectKey, "..") || strings.TrimSpace(in.ObjectKey) == "" {
		return nil, fmt.Errorf("%w: object_key must be a relative safe key", ErrArtifactInvalid)
	}
	if !sha256Pattern.MatchString(in.Sha256) {
		return nil, fmt.Errorf("%w: sha256 must be 64 hex characters", ErrArtifactInvalid)
	}
	if in.Size < 0 {
		return nil, fmt.Errorf("%w: size must be >= 0", ErrArtifactInvalid)
	}
	now := s.now()
	a2 := &Artifact{ArtifactID: NewID(), Name: in.Name, ObjectKey: in.ObjectKey, Size: in.Size, Version: 1, Sha256: in.Sha256, CreatedAt: now}
	err = s.withTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO task_artifacts (artifact_id, task_id, team_uid, project_uid, name, object_key, size, version, sha256, content_type, source, registered_by_type, registered_by_id, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, 1, ?, ?, 'worker', ?, ?, ?)",
			a2.ArtifactID, taskID, nullStr(t.ExecutingTeamID), t.ProjectUID, in.Name, in.ObjectKey, in.Size, in.Sha256, nullStr(in.ContentType), a.ActorTypeOrSystem(), nullStr(a.ID), now); err != nil {
			return fmt.Errorf("task: register artifact: %w", err)
		}
		if err := insertEvent(ctx, tx, t, t.Status, t.Status, "task.artifact_registered", Action("artifact.register"), a, "", now); err != nil {
			return err
		}
		return auditRecord(ctx, tx, t, a, "task.artifact.register", now)
	})
	if err != nil {
		return nil, err
	}
	return a2, nil
}
