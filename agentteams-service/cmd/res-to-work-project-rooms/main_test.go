package main

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func resBindingRows() *sqlmock.Rows {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	return sqlmock.NewRows([]string{"room_id", "project_uid", "team_uid", "role", "is_primary", "room_kind", "bound_by", "created_at", "invalidated_at", "invalid_reason"}).
		AddRow("!a:mtx", "proj-a", nil, "project", 1, "project_room", "api", now, nil, nil).
		AddRow("!b:mtx", "proj-b", nil, "project", 1, "project_room", "legacy", now, nil, nil)
}

func TestBackfillDryRunCopiesNothing(t *testing.T) {
	resDB, resMock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer resDB.Close()
	workDB, workMock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer workDB.Close()

	resMock.ExpectQuery(regexp.QuoteMeta("SELECT room_id, project_uid, team_uid, role, is_primary")).WillReturnRows(resBindingRows())
	workMock.ExpectQuery(regexp.QuoteMeta("SELECT room_id, project_uid FROM project_rooms")).WillReturnRows(sqlmock.NewRows([]string{"room_id", "project_uid"}))

	rep, err := run(context.Background(), resDB, workDB, false)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Copied != 2 || rep.Conflicts != 0 || !rep.DryRun {
		t.Fatalf("rep = %+v", rep)
	}
	if err := workMock.ExpectationsWereMet(); err != nil {
		t.Fatalf("dry-run must not write work: %v", err)
	}
}

func TestBackfillApplyInsertsAndSkipsSameProject(t *testing.T) {
	resDB, resMock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer resDB.Close()
	workDB, workMock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer workDB.Close()

	resMock.ExpectQuery(regexp.QuoteMeta("SELECT room_id, project_uid, team_uid, role, is_primary")).WillReturnRows(resBindingRows())
	workMock.ExpectQuery(regexp.QuoteMeta("SELECT room_id, project_uid FROM project_rooms")).
		WillReturnRows(sqlmock.NewRows([]string{"room_id", "project_uid"}).AddRow("!a:mtx", "proj-a"))
	workMock.ExpectExec(regexp.QuoteMeta("INSERT INTO project_rooms (room_id, project_uid, team_uid, role, is_primary, room_kind, bound_by, created_at, invalidated_at, invalid_reason) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)")).
		WillReturnResult(sqlmock.NewResult(1, 1))

	rep, err := run(context.Background(), resDB, workDB, true)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Copied != 1 || rep.Skipped != 1 || rep.Conflicts != 0 {
		t.Fatalf("rep = %+v", rep)
	}
	if err := resMock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
	if err := workMock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestBackfillConflictDoesNotOverwrite(t *testing.T) {
	resDB, resMock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer resDB.Close()
	workDB, workMock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer workDB.Close()

	resMock.ExpectQuery(regexp.QuoteMeta("SELECT room_id, project_uid, team_uid, role, is_primary")).WillReturnRows(resBindingRows())
	workMock.ExpectQuery(regexp.QuoteMeta("SELECT room_id, project_uid FROM project_rooms")).
		WillReturnRows(sqlmock.NewRows([]string{"room_id", "project_uid"}).AddRow("!a:mtx", "proj-other"))
	workMock.ExpectExec(regexp.QuoteMeta("INSERT INTO project_rooms (room_id, project_uid, team_uid, role, is_primary, room_kind, bound_by, created_at, invalidated_at, invalid_reason) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)")).
		WillReturnResult(sqlmock.NewResult(1, 1))

	rep, err := run(context.Background(), resDB, workDB, true)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Conflicts != 1 || rep.Copied != 1 {
		t.Fatalf("rep = %+v", rep)
	}
	if err := workMock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
