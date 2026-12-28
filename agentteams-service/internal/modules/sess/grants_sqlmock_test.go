package sess

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
)

func grantRowValues(g *Grant) []driver.Value {
	raw := []any{g.GrantID, g.SessionID, g.SubjectType, g.SubjectID, g.Role, g.GrantedBy,
		nullableTime(g.ExpiresAt), g.CreatedAt, nullableTime(g.RevokedAt)}
	out := make([]driver.Value, len(raw))
	for i, v := range raw {
		out[i] = v
	}
	return out
}

func grantRows(gs ...*Grant) *sqlmock.Rows {
	rows := sqlmock.NewRows(strings.Split(grantColumns, ", "))
	for _, g := range gs {
		rows.AddRow(grantRowValues(g)...)
	}
	return rows
}

func expectLockedSession(mock sqlmock.Sqlmock, id string) {
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + sessionColumns + " FROM sessions WHERE session_id = ? FOR UPDATE")).
		WithArgs(id).WillReturnRows(sessionRow(mockActiveSession(id)))
}

func TestGrantSessionInsert(t *testing.T) {
	store, mock := newMockStore(t)
	store.NewID = func(prefix string) string { return prefix + "1" }
	mock.ExpectBegin()
	expectLockedSession(mock, "ses_gr")
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + grantColumns + " FROM session_grants WHERE session_id = ? AND subject_type = ? AND subject_id = ? AND role = ?")).
		WithArgs("ses_gr", GrantSubjectHuman, "@alice:local", GrantRoleReader).WillReturnError(sql.ErrNoRows)
	mock.ExpectExec("INSERT INTO session_grants").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("INSERT INTO session_outbox").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	got, created, err := store.GrantSession(context.Background(), "ses_gr", GrantInput{
		SubjectType: "human", SubjectID: "human:@alice:local", GrantedBy: "admin",
	})
	if err != nil {
		t.Fatalf("GrantSession: %v", err)
	}
	if !created || got.GrantID != "gr_1" || got.SubjectID != "@alice:local" || got.Role != GrantRoleReader || got.RevokedAt != nil {
		t.Fatalf("grant = %+v created=%v", got, created)
	}
	checkMock(t, mock)
}

func TestGrantSessionRevivesRevokedAndNoopsActive(t *testing.T) {
	revokedAt := testNow.Add(-time.Hour)
	existing := &Grant{GrantID: "gr_old", SessionID: "ses_gr", SubjectType: GrantSubjectTeam, SubjectID: "team-alpha",
		Role: GrantRoleReader, GrantedBy: "admin", CreatedAt: testNow.Add(-2 * time.Hour), RevokedAt: &revokedAt}

	store, mock := newMockStore(t)
	mock.ExpectBegin()
	expectLockedSession(mock, "ses_gr")
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + grantColumns + " FROM session_grants WHERE session_id = ? AND subject_type = ? AND subject_id = ? AND role = ?")).
		WithArgs("ses_gr", GrantSubjectTeam, "team-alpha", GrantRoleReader).WillReturnRows(grantRows(existing))
	mock.ExpectExec("UPDATE session_grants SET granted_by").WithArgs("lead", nil, "gr_old").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("INSERT INTO session_outbox").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	got, created, err := store.GrantSession(context.Background(), "ses_gr", GrantInput{SubjectType: "team", SubjectID: "team:team-alpha", GrantedBy: "lead"})
	if err != nil || created || got.GrantID != "gr_old" || got.RevokedAt != nil || got.GrantedBy != "lead" {
		t.Fatalf("revive: got=%+v created=%v err=%v", got, created, err)
	}
	checkMock(t, mock)

	// Active duplicate is a no-op.
	store, mock = newMockStore(t)
	active := *existing
	active.RevokedAt = nil
	mock.ExpectBegin()
	expectLockedSession(mock, "ses_gr")
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + grantColumns + " FROM session_grants WHERE session_id = ? AND subject_type = ? AND subject_id = ? AND role = ?")).
		WithArgs("ses_gr", GrantSubjectTeam, "team-alpha", GrantRoleReader).WillReturnRows(grantRows(&active))
	mock.ExpectCommit()
	got, created, err = store.GrantSession(context.Background(), "ses_gr", GrantInput{SubjectType: "team", SubjectID: "team-alpha", GrantedBy: "lead"})
	if err != nil || created || got.GrantedBy != "admin" {
		t.Fatalf("active duplicate: got=%+v created=%v err=%v", got, created, err)
	}
	checkMock(t, mock)
}

func TestGrantSessionValidation(t *testing.T) {
	past := testNow.Add(-time.Hour)
	cases := []GrantInput{
		{SubjectType: "agent", SubjectID: "a1", GrantedBy: "admin"},
		{SubjectType: "worker", SubjectID: "w1", GrantedBy: "admin"},
		{SubjectType: "human", SubjectID: "@alice:local", Role: "exporter", GrantedBy: "admin"},
		{SubjectType: "human", SubjectID: "@alice:local", Role: "writer", GrantedBy: "admin"},
		{SubjectType: "human", SubjectID: "team:team-alpha", GrantedBy: "admin"},
		{SubjectType: "human", SubjectID: "@alice:local"},
		{SubjectType: "human", SubjectID: "@alice:local", GrantedBy: "admin", ExpiresAt: &past},
		{SubjectType: "", SubjectID: "@alice:local", GrantedBy: "admin"},
	}
	for i, in := range cases {
		store, mock := newMockStore(t)
		if _, _, err := store.GrantSession(context.Background(), "ses_gr", in); !errors.Is(err, ErrInvalidGrant) {
			t.Errorf("case %d (%+v): err=%v, want ErrInvalidGrant", i, in, err)
		}
		checkMock(t, mock)
	}
}

