package task

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

func TestTaskListIncludeDepends(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := &Handler{Store: NewStore(db)}
	mux := http.NewServeMux()
	h.RegisterAt(mux, "/internal/v1")

	mock.ExpectQuery(regexp.QuoteMeta("FROM tasks WHERE 1=1 ORDER BY updated_at DESC, id DESC LIMIT ?")).
		WithArgs(50).
		WillReturnRows(taskListMockRows(taskListMockSpec{id: "t1", title: "one"}))
	mock.ExpectQuery(regexp.QuoteMeta(
		"SELECT task_id, depends_on_task_id FROM task_dependencies WHERE task_id IN (?) ORDER BY task_id, depends_on_task_id",
	)).
		WithArgs("t1").
		WillReturnRows(sqlmock.NewRows([]string{"task_id", "depends_on_task_id"}).
			AddRow("t1", "d1").
			AddRow("t1", "d2"))

	req := taskListRequest("?include_depends=1", "system", "admin", "")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (%s)", rec.Code, rec.Body.String())
	}
	var body struct {
		Tasks []taskView `json:"tasks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Tasks) != 1 || len(body.Tasks[0].DependsOn) != 2 || body.Tasks[0].DependsOn[0] != "d1" || body.Tasks[0].DependsOn[1] != "d2" {
		t.Fatalf("depends_on not projected: %+v", body.Tasks)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
