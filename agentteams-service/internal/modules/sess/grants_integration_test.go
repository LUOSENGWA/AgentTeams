package sess

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	kdb "github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/db"
)

// TestIntegrationSessionGrants exercises session_grants against a real
// MySQL 8 instance when AGENTTEAMS_TEST_SESS_DSN is set: grant/revoke
// idempotency, revive after revocation, expiry/revoked filtering in
// HasGrant, and Policy fail-closed behaviour through the real Store
// (not a fake checker). CI without a DB server skips it.
func TestIntegrationSessionGrants(t *testing.T) {
	dsn := os.Getenv("AGENTTEAMS_TEST_SESS_DSN")
	if dsn == "" {
		t.Skip("AGENTTEAMS_TEST_SESS_DSN not set")
	}
	ctx := context.Background()
	sqlDB, err := kdb.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open sess DSN: %v", err)
	}
	defer sqlDB.Close()
	applySessMigrations(t, sqlDB)

	unique := fmt.Sprintf("%d", time.Now().UnixNano())
	now := time.Date(2026, 12, 28, 3, 0, 0, 0, time.UTC)
	store := &Store{DB: sqlDB, Now: func() time.Time { return now }}

	gen := int64(1)
	fence := Fence{Runtime: "dsh", InstanceID: "inst-1", ProcessID: "proc-7", Generation: &gen}
	sess, isNew, err := store.CreateSession(ctx, CreateSessionInput{
		WorkKey: "grant-" + unique, WorkKind: "task", WorkerIdentity: "itest-worker-" + unique,
		TaskID: "task-1", TeamID: "team-1", Fence: &fence,
	})
	if err != nil || !isNew {
		t.Fatalf("create session: created=%v err=%v", isNew, err)
	}

	// Validation: only reader role, human/team subjects, future expiry.
	if _, _, err := store.GrantSession(ctx, sess.SessionID, GrantInput{SubjectType: "human", SubjectID: "alice", Role: "writer", GrantedBy: "lead"}); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("writer role err = %v, want ErrInvalidGrant", err)
	}
	if _, _, err := store.GrantSession(ctx, sess.SessionID, GrantInput{SubjectType: "agent", SubjectID: "w1", GrantedBy: "lead"}); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("agent subject err = %v, want ErrInvalidGrant", err)
	}
	past := now.Add(-time.Hour)
	if _, _, err := store.GrantSession(ctx, sess.SessionID, GrantInput{SubjectType: "human", SubjectID: "alice", GrantedBy: "lead", ExpiresAt: &past}); !errors.Is(err, ErrInvalidGrant) {
		t.Fatalf("past expiry err = %v, want ErrInvalidGrant", err)
	}

	// Grant to a human: first call creates, second is an idempotent no-op.
	grant, created, err := store.GrantSession(ctx, sess.SessionID, GrantInput{SubjectType: "human", SubjectID: "alice", GrantedBy: "lead"})
	if err != nil || !created {
		t.Fatalf("first grant: created=%v err=%v", created, err)
	}
	again, created2, err := store.GrantSession(ctx, sess.SessionID, GrantInput{SubjectType: "human", SubjectID: "human:alice", GrantedBy: "lead"})
	if err != nil || created2 || again.GrantID != grant.GrantID {
		t.Fatalf("idempotent grant: created=%v id=%s want %s err=%v", created2, again.GrantID, grant.GrantID, err)
	}
	if ok, err := store.HasGrant(ctx, Caller{Role: "human", Username: "alice"}, sess.SessionID); err != nil || !ok {
		t.Fatalf("HasGrant human alias: ok=%v err=%v", ok, err)
	}
	// A grant keyed by the full MXID spelling matches MatrixUserID alone
	// (aliasMatch strips only the human:/agent:/team:/worker: prefixes).
	if _, created, err := store.GrantSession(ctx, sess.SessionID, GrantInput{SubjectType: "human", SubjectID: "@alice:local", GrantedBy: "lead"}); err != nil || !created {
		t.Fatalf("mxid grant: created=%v err=%v", created, err)
	}
	if ok, err := store.HasGrant(ctx, Caller{Role: "human", MatrixUserID: "@alice:local"}, sess.SessionID); err != nil || !ok {
		t.Fatalf("HasGrant human mxid alias: ok=%v err=%v", ok, err)
	}
	if ok, err := store.HasGrant(ctx, Caller{Role: "human", Username: "mallory"}, sess.SessionID); err != nil || ok {
		t.Fatalf("HasGrant stranger: ok=%v err=%v", ok, err)
	}

	// Grant to a team: caller membership matches via team: alias.
	if _, created, err := store.GrantSession(ctx, sess.SessionID, GrantInput{SubjectType: "team", SubjectID: "team-alpha", GrantedBy: "lead"}); err != nil || !created {
		t.Fatalf("team grant: created=%v err=%v", created, err)
	}
	if ok, err := store.HasGrant(ctx, Caller{Role: "human", Teams: []string{"team:team-alpha"}}, sess.SessionID); err != nil || !ok {
		t.Fatalf("HasGrant team: ok=%v err=%v", ok, err)
	}
	if ok, err := store.HasGrant(ctx, Caller{Role: "human", Teams: []string{"team:other"}}, sess.SessionID); err != nil || ok {
		t.Fatalf("HasGrant non-member team: ok=%v err=%v", ok, err)
	}

	// Policy with the real store as GrantChecker: grant admits, stranger
	// is denied, and the decision goes through HasGrant (no fakes).
	policy := Policy{Grants: store}
	if ok, err := policy.CanRead(ctx, Caller{Role: "human", Username: "alice"}, sess); err != nil || !ok {
		t.Fatalf("Policy grant read: ok=%v err=%v", ok, err)
	}
	if ok, err := policy.CanRead(ctx, Caller{Role: "human", Username: "mallory"}, sess); err != nil || ok {
		t.Fatalf("Policy stranger read: ok=%v err=%v", ok, err)
	}

	// Revoke is idempotent; a revoked grant no longer admits.
	revoked, didRevoke, err := store.RevokeGrant(ctx, grant.GrantID)
	if err != nil || !didRevoke || revoked.RevokedAt == nil {
		t.Fatalf("revoke: did=%v revoked_at=%v err=%v", didRevoke, revoked.RevokedAt, err)
	}
	againRevoked, didRevoke2, err := store.RevokeGrant(ctx, grant.GrantID)
	if err != nil || didRevoke2 || againRevoked.RevokedAt == nil {
		t.Fatalf("idempotent revoke: did=%v err=%v", didRevoke2, err)
	}
	if ok, err := store.HasGrant(ctx, Caller{Role: "human", Username: "alice"}, sess.SessionID); err != nil || ok {
		t.Fatalf("HasGrant after revoke: ok=%v err=%v", ok, err)
	}
	if _, _, err := store.RevokeGrant(ctx, "gr_missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoke missing err = %v, want ErrNotFound", err)
	}

	// Re-granting a revoked row revives it (created=false, new granted_by,
	// revoked_at cleared) and read access returns.
	future := now.Add(2 * time.Hour)
	revived, created3, err := store.GrantSession(ctx, sess.SessionID, GrantInput{SubjectType: "human", SubjectID: "alice", GrantedBy: "manager-2", ExpiresAt: &future})
	if err != nil || created3 || revived.GrantID != grant.GrantID || revived.RevokedAt != nil || revived.GrantedBy != "manager-2" {
		t.Fatalf("revive: created=%v grant=%+v err=%v", created3, revived, err)
	}
	if ok, err := store.HasGrant(ctx, Caller{Role: "human", Username: "alice"}, sess.SessionID); err != nil || !ok {
		t.Fatalf("HasGrant after revive: ok=%v err=%v", ok, err)
	}

	// Expiry: once the clock passes expires_at the grant stops admitting.
	now = future.Add(time.Minute)
	if ok, err := store.HasGrant(ctx, Caller{Role: "human", Username: "alice"}, sess.SessionID); err != nil || ok {
		t.Fatalf("HasGrant after expiry: ok=%v err=%v", ok, err)
	}
	if ok, err := policy.CanRead(ctx, Caller{Role: "human", Username: "alice"}, sess); err != nil || ok {
		t.Fatalf("Policy after expiry: ok=%v err=%v", ok, err)
	}
	now = future.Add(-time.Minute) // restore: still valid

	// Grants on a deleted session are rejected.
	ended, _, err := store.CreateSession(ctx, CreateSessionInput{
		WorkKey: "grant-del-" + unique, WorkKind: "message", WorkerIdentity: "itest-worker-" + unique, Fence: &fence,
	})
	if err != nil {
		t.Fatalf("create deletable session: %v", err)
	}
	if err := store.SoftDeleteSession(ctx, ended.SessionID, "admin", "grant test"); err != nil {
		t.Fatalf("soft delete: %v", err)
	}
	if _, _, err := store.GrantSession(ctx, ended.SessionID, GrantInput{SubjectType: "human", SubjectID: "alice", GrantedBy: "lead"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("grant on deleted session err = %v, want ErrNotFound", err)
	}

	// Fail-closed: a store whose DB is closed makes HasGrant error, and
	// Policy propagates the error instead of granting access.
	deadDB, err := kdb.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open dead DSN: %v", err)
	}
	deadStore := &Store{DB: deadDB, Now: func() time.Time { return now }}
	if err := deadDB.Close(); err != nil {
		t.Fatalf("close dead DB: %v", err)
	}
	if ok, err := deadStore.HasGrant(ctx, Caller{Role: "human", Username: "alice"}, sess.SessionID); ok || err == nil {
		t.Fatalf("HasGrant on closed DB: ok=%v err=%v, want fail-closed error", ok, err)
	}
	if ok, err := (Policy{Grants: deadStore}).CanRead(ctx, Caller{Role: "human", Username: "alice"}, sess); ok || err == nil {
		t.Fatalf("Policy with erroring GrantChecker: ok=%v err=%v, want fail-closed", ok, err)
	}

	// ListGrants shows the full audit trail: the revived human row, the
	// MXID human row, and the team row.
	grants, err := store.ListGrants(ctx, sess.SessionID)
	if err != nil {
		t.Fatalf("ListGrants: %v", err)
	}
	bySubject := map[string]Grant{}
	for _, g := range grants {
		bySubject[g.SubjectType+":"+g.SubjectID] = g
	}
	if len(grants) != 3 {
		t.Fatalf("ListGrants count = %d (%+v)", len(grants), grants)
	}
	if alice, ok := bySubject["human:alice"]; !ok || alice.RevokedAt != nil || alice.GrantedBy != "manager-2" {
		t.Fatalf("human:alice row = %+v (present=%v)", alice, ok)
	}
	if _, ok := bySubject["human:@alice:local"]; !ok {
		t.Fatalf("human:@alice:local row missing: %+v", grants)
	}
	if _, ok := bySubject["team:team-alpha"]; !ok {
		t.Fatalf("team:team-alpha row missing: %+v", grants)
	}
}
