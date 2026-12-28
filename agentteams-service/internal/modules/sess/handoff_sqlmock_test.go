package sess

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
)

func testHandoffEvents() []Event {
	ev := resumeTestEvents()
	for i := range ev {
		ev[i].SessionID = "ses_ho"
	}
	return ev
}

func testHandoffManifestJSON(t *testing.T) []byte {
	t.Helper()
	out, err := BuildResumeManifest(mockActiveSession("ses_ho"), testHandoffEvents(), nil, 1, 2, ResumeEndpoint{Runtime: "pi"}, testNow)
	if err != nil {
		t.Fatal(err)
	}
	return out.ManifestJSON
}

func handoffRow(id, state string, manifestJSON []byte, committed, delivered, acknowledged any) *sqlmock.Rows {
	rows := sqlmock.NewRows(strings.Split(handoffColumns, ", "))
	rows.AddRow(id, "ses_ho", int64(2), "dsh", "inst-1", "proc-7", int64(1),
		"pi", nil, nil, nil, state, string(manifestJSON), nil, testNow.UTC(), committed, delivered, acknowledged)
	return rows
}

func expectLockedActiveSession(mock sqlmock.Sqlmock) {
	session := mockActiveSession("ses_ho")
	session.LastSeq = 2
	session.EventCount = 2
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + sessionColumns + " FROM sessions WHERE session_id = ? FOR UPDATE")).
		WithArgs("ses_ho").WillReturnRows(sessionRow(session))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT "+eventReadColumns+" FROM session_events WHERE session_id = ? AND seq >= ? AND seq <= ? ORDER BY seq ASC")).
		WithArgs("ses_ho", int64(1), int64(2)).WillReturnRows(func() *sqlmock.Rows {
		rows := sqlmock.NewRows(strings.Split(eventReadColumns, ", "))
		rows.AddRow(mockEventValuesFor("ses_ho", 1, "e1", `[{"type":"text","text":"first"}]`, nil)...)
		rows.AddRow(mockEventValuesFor("ses_ho", 2, "e2", `[{"type":"text","text":"second"}]`, nil)...)
		return rows
	}())
	mock.ExpectQuery(regexp.QuoteMeta("SELECT start_seq, end_seq, reason, detected_by, detail, created_at, resolved_at FROM session_gaps WHERE session_id = ? ORDER BY start_seq ASC, end_seq ASC")).
		WithArgs("ses_ho").WillReturnRows(sqlmock.NewRows([]string{"start_seq", "end_seq", "reason", "detected_by", "detail", "created_at", "resolved_at"}))
}

func TestCreateHandoffPersistsPreparedAndIsIdempotent(t *testing.T) {
	manifestJSON := testHandoffManifestJSON(t)
	store, mock := newMockStore(t)
	store.NewID = func(prefix string) string { return prefix + "1" }
	mock.ExpectBegin()
	expectLockedActiveSession(mock)
	mock.ExpectExec("INSERT INTO session_handoffs").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT "+handoffColumns+" FROM session_handoffs WHERE session_id = ? AND boundary_seq = ? AND target_runtime = ?")).
		WithArgs("ses_ho", int64(2), "pi").WillReturnRows(handoffRow("ho_1", HandoffPrepared, manifestJSON, nil, nil, nil))
	mock.ExpectExec("INSERT INTO session_outbox").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	got, created, err := store.CreateHandoff(context.Background(), "ses_ho", 0, 0, ResumeEndpoint{Runtime: "pi"}, "")
	if err != nil {
		t.Fatalf("CreateHandoff: %v", err)
	}
	if !created || got.HandoffID != "ho_1" || got.State != HandoffPrepared || got.BoundarySeq != 2 || got.CommittedAt != nil {
		t.Fatalf("handoff = %+v created=%v", got, created)
	}
	if got.Target.Runtime != "pi" || got.Manifest.BoundarySeq != 2 || string(got.ManifestJSON) != string(manifestJSON) {
		t.Fatalf("manifest = %+v json=%s", got.Manifest, got.ManifestJSON)
	}
	checkMock(t, mock)

	// Retry on the same (session, boundary, target): existing row is
	// returned and its advanced state is preserved (no reset, no outbox).
	store, mock = newMockStore(t)
	store.NewID = func(prefix string) string { return prefix + "9" }
	mock.ExpectBegin()
	expectLockedActiveSession(mock)
	mock.ExpectExec("INSERT INTO session_handoffs").WillReturnResult(sqlmock.NewResult(1, 0))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT "+handoffColumns+" FROM session_handoffs WHERE session_id = ? AND boundary_seq = ? AND target_runtime = ?")).
		WithArgs("ses_ho", int64(2), "pi").WillReturnRows(handoffRow("ho_1", HandoffCommitted, manifestJSON, testNow.UTC(), nil, nil))
	mock.ExpectCommit()
	got, created, err = store.CreateHandoff(context.Background(), "ses_ho", 0, 0, ResumeEndpoint{Runtime: "pi"}, "")
	if err != nil {
		t.Fatalf("duplicate CreateHandoff: %v", err)
	}
	if created || got.State != HandoffCommitted || got.CommittedAt == nil {
		t.Fatalf("duplicate handoff = %+v created=%v", got, created)
	}
	checkMock(t, mock)
}

