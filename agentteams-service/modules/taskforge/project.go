package taskforge

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrConflict means a unique key already exists (project key, etc.).
var ErrConflict = errors.New("taskforge: conflict")

// Project is the work.projects read model.
type Project struct {
	UID            string    `json:"project_uid"`
	Key            string    `json:"project_key"`
	OwnerScope     string    `json:"owner_scope"`
	OwnerTeamID    string    `json:"owner_team_id,omitempty"`
	Name           string    `json:"name"`
	Status         string    `json:"status"`
	OwnerType      string    `json:"owner_type,omitempty"`
	OwnerID        string    `json:"owner_id,omitempty"`
	OwnerHumanUID  string    `json:"owner_human_uid,omitempty"`
	ACLVersion     int64     `json:"acl_version"`
	WorkspaceScope string    `json:"workspace_scope,omitempty"`
	Version        int64     `json:"version"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type CreateProjectInput struct {
	UID            string
	Key            string
	OwnerScope     string
	OwnerTeamID    string
	Name           string
	OwnerType      string
	OwnerID        string
	OwnerHumanUID  string
	RoomID         string
	WorkspaceScope string
	ActorType      string
	ActorID        string
	RequestID      string
}

const ulidAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// newULID returns a 26-char Crockford base32 ULID (48-bit ms + 80 random).
func newULID() (string, error) {
	var raw [16]byte
	ms := uint64(time.Now().UnixMilli())
	for i := 5; i >= 0; i-- {
		raw[i] = byte(ms)
		ms >>= 8
	}
	if _, err := rand.Read(raw[6:]); err != nil {
		return "", err
	}
	var out [26]byte
	for i := 0; i < 26; i++ {
		var value byte
		for j := 0; j < 5; j++ {
			bit := i*5 + j - 2
			value <<= 1
			if bit >= 0 && bit < 128 {
				value |= (raw[bit/8] >> (7 - bit%8)) & 1
			}
		}
		out[i] = ulidAlphabet[value]
	}
	return string(out[:]), nil
}

func validULID(value string) bool {
	if len(value) != 26 {
		return false
	}
	for i := 0; i < len(value); i++ {
		if !strings.ContainsRune(ulidAlphabet, rune(value[i])) {
			return false
		}
	}
	return true
}

// CreateProject validates the owner scope and inserts one project plus an
// audit row in the same transaction.
func (s *Store) CreateProject(ctx context.Context, in CreateProjectInput) (*Project, error) {
	if strings.TrimSpace(in.Key) == "" || strings.TrimSpace(in.Name) == "" {
		return nil, errors.New("taskforge: project_key and name are required")
	}
	switch in.OwnerScope {
	case "team", "cross_team":
		if in.OwnerTeamID == "" {
			return nil, errors.New("taskforge: owner_team_id is required for team/cross_team")
		}
	case "global":
		in.OwnerTeamID = ""
	default:
		return nil, fmt.Errorf("taskforge: invalid owner_scope %q", in.OwnerScope)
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
		return nil, fmt.Errorf("taskforge: project_uid %q is not a ULID", uid)
	}
	now := s.now()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("taskforge: begin: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `
INSERT INTO projects (project_uid, project_key, owner_scope, owner_team_id, name, status,
                      owner_type, owner_id, created_by_type, created_by_id, version, created_at, updated_at)
VALUES (?, ?, ?, NULLIF(?, ''), ?, 'active', NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''), 1, ?, ?)`,
		uid, in.Key, in.OwnerScope, in.OwnerTeamID, in.Name, in.OwnerType, in.OwnerID,
		in.ActorType, in.ActorID, now, now); err != nil {
		if isDuplicate(err) {
			return nil, ErrConflict
		}
		return nil, fmt.Errorf("taskforge: insert project: %w", err)
	}
	if err := appendAudit(ctx, tx, in.RequestID, "project.create", "", uid, in.OwnerTeamID,
		in.ActorType, in.ActorID, 1, now); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("taskforge: commit: %w", err)
	}
	return s.GetProject(ctx, uid)
}

func (s *Store) GetProject(ctx context.Context, uid string) (*Project, error) {
	project := &Project{}
	err := s.DB.QueryRowContext(ctx, `
SELECT project_uid, project_key, owner_scope, COALESCE(owner_team_id,''), name, status,
       COALESCE(owner_type,''), COALESCE(owner_id,''), COALESCE(owner_human_uid,''), acl_version, workspace_scope, version, created_at, updated_at
FROM projects WHERE project_uid = ?`, uid).
		Scan(&project.UID, &project.Key, &project.OwnerScope, &project.OwnerTeamID, &project.Name,
			&project.Status, &project.OwnerType, &project.OwnerID, &project.OwnerHumanUID, &project.ACLVersion, &project.WorkspaceScope, &project.Version,
			&project.CreatedAt, &project.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("taskforge: get project: %w", err)
	}
	return project, nil
}

func (s *Store) ListProjects(ctx context.Context, ownerTeamID, status string, limit int) ([]*Project, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	query := `
SELECT project_uid, project_key, owner_scope, COALESCE(owner_team_id,''), name, status,
       COALESCE(owner_type,''), COALESCE(owner_id,''), COALESCE(owner_human_uid,''), acl_version, workspace_scope, version, created_at, updated_at
FROM projects WHERE 1=1`
	args := []any{}
	if ownerTeamID != "" {
		query += " AND owner_team_id = ?"
		args = append(args, ownerTeamID)
	}
	if status != "" {
		query += " AND status = ?"
		args = append(args, status)
	}
	query += " ORDER BY updated_at DESC, project_uid ASC LIMIT ?"
	args = append(args, limit)
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("taskforge: list projects: %w", err)
	}
	defer rows.Close()
	var out []*Project
	for rows.Next() {
		project := &Project{}
		if err := rows.Scan(&project.UID, &project.Key, &project.OwnerScope, &project.OwnerTeamID,
			&project.Name, &project.Status, &project.OwnerType, &project.OwnerID,
			&project.OwnerHumanUID, &project.ACLVersion, &project.WorkspaceScope,
			&project.Version, &project.CreatedAt, &project.UpdatedAt); err != nil {
			return nil, fmt.Errorf("taskforge: scan project: %w", err)
		}
		out = append(out, project)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("taskforge: list projects: %w", err)
	}
	return out, nil
}

func isDuplicate(err error) bool {
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "duplicate") || strings.Contains(message, "1062")
}
