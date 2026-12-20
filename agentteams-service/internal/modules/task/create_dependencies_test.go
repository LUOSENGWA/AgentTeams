package task

import (
	"context"
	"encoding/json"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestMetadataDependsOn(t *testing.T) {
	got := metadataDependsOn(json.RawMessage(`{"depends_on":["b","a","a",3," "]}`))
	if len(got) != 4 || got[0] != "b" || got[1] != "a" || got[2] != "a" || got[3] != " " {
		t.Fatalf("metadataDependsOn = %#v", got)
	}
	if metadataDependsOn(json.RawMessage(`{"depends_on":"bad"}`)) != nil {
		t.Fatal("malformed depends_on should be ignored")
	}
}

func TestMaterializeTaskDependencies(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	defer db.Close()
	now := time.Date(2026, 12, 20, 18, 30, 0, 0, time.UTC)
	mock.ExpectBegin()
	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT id, status FROM tasks WHERE project_uid = ? AND id IN (?,?)",
	)).
		WithArgs("p1", "d1", "d2").
		WillReturnRows(sqlmock.NewRows([]string{"id", "status"}).
			AddRow("d1", "completed").
			AddRow("d2", "in_progress"))
	mock.ExpectExec(regexp.QuoteMeta(
		"INSERT IGNORE INTO task_dependencies (task_id, depends_on_task_id, state, updated_at) VALUES (?, ?, ?, ?)",
	)).
		WithArgs("t1", "d1", "satisfied", now).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(
		"INSERT IGNORE INTO task_dependencies (task_id, depends_on_task_id, state, updated_at) VALUES (?, ?, ?, ?)",
	)).
		WithArgs("t1", "d2", "pending", now).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	s := &Store{}
	task := &Task{
		ID:           "t1",
		ProjectUID:   "p1",
		MetadataJSON: json.RawMessage(`{"depends_on":["d2","d1","d1","t1",""]}`),
	}
	if err := s.materializeTaskDependenciesTx(context.Background(), tx, task, now); err != nil {
		t.Fatalf("materialize: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("expectations: %v", err)
	}
}