func TestTransitionHandoffLegalStepStampsCommittedAt(t *testing.T) {
	manifestJSON := testHandoffManifestJSON(t)
	store, mock := newMockStore(t)
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + handoffColumns + " FROM session_handoffs WHERE handoff_id = ? FOR UPDATE")).
		WithArgs("ho_1").WillReturnRows(handoffRow("ho_1", HandoffPrepared, manifestJSON, nil, nil, nil))
	mock.ExpectExec("UPDATE session_handoffs SET state = \\?, committed_at = \\? WHERE handoff_id = \\?").
		WithArgs(HandoffCommitted, testNow.UTC(), "ho_1").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("INSERT INTO session_outbox").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + handoffColumns + " FROM session_handoffs WHERE handoff_id = ?")).
		WithArgs("ho_1").WillReturnRows(handoffRow("ho_1", HandoffCommitted, manifestJSON, testNow.UTC(), nil, nil))

	got, err := store.TransitionHandoff(context.Background(), "ho_1", HandoffCommitted)
	if err != nil {
		t.Fatalf("TransitionHandoff: %v", err)
	}
	if got.State != HandoffCommitted || got.CommittedAt == nil || !got.CommittedAt.Equal(testNow) {
		t.Fatalf("handoff = %+v", got)
	}
	checkMock(t, mock)
}

func TestTransitionHandoffRejectsSkipsAndTerminal(t *testing.T) {
	manifestJSON := testHandoffManifestJSON(t)
	for _, tc := range []struct{ from, to string }{
		{HandoffPrepared, HandoffDelivered},
		{HandoffPrepared, HandoffAcknowledged},
		{HandoffAcknowledged, HandoffFailed},
		{HandoffFailed, HandoffCommitted},
	} {
		t.Run(tc.from+"->"+tc.to, func(t *testing.T) {
			store, mock := newMockStore(t)
			mock.ExpectBegin()
			mock.ExpectQuery(regexp.QuoteMeta("SELECT " + handoffColumns + " FROM session_handoffs WHERE handoff_id = ? FOR UPDATE")).
				WithArgs("ho_1").WillReturnRows(handoffRow("ho_1", tc.from, manifestJSON, nil, nil, nil))
			if _, err := store.TransitionHandoff(context.Background(), "ho_1", tc.to); !errors.Is(err, ErrInvalidHandoff) {
				t.Fatalf("err = %v, want ErrInvalidHandoff", err)
			}
			checkMock(t, mock)
		})
	}
	// Unknown state is rejected before touching the DB.
	store, mock := newMockStore(t)
	if _, err := store.TransitionHandoff(context.Background(), "ho_1", "bogus"); !errors.Is(err, ErrInvalidHandoff) {
		t.Fatalf("unknown state err = %v", err)
	}
	checkMock(t, mock)
}

func TestTransitionHandoffAcknowledgedAdoptsTargetFence(t *testing.T) {
	manifestJSON := testHandoffManifestJSON(t)
	store, mock := newMockStore(t)
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + handoffColumns + " FROM session_handoffs WHERE handoff_id = ? FOR UPDATE")).
		WithArgs("ho_1").WillReturnRows(handoffRow("ho_1", HandoffDelivered, manifestJSON, testNow.UTC(), testNow.UTC(), nil))
	mock.ExpectExec("UPDATE session_handoffs SET state = \\?, acknowledged_at = \\? WHERE handoff_id = \\?").
		WithArgs(HandoffAcknowledged, testNow.UTC(), "ho_1").WillReturnResult(sqlmock.NewResult(1, 1))
	// Ownership moves to the declared target (pi, no instance/process/generation)
	// in the same transaction, only on acknowledged.
	mock.ExpectExec("UPDATE sessions SET updated_at = \\?, current_runtime = \\?, current_instance_id = \\?, current_process_id = \\?, current_generation = \\? WHERE session_id = \\?").
		WithArgs(testNow.UTC(), "pi", nil, nil, nil, "ses_ho").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec("INSERT INTO session_outbox").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + handoffColumns + " FROM session_handoffs WHERE handoff_id = ?")).
		WithArgs("ho_1").WillReturnRows(handoffRow("ho_1", HandoffAcknowledged, manifestJSON, testNow.UTC(), testNow.UTC(), testNow.UTC()))

	got, err := store.TransitionHandoff(context.Background(), "ho_1", HandoffAcknowledged)
	if err != nil {
		t.Fatalf("TransitionHandoff: %v", err)
	}
	if got.State != HandoffAcknowledged || got.AcknowledgedAt == nil {
		t.Fatalf("handoff = %+v", got)
	}
	checkMock(t, mock)
}
