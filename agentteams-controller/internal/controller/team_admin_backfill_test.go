package controller

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	v1beta1 "github.com/agentscope-ai/AgentTeams/agentteams-controller/api/v1beta1"
)

func TestBackfillLegacyTeamAdminUsesConfiguredSystemAdmin(t *testing.T) {
	systemAdmin := &v1beta1.Human{
		ObjectMeta: metav1.ObjectMeta{
			Name:   "admin",
			Labels: map[string]string{v1beta1.LabelSystemAdmin: "true"},
		},
		Spec: v1beta1.HumanSpec{
			DisplayName:     "Admin",
			Username:        "admin",
			PermissionLevel: 1,
		},
		Status: v1beta1.HumanStatus{MatrixUserID: "@admin:matrix.local"},
	}
	team := &v1beta1.Team{
		ObjectMeta: metav1.ObjectMeta{Name: "legacy"},
		Spec:       v1beta1.TeamSpec{WorkerMembers: []v1beta1.TeamWorkerRef{{Name: "lead", Role: "team_leader"}}},
	}
	c := newTeamTestClient(t, systemAdmin, team)
	r := &TeamReconciler{Client: c, SystemAdminUser: "admin"}

	updated, err := r.backfillLegacyTeamAdmin(context.Background(), team)
	if err != nil {
		t.Fatalf("backfill: %v", err)
	}
	if !updated {
		t.Fatal("expected legacy team to be updated")
	}
	var got v1beta1.Team
	if err := c.Get(context.Background(), client.ObjectKey{Name: "legacy"}, &got); err != nil {
		t.Fatalf("get updated team: %v", err)
	}
	if got.Spec.Admin == nil || got.Spec.Admin.Name != "admin" || got.Spec.Admin.MatrixUserID != "@admin:matrix.local" {
		t.Fatalf("admin not backfilled: %+v", got.Spec.Admin)
	}
}

func TestBackfillLegacyTeamAdminSkipsWhenAdminPresentOrUserMissing(t *testing.T) {
	systemAdmin := &v1beta1.Human{
		ObjectMeta: metav1.ObjectMeta{
			Name:   "admin",
			Labels: map[string]string{v1beta1.LabelSystemAdmin: "true"},
		},
		Spec:   v1beta1.HumanSpec{DisplayName: "Admin", PermissionLevel: 1},
		Status: v1beta1.HumanStatus{MatrixUserID: "@admin:matrix.local"},
	}
	withAdmin := &v1beta1.Team{
		ObjectMeta: metav1.ObjectMeta{Name: "with-admin"},
		Spec: v1beta1.TeamSpec{
			Admin:         &v1beta1.TeamAdminSpec{Name: "owner", MatrixUserID: "@owner:matrix.local"},
			WorkerMembers: []v1beta1.TeamWorkerRef{{Name: "lead", Role: "team_leader"}},
		},
	}
	legacy := &v1beta1.Team{
		ObjectMeta: metav1.ObjectMeta{Name: "legacy"},
		Spec:       v1beta1.TeamSpec{WorkerMembers: []v1beta1.TeamWorkerRef{{Name: "lead", Role: "team_leader"}}},
	}
	c := newTeamTestClient(t, systemAdmin, withAdmin, legacy)

	for _, tc := range []struct {
		name  string
		team  *v1beta1.Team
		admin string
	}{
		{"admin already present", withAdmin, "admin"},
		{"system admin not configured", legacy, ""},
		{"system admin not found", legacy, "nobody"},
	} {
		r := &TeamReconciler{Client: c, SystemAdminUser: tc.admin}
		updated, err := r.backfillLegacyTeamAdmin(context.Background(), tc.team)
		if err != nil {
			t.Fatalf("%s: backfill: %v", tc.name, err)
		}
		if updated {
			t.Fatalf("%s: unexpected update", tc.name)
		}
	}
}
