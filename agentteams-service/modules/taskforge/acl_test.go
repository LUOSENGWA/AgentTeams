//go:build integration

package taskforge

import (
	"context"
	"testing"
	"time"
)

func TestResolveProjectAccess(t *testing.T) {
	store, _ := tempStore(t)
	ctx := context.Background()
	store.Now = func() time.Time { return time.Date(2026, 11, 13, 21, 0, 0, 0, time.UTC) }
	const project = "01PRJCTACC0000000000000001"
	const owner = "01HUMANACLOWNER00000000001"
	const team = "01TEAMACL00000000000000001"
	if _, err := store.CreateProjectWithOwner(ctx, CreateProjectInput{
		UID: project, Key: "acl", OwnerScope: "team", OwnerTeamID: team, Name: "ACL",
		ActorType: "human", ActorID: owner,
	}, owner); err != nil {
		t.Fatalf("create: %v", err)
	}
	got, err := store.ResolveProjectAccess(ctx, project, owner, nil)
	if err != nil || got.Role != "owner" || got.Via != "direct" {
		t.Fatalf("owner access = %+v err=%v", got, err)
	}
	got, err = store.ResolveProjectAccess(ctx, project, "01HUMANTEAMMEMBER000000001", []string{team})
	if err != nil || got.Role != "contributor" || got.Via != "team" || got.WorkspaceScope == "" {
		t.Fatalf("team access = %+v err=%v", got, err)
	}
	if _, err := store.DB.Exec(`INSERT INTO project_members (project_uid, principal_type, principal_uid, role, version, created_at, updated_at)
VALUES (?, 'human', ?, 'reader', 1, ?, ?)`, project, "01HUMANTEAMMEMBER000000001", store.Now(), store.Now()); err != nil {
		t.Fatalf("insert direct reader: %v", err)
	}
	got, err = store.ResolveProjectAccess(ctx, project, "01HUMANTEAMMEMBER000000001", []string{team})
	if err != nil || got.Role != "reader" || got.Via != "direct" {
		t.Fatalf("direct override = %+v err=%v", got, err)
	}
	got, err = store.ResolveProjectAccess(ctx, project, "01HUMANOUTSIDER00000000001", []string{"01TEAMXTHR0000000000000001"})
	if err != nil || got.Role != "none" {
		t.Fatalf("outsider = %+v err=%v", got, err)
	}
}
