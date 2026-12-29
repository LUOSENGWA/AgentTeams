package task

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
)

// F4 G2 approval gate: RequestApproval / DecideApproval / ExpireApprovals
// must land the approval row, its task_outbox event and its audit row in
// one transaction, and denied decisions must write nothing. The
// workflow-node approval gate (workflow_approval_gate_test.go) covers the
// node-level gate; this file covers the generic work.approvals gate.

func approvalRowFor(id, subjectType, subjectID, action, requestedBy, requiredRole, status string, version int64, expiresAt, decidedAt time.Time) *sqlmock.Rows {
	expires := sql.NullTime{}
	if !expiresAt.IsZero() {
		expires = sql.NullTime{Time: expiresAt, Valid: true}
	}
	decided := sql.NullTime{}
	if !decidedAt.IsZero() {
		decided = sql.NullTime{Time: decidedAt, Valid: true}
	}
	return sqlmock.NewRows([]string{
		"approval_id", "subject_type", "subject_id", "action", "requested_by_uid", "reason", "required_role", "quorum",
		"approver_type", "status", "approver_uid", "comment", "decision", "resolved_role", "resolved_via", "resolved_actor",
		"version", "expires_at", "decided_at", "created_at",
	}).AddRow(id, subjectType, subjectID, action, requestedBy, "", requiredRole, 1, "", status, "", "", "", "", "", "", version, expires, decided, approvalNow)
}

func expectProjectLookup(mock sqlmock.Sqlmock, taskID string) {
	mock.ExpectQuery(regexp.QuoteMeta("SELECT project_uid FROM tasks WHERE id = ?")).
		WithArgs(taskID).
		WillReturnRows(sqlmock.NewRows([]string{"project_uid"}).AddRow("prj1"))
}

func expectGetApproval(mock sqlmock.Sqlmock, id any, rows *sqlmock.Rows) {
	mock.ExpectQuery(regexp.QuoteMeta("SELECT") + `.*FROM approvals WHERE approval_id = \?`).
		WithArgs(id).
		WillReturnRows(rows)
}

func TestRequestApprovalCreatesPendingWithAuditAndOutbox(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	expectProjectLookup(mock, "task-1")
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT approval_id FROM approvals WHERE subject_type")).
		WithArgs("task", "task-1", "restore", "req-1").
		WillReturnError(sql.ErrNoRows)
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO approvals")).WillReturnResult(sqlmock.NewResult(1, 1))
	expectProjectLookup(mock, "task-1")
	mock.ExpectExec("INSERT INTO .*audit_events").WillReturnResult(sqlmock.NewResult(1, 1))
	expectProjectLookup(mock, "task-1")
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO task_outbox")).WillReturnResult(sqlmock.NewResult(1, 1))
	expectGetApproval(mock, sqlmock.AnyArg(), approvalRowFor("appr-1", "task", "task-1", "restore", "req-1", "", "pending", 1, approvalNow.Add(24*time.Hour), time.Time{}))
	mock.ExpectCommit()

	s := approvalStore(db)
	a, err := s.RequestApproval(context.Background(), "task", "task-1", "restore", Actor{Type: "human", ID: "req-1"}, "restore it")
	if err != nil {
		t.Fatalf("RequestApproval: %v", err)
	}
	if a.Status != "pending" || a.Action != "restore" || a.ApprovalID == "" {
		t.Fatalf("a = %+v, want pending restore with an id", a)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("expectations: %v", err)
	}
}

func TestRequestApprovalIdempotentExistingPending(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	expectProjectLookup(mock, "task-1")
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT approval_id FROM approvals WHERE subject_type")).
		WithArgs("task", "task-1", "restore", "req-1").
		WillReturnRows(sqlmock.NewRows([]string{"approval_id"}).AddRow("appr-existing"))
	expectGetApproval(mock, "appr-existing", approvalRowFor("appr-existing", "task", "task-1", "restore", "req-1", "", "pending", 1, approvalNow.Add(24*time.Hour), time.Time{}))
	mock.ExpectCommit()

	s := approvalStore(db)
	a, err := s.RequestApproval(context.Background(), "task", "task-1", "restore", Actor{Type: "human", ID: "req-1"}, "again")
	if err != nil {
		t.Fatalf("RequestApproval: %v", err)
	}
	if a.ApprovalID != "appr-existing" {
		t.Fatalf("a = %+v, want the existing pending approval", a)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("expectations: %v", err)
	}
}

