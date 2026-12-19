package task

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

// TestTaskListOffsetPaging checks the additive page contract: an explicit
// offset request probes one row beyond the effective page, returns has_more,
// and uses OFFSET only when offset > 0. A request without offset keeps the old
// single-page Store.List path used by existing callers.
func TestTaskListOffsetPaging(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := &Handler{Store: NewStore(db)}
	mux := http.NewServeMux()
	h.RegisterAt(mux, "/internal/v1")

	mock.ExpectQuery(regexp.QuoteMeta("FROM tasks WHERE 1=1 ORDER BY updated_at DESC, id DESC LIMIT ?")).
		WithArgs(3).
		WillReturnRows(taskListMockRows(
			taskListMockSpec{id: "t1", title: "one"},
			taskListMockSpec{id: "t2", title: "two"},
			taskListMockSpec{id: "t3", title: "three"},
		))

	req := taskListRequest("?limit=2&offset=0", "system", "admin", "")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (%s)", rec.Code, rec.Body.String())
	}
	var first struct {
		Tasks   []taskView `json:"tasks"`
		Limit   int        `json:"limit"`
		Offset  int        `json:"offset"`
		HasMore bool       `json:"has_more"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	if len(first.Tasks) != 2 || !first.HasMore || first.Limit != 2 || first.Offset != 0 {
		t.Fatalf("first page = %+v", first)
	}

	mock.ExpectQuery(regexp.QuoteMeta("FROM tasks WHERE 1=1 ORDER BY updated_at DESC, id DESC LIMIT ? OFFSET ?")).
		WithArgs(3, 2).
		WillReturnRows(taskListMockRows(taskListMockSpec{id: "t3", title: "three"}))
	req2 := taskListRequest("?limit=2&offset=2", "system", "admin", "")
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("status = %d (%s)", rec2.Code, rec2.Body.String())
	}
	var second struct {
		Tasks   []taskView `json:"tasks"`
		Limit   int        `json:"limit"`
		Offset  int        `json:"offset"`
		HasMore bool       `json:"has_more"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &second); err != nil {
		t.Fatal(err)
	}
	if len(second.Tasks) != 1 || second.HasMore || second.Limit != 2 || second.Offset != 2 {
		t.Fatalf("second page = %+v", second)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// TestTaskListOffsetPagingOver200 locks the max-page boundary: limit=200
// probes one extra row (201), returns 200 rows with has_more=true, and the
// next offset=200 page returns the remaining row with has_more=false.
func TestTaskListOffsetPagingOver200(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := &Handler{Store: NewStore(db)}
	mux := http.NewServeMux()
	h.RegisterAt(mux, "/internal/v1")

	specs := make([]taskListMockSpec, 0, 201)
	for i := 1; i <= 201; i++ {
		specs = append(specs, taskListMockSpec{id: fmt.Sprintf("t%03d", i), title: fmt.Sprintf("task %03d", i)})
	}
	mock.ExpectQuery(regexp.QuoteMeta("FROM tasks WHERE 1=1 ORDER BY updated_at DESC, id DESC LIMIT ?")).
		WithArgs(201).
		WillReturnRows(taskListMockRows(specs...))

	req := taskListRequest("?limit=200&offset=0", "system", "admin", "")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (%s)", rec.Code, rec.Body.String())
	}
	var first struct {
		Tasks   []taskView `json:"tasks"`
		Limit   int        `json:"limit"`
		Offset  int        `json:"offset"`
		HasMore bool       `json:"has_more"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	if len(first.Tasks) != 200 || !first.HasMore || first.Limit != 200 || first.Offset != 0 {
		t.Fatalf("first page = %+v", first)
	}

	mock.ExpectQuery(regexp.QuoteMeta("FROM tasks WHERE 1=1 ORDER BY updated_at DESC, id DESC LIMIT ? OFFSET ?")).
		WithArgs(201, 200).
		WillReturnRows(taskListMockRows(taskListMockSpec{id: "t201", title: "task 201"}))
	req2 := taskListRequest("?limit=200&offset=200", "system", "admin", "")
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("status = %d (%s)", rec2.Code, rec2.Body.String())
	}
	var second struct {
		Tasks   []taskView `json:"tasks"`
		Limit   int        `json:"limit"`
		Offset  int        `json:"offset"`
		HasMore bool       `json:"has_more"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &second); err != nil {
		t.Fatal(err)
	}
	if len(second.Tasks) != 1 || second.HasMore || second.Limit != 200 || second.Offset != 200 {
		t.Fatalf("second page = %+v", second)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestNormalizeListLimit(t *testing.T) {
	cases := map[int]int{-1: 50, 0: 50, 1: 1, 200: 200, 201: 200, 500: 200}
	for in, want := range cases {
		if got := NormalizeListLimit(in); got != want {
			t.Fatalf("NormalizeListLimit(%d) = %d, want %d", in, got, want)
		}
	}
}

// TestTaskListMainAndKindFilters covers the additive list filters exposed by
// ListQuery (main_task_id and task_kind), including legacy NULL task_kind rows.
func TestTaskListMainAndKindFilters(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := &Handler{Store: NewStore(db)}
	mux := http.NewServeMux()
	h.RegisterAt(mux, "/internal/v1")

	mock.ExpectQuery(regexp.QuoteMeta(
		"FROM tasks WHERE 1=1 AND main_task_id = ? AND COALESCE(task_kind,'main') = ? ORDER BY updated_at DESC, id DESC LIMIT ?",
	)).WithArgs("main-1", "execution", 3).WillReturnRows(taskListMockRows(
		taskListMockSpec{id: "t1", title: "exec one"},
	))
	req := taskListRequest("?main_task_id=main-1&task_kind=execution&limit=2&offset=0", "system", "admin", "")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (%s)", rec.Code, rec.Body.String())
	}
	var page struct {
		Tasks []taskView `json:"tasks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Tasks) != 1 || page.Tasks[0].ID != "t1" {
		t.Fatalf("page = %+v", page)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestTaskListRejectsUnknownTaskKind(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := &Handler{Store: NewStore(db)}
	mux := http.NewServeMux()
	h.RegisterAt(mux, "/internal/v1")
	req := taskListRequest("?task_kind=weird&limit=2&offset=0", "system", "admin", "")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d (%s)", rec.Code, rec.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
