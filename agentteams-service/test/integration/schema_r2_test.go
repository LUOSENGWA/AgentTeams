//go:build integration

package integration

import (
	"context"
	"strings"
	"testing"
	"time"
)

// TestR2Schema applies the R2 res schema slice to a real engine and pins the
// constraints the ACL design depends on: unique team slug, one owner team per
// project, one owner member per project, one primary room per project, and
// the project_acl view. It runs on MySQL 8 and seekdb.
func TestR2Schema(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	now := time.Now().UTC()

	for _, table := range []string{"teams", "project_teams", "project_members", "project_acl_audit", "project_rooms", "team_rooms"} {
		var n int
		err := h.res.QueryRow("SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = DATABASE() AND table_name = ?", table).Scan(&n)
		if err != nil || n != 1 {
			t.Fatalf("table %s: n=%d err=%v", table, n, err)
		}
	}
	var views int
	if err := h.res.QueryRow("SELECT COUNT(*) FROM information_schema.views WHERE table_schema = DATABASE() AND table_name = 'project_acl'").Scan(&views); err != nil || views != 1 {
		t.Fatalf("project_acl view: n=%d err=%v", views, err)
	}
	var col int
	if err := h.res.QueryRow("SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = DATABASE() AND table_name = 'project_teams' AND column_name IN ('workspace_scope','access_mode','owner_team_flag')").Scan(&col); err != nil || col != 3 {
		t.Fatalf("project_teams ACL columns: n=%d err=%v", col, err)
	}

	exec := func(q string, args ...any) error {
		_, err := h.res.ExecContext(ctx, q, args...)
		return err
	}
	// Keep the test repeatable on the same database.
	for _, q := range []string{
		"DELETE FROM team_rooms", "DELETE FROM project_rooms", "DELETE FROM project_acl_audit",
		"DELETE FROM project_members", "DELETE FROM project_teams", "DELETE FROM teams",
	} {
		if _, err := h.res.ExecContext(ctx, q); err != nil {
			t.Fatalf("cleanup %q: %v", q, err)
		}
	}
	if err := exec("INSERT INTO teams (team_uid, team_slug, display_name, status, created_at, updated_at) VALUES (?, ?, ?, 'active', ?, ?)",
		"01TEAM0000000000000000001", "alpha", "Alpha", now, now); err != nil {
		t.Fatalf("insert team: %v", err)
	}
	if err := exec("INSERT INTO teams (team_uid, team_slug, status, created_at, updated_at) VALUES (?, ?, 'active', ?, ?)",
		"01TEAM0000000000000000002", "alpha", now, now); err == nil || !strings.Contains(err.Error(), "1062") {
		t.Fatalf("duplicate team_slug = %v, want unique violation", err)
	}

	if err := exec("INSERT INTO project_teams (project_uid, team_uid, role, workspace_scope, access_mode, granted_by_type, granted_by_uid, granted_at) VALUES (?, ?, 'owner', 'workstreams/a/', 'rw', 'human', ?, ?)",
		"01PROJ000000000000000001", "01TEAM0000000000000000001", "01HUMAN00000000000000001", now); err != nil {
		t.Fatalf("insert owner team: %v", err)
	}
	if err := exec("INSERT INTO project_teams (project_uid, team_uid, role, access_mode, granted_by_type, granted_by_uid, granted_at) VALUES (?, ?, 'participant', 'ro', 'system', '', ?)",
		"01PROJ000000000000000001", "01TEAM0000000000000000002", now); err != nil {
		t.Fatalf("insert participant team: %v", err)
	}
	if err := exec("INSERT INTO project_teams (project_uid, team_uid, role, granted_by_type, granted_by_uid, granted_at) VALUES (?, ?, 'owner', 'system', '', ?)",
		"01PROJ000000000000000001", "01TEAM0000000000000000002", now); err == nil {
		t.Fatalf("second owner team accepted, want unique violation")
	}

	if err := exec("INSERT INTO project_members (project_uid, principal_type, principal_uid, role, granted_by_type, granted_by_uid, granted_at) VALUES (?, 'human', ?, 'owner', 'human', ?, ?)",
		"01PROJ000000000000000001", "01HUMAN00000000000000001", "01HUMAN00000000000000001", now); err != nil {
		t.Fatalf("insert owner member: %v", err)
	}
	if err := exec("INSERT INTO project_members (project_uid, principal_type, principal_uid, role, granted_by_type, granted_by_uid, granted_at) VALUES (?, 'human', ?, 'reviewer', 'human', ?, ?)",
		"01PROJ000000000000000001", "01HUMAN00000000000000002", "01HUMAN00000000000000001", now); err != nil {
		t.Fatalf("insert reviewer: %v", err)
	}
	if err := exec("INSERT INTO project_members (project_uid, principal_type, principal_uid, role, granted_by_type, granted_by_uid, granted_at) VALUES (?, 'human', ?, 'owner', 'human', ?, ?)",
		"01PROJ000000000000000001", "01HUMAN00000000000000002", "01HUMAN00000000000000001", now); err == nil {
		t.Fatalf("second owner member accepted, want unique violation")
	}

	var aclRows int
	if err := h.res.QueryRow("SELECT COUNT(*) FROM project_acl WHERE project_uid = ?", "01PROJ000000000000000001").Scan(&aclRows); err != nil {
		t.Fatalf("project_acl: %v", err)
	}
	if aclRows != 4 {
		t.Fatalf("project_acl rows = %d, want 4", aclRows)
	}

	if err := exec("INSERT INTO project_rooms (room_id, project_uid, role, is_primary, created_at) VALUES ('!r1:mx', ?, 'project', 1, ?)",
		"01PROJ000000000000000001", now); err != nil {
		t.Fatalf("insert primary room: %v", err)
	}
	if err := exec("INSERT INTO project_rooms (room_id, project_uid, role, is_primary, created_at) VALUES ('!r2:mx', ?, 'task', 1, ?)",
		"01PROJ000000000000000001", now); err == nil {
		t.Fatalf("second primary room accepted, want unique violation")
	}
	if err := exec("INSERT INTO project_rooms (room_id, project_uid, role, is_primary, created_at) VALUES ('!r3:mx', ?, 'task', 0, ?)",
		"01PROJ000000000000000001", now); err != nil {
		t.Fatalf("insert non-primary room: %v", err)
	}
	if err := exec("INSERT INTO team_rooms (team_uid, room_id, role, created_at) VALUES (?, '!t1:mx', 'team', ?)",
		"01TEAM0000000000000000001", now); err != nil {
		t.Fatalf("insert team room: %v", err)
	}
}