func TestRevokeGrantStampsAndIsIdempotent(t *testing.T) {
	grant := &Grant{GrantID: "gr_1", SessionID: "ses_gr", SubjectType: GrantSubjectHuman, SubjectID: "@alice:local", Role: GrantRoleReader, GrantedBy: "admin", CreatedAt: testNow}
	store, mock := newMockStore(t)
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + grantColumns + " FROM session_grants WHERE grant_id = ? FOR UPDATE")).
		WithArgs("gr_1").WillReturnRows(grantRows(grant))
	mock.ExpectExec("UPDATE session_grants SET revoked_at").WithArgs(testNow.UTC(), "gr_1").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("INSERT INTO session_outbox").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	got, changed, err := store.RevokeGrant(context.Background(), "gr_1")
	if err != nil || !changed || got.RevokedAt == nil || !got.RevokedAt.Equal(testNow) {
		t.Fatalf("revoke: got=%+v changed=%v err=%v", got, changed, err)
	}
	checkMock(t, mock)

	store, mock = newMockStore(t)
	revokedAt := testNow
	grant.RevokedAt = &revokedAt
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + grantColumns + " FROM session_grants WHERE grant_id = ? FOR UPDATE")).
		WithArgs("gr_1").WillReturnRows(grantRows(grant))
	mock.ExpectCommit()
	if _, changed, err := store.RevokeGrant(context.Background(), "gr_1"); err != nil || changed {
		t.Fatalf("idempotent revoke: changed=%v err=%v", changed, err)
	}
	checkMock(t, mock)
}

func TestHasGrantMatchesHumanAndTeamAliases(t *testing.T) {
	human := &Grant{GrantID: "gr_h", SessionID: "ses_gr", SubjectType: GrantSubjectHuman, SubjectID: "@alice:local", Role: GrantRoleReader, GrantedBy: "admin", CreatedAt: testNow}
	team := &Grant{GrantID: "gr_t", SessionID: "ses_gr", SubjectType: GrantSubjectTeam, SubjectID: "team-alpha", Role: GrantRoleReader, GrantedBy: "admin", CreatedAt: testNow}

	store, mock := newMockStore(t)
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + grantColumns + " FROM session_grants WHERE session_id = ? AND role = ? AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > ?)")).
		WithArgs("ses_gr", GrantRoleReader, testNow.UTC()).WillReturnRows(grantRows(human, team))
	if ok, err := store.HasGrant(context.Background(), Caller{Role: "human", Username: "alice", MatrixUserID: "@alice:local"}, "ses_gr"); err != nil || !ok {
		t.Fatalf("human grant: ok=%v err=%v", ok, err)
	}
	checkMock(t, mock)

	store, mock = newMockStore(t)
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + grantColumns + " FROM session_grants WHERE session_id = ? AND role = ? AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > ?)")).
		WithArgs("ses_gr", GrantRoleReader, testNow.UTC()).WillReturnRows(grantRows(human, team))
	if ok, err := store.HasGrant(context.Background(), Caller{Role: "human", Teams: []string{"team:team-alpha"}}, "ses_gr"); err != nil || !ok {
		t.Fatalf("team grant: ok=%v err=%v", ok, err)
	}
	checkMock(t, mock)

	store, mock = newMockStore(t)
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + grantColumns + " FROM session_grants WHERE session_id = ? AND role = ? AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > ?)")).
		WithArgs("ses_gr", GrantRoleReader, testNow.UTC()).WillReturnRows(grantRows(human, team))
	if ok, err := store.HasGrant(context.Background(), Caller{Role: "human", MatrixUserID: "@bob:local"}, "ses_gr"); err != nil || ok {
		t.Fatalf("stranger: ok=%v err=%v", ok, err)
	}
	checkMock(t, mock)
}

type fakeGrantChecker struct {
	allow bool
	err   error
}

func (f fakeGrantChecker) HasGrant(_ context.Context, _ Caller, _ string) (bool, error) {
	return f.allow, f.err
}

func TestPolicyExplicitGrant(t *testing.T) {
	sess := &Session{SessionID: "ses_1"}
	p := Policy{Grants: fakeGrantChecker{allow: true}}
	if ok, err := p.CanRead(context.Background(), Caller{Role: "human", MatrixUserID: "@bob:local"}, sess); err != nil || !ok {
		t.Fatalf("explicit grant should allow: ok=%v err=%v", ok, err)
	}
	p = Policy{Grants: fakeGrantChecker{allow: false}}
	if ok, _ := p.CanRead(context.Background(), Caller{Role: "human", MatrixUserID: "@bob:local"}, sess); ok {
		t.Fatalf("no explicit grant should deny")
	}
	p = Policy{Grants: fakeGrantChecker{err: errors.New("boom")}}
	if ok, err := p.CanRead(context.Background(), Caller{Role: "human"}, sess); ok || err == nil {
		t.Fatalf("grant checker error must fail closed: ok=%v err=%v", ok, err)
	}
	// Nil Grants keeps the pre-grant behaviour.
	if ok, _ := (Policy{}).CanRead(context.Background(), Caller{Role: "human"}, sess); ok {
		t.Fatalf("nil Grants should deny")
	}
}
