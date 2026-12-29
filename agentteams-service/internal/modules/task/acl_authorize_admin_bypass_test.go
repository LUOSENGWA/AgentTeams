package task

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

// TestAuthorizeAdminBypassesMissingProjectRow pins the admin/system bypass in
// ACLEvaluator.Authorize: the admin short-circuit must run before
// LoadProjectACL, so a missing project row does not surface as
// ErrProjectNotFound for admin callers (the Evaluate admin shortcut was
// previously unreachable on this path). No sqlmock expectations are set:
// any DB access (LoadProjectACL or team resolution) fails the test.
func TestAuthorizeAdminBypassesMissingProjectRow(t *testing.T) {
	db, _, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	e := NewACLEvaluator(NewStore(db))
	if err := e.Authorize(context.Background(), "missing-uid", Caller{ActorType: "system", ActorID: "svc"}, false); err != nil {
		t.Fatalf("admin Authorize on missing project row = %v, want nil", err)
	}
}

// TestAuthorizeNonAdminMissingProjectRowStillNotFound pins the unchanged
// non-admin behavior: a missing project row still returns
// ErrProjectNotFound (mapped to 404 by the handler).
func TestAuthorizeNonAdminMissingProjectRowStillNotFound(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	e := NewACLEvaluator(NewStore(db))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT COALESCE(owner_scope,''), COALESCE(owner_type,''), COALESCE(owner_id,''), COALESCE(owner_team_id,'') FROM projects WHERE project_uid = ?")).
		WithArgs("missing-uid").
		WillReturnRows(sqlmock.NewRows([]string{"owner_scope", "owner_type", "owner_id", "owner_team_id"}))
	err = e.Authorize(context.Background(), "missing-uid", Caller{ActorType: "human", ActorID: "outsider"}, false)
	if !errors.Is(err, ErrProjectNotFound) {
		t.Fatalf("non-admin Authorize on missing project row = %v, want ErrProjectNotFound", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// expectProjectRefMiss mocks GetProjectByRef's uid/key/alias passes all
// missing for ref, so the handler tolerates ErrProjectNotFound and reaches
// authorizeProject with the raw filter value.
func expectProjectRefMiss(mock sqlmock.Sqlmock, ref string) {
	mock.ExpectQuery(regexp.QuoteMeta(projectRowQueryUID)).WithArgs(ref).
		WillReturnRows(sqlmock.NewRows(projectRowCols))
	mock.ExpectQuery(regexp.QuoteMeta(projectRowQueryKey)).WithArgs(ref).
		WillReturnRows(sqlmock.NewRows(projectRowCols))
	expectProjectAliasMiss(mock, ref)
}

// TestTaskListAdminMissingProjectRowReturnsRows pins the live symptom: an
// admin listing ?project_uid=<missing> returns the tasks rows for that uid
// instead of a 404 from authorizeProject.
func TestTaskListAdminMissingProjectRowReturnsRows(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := &Handler{Store: NewStore(db), ACL: NewACLEvaluator(NewStore(db))}
	mux := http.NewServeMux()
	h.RegisterAt(mux, "/internal/v1")
	expectProjectRefMiss(mock, "missing-uid")
	mock.ExpectQuery(regexp.QuoteMeta("FROM tasks WHERE 1=1 AND project_uid = ? ORDER BY updated_at DESC, id DESC LIMIT ?")).
		WithArgs("missing-uid", 10).
		WillReturnRows(taskListMockRows(taskListMockSpec{id: "t1", title: "one", projectUID: "missing-uid"}))

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, taskListRequest("?project_uid=missing-uid&limit=10", "system", "svc", ""))
	if w.Code != http.StatusOK {
		t.Fatalf("admin list status=%d body=%s", w.Code, w.Body.String())
	}
	byID := taskListBody(t, w.Body.Bytes())
	if byID["t1"] != "one" {
		t.Fatalf("admin list body=%s, want task t1 returned", w.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

// TestTaskListNonAdminMissingProjectRowStill404 pins the unchanged
// non-admin behavior at the handler surface: a missing project row is a
// plain 404, not an ACL-hidden bypass.
func TestTaskListNonAdminMissingProjectRowStill404(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	h := &Handler{Store: NewStore(db), ACL: NewACLEvaluator(NewStore(db))}
	mux := http.NewServeMux()
	h.RegisterAt(mux, "/internal/v1")
	expectProjectRefMiss(mock, "missing-uid")
	mock.ExpectQuery(regexp.QuoteMeta("SELECT COALESCE(owner_scope,''), COALESCE(owner_type,''), COALESCE(owner_id,''), COALESCE(owner_team_id,'') FROM projects WHERE project_uid = ?")).
		WithArgs("missing-uid").
		WillReturnRows(sqlmock.NewRows([]string{"owner_scope", "owner_type", "owner_id", "owner_team_id"}))

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, taskListRequest("?project_uid=missing-uid&limit=10", "human", "outsider", ""))
	if w.Code != http.StatusNotFound {
		t.Fatalf("non-admin list status=%d body=%s, want 404", w.Code, w.Body.String())
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
