package task

import (
	"context"
	"regexp"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
)

func TestPrimaryProjectRoomsForProjects(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT project_uid, room_id, role, is_primary FROM project_rooms WHERE project_uid IN (?,?,?) AND invalidated_at IS NULL")).
		WithArgs("p1", "p2", "p3").
		WillReturnRows(sqlmock.NewRows([]string{"project_uid", "room_id", "role", "is_primary"}).
			AddRow("p1", "!task:test", "task", 0).
			AddRow("p1", "!project:test", "project", 1).
			AddRow("p2", "!project2:test", "project", 0))

	got, err := (&Store{Res: db}).PrimaryProjectRoomsForProjects(context.Background(), []string{"p1", "p2", "p3"})
	if err != nil {
		t.Fatal(err)
	}
	if got["p1"] != "!project:test" || got["p2"] != "!project2:test" || len(got) != 2 {
		t.Fatalf("project primary rooms = %v", got)
	}
}

func TestTaskCountsByProject(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	mock.ExpectQuery(regexp.QuoteMeta("SELECT project_uid, COUNT(*) FROM tasks WHERE project_uid IN (?,?) GROUP BY project_uid")).
		WithArgs("p1", "p2").
		WillReturnRows(sqlmock.NewRows([]string{"project_uid", "count"}).
			AddRow("p1", 7).
			AddRow("p2", 2))

	got, err := NewStore(db).TaskCountsByProject(context.Background(), []string{"p1", "p2"})
	if err != nil {
		t.Fatal(err)
	}
	if got["p1"] != 7 || got["p2"] != 2 {
		t.Fatalf("project task counts = %v", got)
	}
}