func TestDecideApprovalApproveWritesAuditAndOutbox(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT") + `.*FROM approvals WHERE approval_id = \? FOR UPDATE`).
		WithArgs("appr-1").
		WillReturnRows(approvalRowFor("appr-1", "task", "task-1", "restore", "req-1", "", "pending", 1, approvalNow.Add(24*time.Hour), time.Time{}))
	mock.ExpectExec(regexp.QuoteMeta("UPDATE approvals SET status = ?")).
		WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), sqlmock.AnyArg(), "appr-1").
		WillReturnResult(sqlmock.NewResult(1, 1))
	expectProjectLookup(mock, "task-1")
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO task_outbox")).WillReturnResult(sqlmock.NewResult(1, 1))
	expectProjectLookup(mock, "task-1")
	mock.ExpectExec("INSERT INTO .*audit_events").WillReturnResult(sqlmock.NewResult(1, 1))
	expectGetApproval(mock, "appr-1", approvalRowFor("appr-1", "task", "task-1", "restore", "req-1", "", "approved", 2, approvalNow.Add(24*time.Hour), approvalNow))
	mock.ExpectCommit()

	s := approvalStore(db)
	a, err := s.DecideApproval(context.Background(), "appr-1", Actor{Type: "human", ID: "dec-1"}, "approve", "", 1)
	if err != nil {
		t.Fatalf("DecideApproval: %v", err)
	}
	if a.Status != "approved" || a.Version != 2 {
		t.Fatalf("a = %+v, want approved decision at version 2", a)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("expectations: %v", err)
	}
}

func TestDecideApprovalDenies(t *testing.T) {
	pending := func() *sqlmock.Rows {
		return approvalRowFor("appr-1", "task", "task-1", "restore", "req-1", "", "pending", 1, approvalNow.Add(24*time.Hour), time.Time{})
	}
	t.Run("worker cannot decide, no DB writes", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		s := approvalStore(db)
		if _, err := s.DecideApproval(context.Background(), "appr-1", Actor{Type: "worker", ID: "w-1"}, "approve", "", 0); !errors.Is(err, ErrForbidden) {
			t.Fatalf("err = %v, want ErrForbidden", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("expectations: %v", err)
		}
	})
	t.Run("requester cannot self-approve", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta("SELECT") + `.*FROM approvals WHERE approval_id = \? FOR UPDATE`).
			WithArgs("appr-1").WillReturnRows(pending())
		mock.ExpectRollback()
		s := approvalStore(db)
		if _, err := s.DecideApproval(context.Background(), "appr-1", Actor{Type: "human", ID: "req-1"}, "approve", "", 0); !errors.Is(err, ErrForbidden) {
			t.Fatalf("err = %v, want ErrForbidden", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("expectations: %v", err)
		}
	})
	t.Run("version conflict", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta("SELECT") + `.*FROM approvals WHERE approval_id = \? FOR UPDATE`).
			WithArgs("appr-1").WillReturnRows(pending())
		mock.ExpectRollback()
		s := approvalStore(db)
		if _, err := s.DecideApproval(context.Background(), "appr-1", Actor{Type: "human", ID: "dec-1"}, "approve", "", 99); !errors.Is(err, ErrVersionConflict) {
			t.Fatalf("err = %v, want ErrVersionConflict", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("expectations: %v", err)
		}
	})
	t.Run("expired pending approval", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		mock.ExpectBegin()
		mock.ExpectQuery(regexp.QuoteMeta("SELECT") + `.*FROM approvals WHERE approval_id = \? FOR UPDATE`).
			WithArgs("appr-1").
			WillReturnRows(approvalRowFor("appr-1", "task", "task-1", "restore", "req-1", "", "pending", 1, approvalNow.Add(-time.Hour), time.Time{}))
		mock.ExpectRollback()
		s := approvalStore(db)
		if _, err := s.DecideApproval(context.Background(), "appr-1", Actor{Type: "human", ID: "dec-1"}, "approve", "", 0); !errors.Is(err, ErrApprovalExpired) {
			t.Fatalf("err = %v, want ErrApprovalExpired", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("expectations: %v", err)
		}
	})
}

func TestExpireApprovalsWritesAuditAndOutbox(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT approval_id FROM approvals WHERE status = 'pending'")).
		WithArgs(approvalNow).
		WillReturnRows(sqlmock.NewRows([]string{"approval_id"}).AddRow("appr-exp"))
	mock.ExpectBegin()
	expectGetApproval(mock, "appr-exp", approvalRowFor("appr-exp", "task", "task-1", "restore", "req-1", "", "pending", 1, approvalNow.Add(-time.Hour), time.Time{}))
	mock.ExpectExec(regexp.QuoteMeta("UPDATE approvals SET status = 'rejected'")).
		WithArgs(approvalNow, "appr-exp").
		WillReturnResult(sqlmock.NewResult(1, 1))
	expectProjectLookup(mock, "task-1")
	mock.ExpectExec(regexp.QuoteMeta("INSERT INTO task_outbox")).WillReturnResult(sqlmock.NewResult(1, 1))
	expectProjectLookup(mock, "task-1")
	mock.ExpectExec("INSERT INTO .*audit_events").WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectCommit()

	s := approvalStore(db)
	n, err := s.ExpireApprovals(context.Background(), approvalNow)
	if err != nil {
		t.Fatalf("ExpireApprovals: %v", err)
	}
	if n != 1 {
		t.Fatalf("expired = %d, want 1", n)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("expectations: %v", err)
	}
}
