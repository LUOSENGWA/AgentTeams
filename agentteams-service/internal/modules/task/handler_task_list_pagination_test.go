package task

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

// TestTaskListOffsetPaging checks the additive page contract: a page that
// fills the effective limit reports has_more, and a request with offset uses
// OFFSET. (The stack's has_more/next_offset heuristic reports a full page as
// possibly truncated; clients fetch the next page until it is short.)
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
		WithArgs(2).
		WillReturnRows(taskListMockRows(
			taskListMockSpec{id: "t1", title: "one"},
			taskListMockSpec{id: "t2", title: "two"},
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
		WithArgs(2, 2).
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

func TestEffectiveListLimit(t *testing.T) {
	cases := map[int]int{-1: 50, 0: 50, 1: 1, 200: 200, 201: 200, 500: 200}
	for in, want := range cases {
		if got := EffectiveListLimit(in); got != want {
			t.Fatalf("EffectiveListLimit(%d) = %d, want %d", in, got, want)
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
	)).WithArgs("main-1", "execution", 2).WillReturnRows(taskListMockRows(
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
