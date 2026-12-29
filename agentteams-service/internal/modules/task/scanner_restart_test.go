package task

import (
	"context"
	"regexp"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
)

// G3b restart recovery: a dispatching occurrence whose claim lease
// expired (scheduler crashed between claim and kick) returns to pending
// for the next Tick, and ClaimOccurrence is a single-winner CAS.

func TestScanOccurrencesReclaimsExpiredLease(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT id FROM loop_occurrences WHERE status = 'dispatching'")).
		WithArgs(approvalNow).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow("occ-1"))
	mock.ExpectExec(regexp.QuoteMeta("UPDATE loop_occurrences SET status = 'pending'")).
		WithArgs(approvalNow, "occ-1", approvalNow).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT o.id, COALESCE(l.project_uid,'') FROM loop_occurrences")).
		WithArgs(approvalNow.Add(-10 * time.Minute)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "project_uid"}))

	s := &Scanner{Store: &Store{DB: db}, OccurrenceGrace: 10 * time.Minute}
	stats := &ScanStats{}
	if err := s.scanOccurrences(context.Background(), approvalNow, stats); err != nil {
		t.Fatalf("scanOccurrences: %v", err)
	}
	if stats.Reclaimed != 1 || stats.Occurrences != 0 {
		t.Fatalf("stats = %+v, want Reclaimed=1 Occurrences=0", stats)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("expectations: %v", err)
	}
}

func TestClaimOccurrenceCAS(t *testing.T) {
	t.Run("single winner", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		mock.ExpectExec(regexp.QuoteMeta("UPDATE loop_occurrences SET status = 'dispatching'")).
			WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), approvalNow, approvalNow.Add(30*time.Second), approvalNow, "occ-1").
			WillReturnResult(sqlmock.NewResult(1, 1))
		s := &Store{DB: db}
		claimed, err := s.ClaimOccurrence(context.Background(), "occ-1", "scheduler", "task-scheduler", 30*time.Second, approvalNow)
		if err != nil || !claimed {
			t.Fatalf("claimed=%v err=%v, want true/nil", claimed, err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("expectations: %v", err)
		}
	})
	t.Run("loser sees no rows", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		mock.ExpectExec(regexp.QuoteMeta("UPDATE loop_occurrences SET status = 'dispatching'")).
			WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg(), approvalNow, approvalNow.Add(30*time.Second), approvalNow, "occ-1").
			WillReturnResult(sqlmock.NewResult(0, 0))
		s := &Store{DB: db}
		claimed, err := s.ClaimOccurrence(context.Background(), "occ-1", "scheduler", "task-scheduler", 30*time.Second, approvalNow)
		if err != nil || claimed {
			t.Fatalf("claimed=%v err=%v, want false/nil", claimed, err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("expectations: %v", err)
		}
	})
}
