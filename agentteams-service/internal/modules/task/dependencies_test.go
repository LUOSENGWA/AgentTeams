package task

import (
	"context"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestStoreDependenciesBatchesAndDedupes(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	defer db.Close()
	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT task_id, depends_on_task_id FROM task_dependencies WHERE task_id IN (?,?) ORDER BY task_id, depends_on_task_id",
	)).
		WithArgs("t1", "t2").
		WillReturnRows(sqlmock.NewRows([]string{"task_id", "depends_on_task_id"}).
			AddRow("t1", "d1").
			AddRow("t1", "d2").
			AddRow("t2", "d3"))
	got, err := (&Store{DB: db}).Dependencies(context.Background(), []string{"t1", "t2", "t1", ""})
	if err != nil {
		t.Fatalf("Dependencies: %v", err)
	}
	if len(got["t1"]) != 2 || got["t1"][0] != "d1" || got["t1"][1] != "d2" || len(got["t2"]) != 1 {
		t.Fatalf("unexpected dependencies: %#v", got)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("expectations: %v", err)
	}
}

func TestStoreDependenciesEmptyDoesNotQuery(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock: %v", err)
	}
	defer db.Close()
	got, err := (&Store{DB: db}).Dependencies(context.Background(), nil)
	if err != nil || len(got) != 0 {
		t.Fatalf("empty dependencies: got=%#v err=%v", got, err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unexpected query: %v", err)
	}
}
