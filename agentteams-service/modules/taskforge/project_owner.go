package taskforge

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// CreateProjectWithOwner is the P0 project creation path: work.projects,
// owner/admin membership, owner-team grant, optional primary room and ACL
// audit all commit together in the work schema. It deliberately does not use
// the legacy CreateProject path (which remains for compatibility tests).
func (s *Store) CreateProjectWithOwner(ctx context.Context, in CreateProjectInput, ownerHumanUID string) (*Project, error) {
	if strings.TrimSpace(in.Key) == "" || strings.TrimSpace(in.Name) == "" {
		return nil, fmt.Errorf("%w: project_key and name are required", ErrInvalidRequest)
	}
	if strings.TrimSpace(ownerHumanUID) == "" {
		return nil, fmt.Errorf("%w: owner_human_uid is required", ErrInvalidRequest)
	}
	switch in.OwnerScope {
	case "team", "cross_team":
		if in.OwnerTeamID == "" {
			return nil, fmt.Errorf("%w: owner_team_id is required", ErrInvalidRequest)
		}
	case "global":
		in.OwnerTeamID = ""
	default:
		return nil, fmt.Errorf("%w: invalid owner_scope", ErrInvalidRequest)
	}
	uid := in.UID
	if uid == "" {
		generated, err := newULID()
		if err != nil {
			return nil, err
		}
		uid = generated
	}
	if !validULID(uid) {
		return nil, fmt.Errorf("%w: project_uid is not a ULID", ErrInvalidRequest)
	}
	scope := strings.TrimSpace(in.WorkspaceScope)
	if scope == "" && in.OwnerTeamID != "" {
		scope = "workstreams/" + in.OwnerTeamID + "/"
	}
	now := s.now()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("taskforge: begin: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
INSERT INTO projects (project_uid, project_key, owner_scope, owner_team_id, name, status,
  owner_type, owner_id, owner_human_uid, acl_version, workspace_scope,
  created_by_type, created_by_id, version, created_at, updated_at)
VALUES (?, ?, ?, NULLIF(?, ''), ?, 'active', 'human', ?, ?, 1, ?, ?, ?, 1, ?, ?)`,
		uid, in.Key, in.OwnerScope, in.OwnerTeamID, in.Name, ownerHumanUID, ownerHumanUID, scope,
		in.ActorType, in.ActorID, now, now); err != nil {
		if isDuplicate(err) {
			return nil, ErrConflict
		}
		return nil, fmt.Errorf("taskforge: insert project: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO project_members (project_uid, principal_type, principal_uid, role, version, created_at, updated_at)
VALUES (?, 'human', ?, 'owner', 1, ?, ?)`, uid, ownerHumanUID, now, now); err != nil {
		return nil, fmt.Errorf("taskforge: insert owner: %w", err)
	}
	if in.ActorType == "human" && in.ActorID != "" && in.ActorID != ownerHumanUID {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO project_members (project_uid, principal_type, principal_uid, role, version, created_at, updated_at)
VALUES (?, 'human', ?, 'admin', 1, ?, ?)`, uid, in.ActorID, now, now); err != nil {
			return nil, fmt.Errorf("taskforge: insert initiator admin: %w", err)
		}
	}
	if in.OwnerTeamID != "" {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO project_teams (project_uid, team_uid, workspace_scope, access_mode, version, created_at, updated_at)
VALUES (?, ?, ?, 'rw', 1, ?, ?)`, uid, in.OwnerTeamID, scope, now, now); err != nil {
			return nil, fmt.Errorf("taskforge: insert owner team: %w", err)
		}
	}
	if strings.TrimSpace(in.RoomID) != "" {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO project_rooms (room_id, project_uid, is_primary, created_at)
VALUES (?, ?, 1, ?)`, in.RoomID, uid, now); err != nil {
			return nil, fmt.Errorf("taskforge: insert primary room: %w", err)
		}
	}
	detail, _ := json.Marshal(map[string]any{
		"owner_human_uid": ownerHumanUID, "owner_team_id": in.OwnerTeamID,
		"workspace_scope": scope, "room_id": in.RoomID,
	})
	auditID, err := newULID()
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO project_acl_audit (audit_id, project_uid, actor_type, actor_id, action, subject_type, subject_id, detail_json, acl_version, created_at)
VALUES (?, ?, ?, ?, 'project.create', 'human', ?, ?, 1, ?)`,
		auditID, uid, in.ActorType, in.ActorID, ownerHumanUID, string(detail), now); err != nil {
		return nil, fmt.Errorf("taskforge: insert project ACL audit: %w", err)
	}
	if err := appendAudit(ctx, tx, in.RequestID, "project.create", "", uid, in.OwnerTeamID,
		in.ActorType, in.ActorID, 1, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("taskforge: commit project: %w", err)
	}
	return s.GetProject(ctx, uid)
}

// ProjectOwner returns owner_human_uid and acl_version for a project.
func (s *Store) ProjectOwner(ctx context.Context, uid string) (string, int64, error) {
	var owner string
	var aclVersion int64
	err := s.DB.QueryRowContext(ctx, `SELECT COALESCE(owner_human_uid,''), acl_version FROM projects WHERE project_uid = ?`, uid).
		Scan(&owner, &aclVersion)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, ErrNotFound
	}
	if err != nil {
		return "", 0, fmt.Errorf("taskforge: project owner: %w", err)
	}
	return owner, aclVersion, nil
}
