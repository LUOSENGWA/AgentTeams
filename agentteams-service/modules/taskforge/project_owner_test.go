//go:build integration

package taskforge

import (
	"context"
	"testing"
	"time"
)

func TestCreateProjectWithOwner(t *testing.T) {
	store, db := tempStore(t)
	ctx := context.Background()
	store.Now = func() time.Time { return time.Date(2026, 11, 13, 20, 0, 0, 0, time.UTC) }
	const team = "01TEAMPROJECTOWNER00000001"
	const owner = "01HUMANPROJECTOWNER0000001"
	p, err := store.CreateProjectWithOwner(ctx, CreateProjectInput{
		UID: "01PRJCTWNR0000000000000000", Key: "owner-proj", OwnerScope: "team",
		OwnerTeamID: team, Name: "Owner Project", RoomID: "!room:matrix.local",
		ActorType: "human", ActorID: "01HUMANINITIATOR000000001", RequestID: "req-project-owner",
	}, owner)
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	if p.OwnerHumanUID != owner || p.OwnerType != "human" || p.ACLVersion != 1 || p.WorkspaceScope == "" {
		t.Fatalf("project = %+v", p)
	}
	var owners, admins, teams, rooms, audits int
	memberRows, err := db.Query("SELECT role FROM project_members WHERE project_uid = ?", p.UID)
	if err != nil {
		t.Fatal(err)
	}
	for memberRows.Next() {
		var role string
		if err := memberRows.Scan(&role); err != nil {
			t.Fatal(err)
		}
		switch role {
		case "owner":
			owners++
		case "admin":
			admins++
		}
	}
	if err := memberRows.Err(); err != nil {
		t.Fatal(err)
	}
	_ = memberRows.Close()
	if err := db.QueryRow("SELECT COUNT(*) FROM project_teams WHERE project_uid = ?", p.UID).Scan(&teams); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM project_rooms WHERE project_uid = ? AND is_primary=1", p.UID).Scan(&rooms); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM project_acl_audit WHERE project_uid = ?", p.UID).Scan(&audits); err != nil {
		t.Fatal(err)
	}
	if owners != 1 || admins != 1 || teams != 1 || rooms != 1 || audits != 1 {
		t.Fatalf("acl rows = owner:%d admin:%d teams:%d rooms:%d audits:%d", owners, admins, teams, rooms, audits)
	}
	if _, err := store.CreateProjectWithOwner(ctx, CreateProjectInput{
		Key: "no-owner", OwnerScope: "global", Name: "No Owner", ActorType: "human", ActorID: "h1",
	}, ""); err == nil {
		t.Fatal("empty owner must fail")
	}
}
