package taskforge

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// ProjectAccess is the effective project role plus the workspace prefix that
// the role is scoped to. Direct membership grants the whole project; a team
// grant is limited to project_teams.workspace_scope (ACL rule 5).
type ProjectAccess struct {
	Role           string `json:"role"`
	WorkspaceScope string `json:"workspace_scope,omitempty"`
	Via            string `json:"via"` // direct|team|none
}

var projectRoleRank = map[string]int{
	"reader": 1, "contributor": 2, "reviewer": 3, "admin": 4, "owner": 5,
}

// ResolveProjectAccess applies direct membership first, then team grants.
// teamUIDs may be empty; the caller is responsible for supplying all teams the
// human belongs to (including Team.spec.humanMembers, not only accessibleTeams).
func (s *Store) ResolveProjectAccess(ctx context.Context, projectUID, humanUID string, teamUIDs []string) (*ProjectAccess, error) {
	if projectUID == "" || humanUID == "" {
		return nil, fmt.Errorf("%w: project_uid and human_uid are required", ErrInvalidRequest)
	}
	var role string
	err := s.DB.QueryRowContext(ctx, `
SELECT role FROM project_members
WHERE project_uid = ? AND principal_type = 'human' AND principal_uid = ?
LIMIT 1`, projectUID, humanUID).Scan(&role)
	if err == nil {
		return &ProjectAccess{Role: role, Via: "direct"}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("taskforge: direct project role: %w", err)
	}
	if len(teamUIDs) == 0 {
		return &ProjectAccess{Role: "none", Via: "none"}, nil
	}
	placeholders := make([]string, 0, len(teamUIDs))
	args := make([]any, 0, len(teamUIDs)+1)
	args = append(args, projectUID)
	for _, team := range teamUIDs {
		if strings.TrimSpace(team) == "" {
			continue
		}
		placeholders = append(placeholders, "?")
		args = append(args, team)
	}
	if len(placeholders) == 0 {
		return &ProjectAccess{Role: "none", Via: "none"}, nil
	}
	rows, err := s.DB.QueryContext(ctx, `
SELECT access_mode, workspace_scope FROM project_teams
WHERE project_uid = ? AND team_uid IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("taskforge: team project grants: %w", err)
	}
	defer rows.Close()
	best := &ProjectAccess{Role: "none", Via: "none"}
	for rows.Next() {
		var mode, scope string
		if err := rows.Scan(&mode, &scope); err != nil {
			return nil, fmt.Errorf("taskforge: scan team grant: %w", err)
		}
		role := "reader"
		if mode == "rw" {
			role = "contributor"
		}
		if projectRoleRank[role] > projectRoleRank[best.Role] || best.Role == "none" {
			best = &ProjectAccess{Role: role, WorkspaceScope: scope, Via: "team"}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("taskforge: team project grants: %w", err)
	}
	return best, nil
}
