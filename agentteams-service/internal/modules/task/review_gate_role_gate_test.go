package task

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

// TestReviewGateModifyRoutesRoleDenials pins the A5 modify boundary for the
// review-gate configure/start routes on project tasks. A project contributor,
// reviewer or reader must not be able to rewrite the reviewer list or open a
// round through the generic project-write gate.
func TestReviewGateModifyRoutesRoleDenials(t *testing.T) {
	routes := []struct {
		name, method, path, body string
	}{
		{name: "configure", method: http.MethodPut, path: "/internal/v1/tasks/t1/review-gate",
			body: `{"reviewers":[{"type":"human","id":"reviewer-1"}],"max_review_rounds":2}`},
		{name: "start", method: http.MethodPost, path: "/internal/v1/tasks/t1/review-gate/start", body: `{}`},
	}
	actors := []struct {
		name       string
		actorType  string
		actorID    string
		role       string
		members    [][2]string
		wantStatus int
		wantHidden bool
	}{
		{name: "contributor", actorType: "human", actorID: "alice", role: "contributor", wantStatus: http.StatusForbidden},
		{name: "reviewer", actorType: "human", actorID: "alice", role: "reviewer", wantStatus: http.StatusForbidden},
		{name: "reader", actorType: "human", actorID: "alice", role: "reader", wantStatus: http.StatusForbidden},
		{name: "outsider", actorType: "human", actorID: "outsider", wantStatus: http.StatusNotFound, wantHidden: true},
	}
	for _, rt := range routes {
		for _, ac := range actors {
			t.Run(rt.name+"/"+ac.name, func(t *testing.T) {
				db, mock, err := sqlmock.New()
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				h := &Handler{Store: NewStore(db), ACL: NewACLEvaluator(NewStore(db))}
				mux := http.NewServeMux()
				h.RegisterAt(mux, "/internal/v1")
				mock.ExpectQuery(regexp.QuoteMeta("FROM tasks WHERE id = ?")).WithArgs("t1").
					WillReturnRows(taskListMockRows(taskListMockSpec{id: "t1", title: "t", status: "planned"}))
				var members [][2]string
				if ac.role != "" {
					members = [][2]string{{ac.actorID, ac.role}}
				}
				expectACLLoad(mock, "p1", "team", members, nil)
				req := taskActionTestRequest(rt.method, rt.path, ac.actorType, ac.actorID, "", rt.body)
				w := httptest.NewRecorder()
				mux.ServeHTTP(w, req)
				if w.Code != ac.wantStatus {
					t.Fatalf("status=%d want=%d body=%s", w.Code, ac.wantStatus, w.Body.String())
				}
				if ac.wantHidden && w.Header().Get("X-Atf-ACL-Hidden") != "1" {
					t.Fatalf("missing ACL-hidden marker: headers=%v", w.Header())
				}
				if err := mock.ExpectationsWereMet(); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}
