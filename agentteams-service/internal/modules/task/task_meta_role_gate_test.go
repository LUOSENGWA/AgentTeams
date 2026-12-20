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

// TestAuthorizeTaskMetaModifyRoleMatrix pins the A5 modify role set on the
// generic task meta path: owner/admin pass, reviewers/contributors/readers
// fail, outsiders stay hidden, and the Worker/external execution lanes keep
// their existing authorization.
func TestAuthorizeTaskMetaModifyRoleMatrix(t *testing.T) {
	cases := []struct {
		name       string
		actorType  string
		actorID    string
		team       string
		members    [][2]string
		teams      [][3]string
		wantErr    error
		wantHidden bool
	}{
		{name: "owner", actorType: "human", actorID: "alice", members: [][2]string{{"alice", "owner"}}},
		{name: "admin", actorType: "human", actorID: "bob", members: [][2]string{{"bob", "admin"}}},
		{name: "reviewer denied", actorType: "human", actorID: "alice", members: [][2]string{{"alice", "reviewer"}}, wantErr: ErrForbidden},
		{name: "contributor denied", actorType: "human", actorID: "alice", members: [][2]string{{"alice", "contributor"}}, wantErr: ErrForbidden},
		{name: "reader denied", actorType: "human", actorID: "alice", members: [][2]string{{"alice", "reader"}}, wantErr: ErrForbidden},
		{name: "team leader with write grant", actorType: "leader", actorID: "lead", team: "team-1", teams: [][3]string{{"team-1", "rw"}}},
		{name: "worker execution lane", actorType: "worker", actorID: "w1", team: "team-1", teams: [][3]string{{"team-1", "rw"}}},
		{name: "external execution lane", actorType: "external", actorID: "ext-1", team: "team-1", teams: [][3]string{{"team-1", "rw"}}},
		{name: "system", actorType: "system", actorID: "svc-x"},
		{name: "non-member hidden", actorType: "human", actorID: "outsider", wantErr: ErrACLHidden, wantHidden: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			h := &Handler{Store: NewStore(db), ACL: NewACLEvaluator(NewStore(db))}
			mock.ExpectQuery(regexp.QuoteMeta("FROM tasks WHERE id = ?")).WithArgs("t1").
				WillReturnRows(taskListMockRows(taskListMockSpec{id: "t1", title: "t", status: "submitted"}))
			expectACLLoad(mock, "p1", "team", tc.members, tc.teams)
			req := taskActionTestRequest(http.MethodPut, "/internal/v1/tasks/t1/meta", tc.actorType, tc.actorID, tc.team, `{}`)
			err = h.authorizeTaskMeta(context.Background(), req, "t1")
			if tc.wantErr == nil {
				if err != nil {
					t.Fatalf("err = %v, want nil", err)
				}
			} else if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if tc.wantHidden && !errors.Is(err, ErrACLHidden) {
				t.Fatalf("err = %v, want hidden ACL denial", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// TestPutTaskMetaRoleGateHTTP keeps the endpoint wiring honest: the broad
// meta document must reject a project contributor/reviewer before the store
// transaction can turn submitted into completed.
func TestPutTaskMetaRoleGateHTTP(t *testing.T) {
	cases := []struct {
		name       string
		actorID    string
		role       string
		wantStatus int
		wantHidden bool
	}{
		{name: "contributor", actorID: "alice", role: "contributor", wantStatus: http.StatusForbidden},
		{name: "reviewer", actorID: "alice", role: "reviewer", wantStatus: http.StatusForbidden},
		{name: "reader", actorID: "alice", role: "reader", wantStatus: http.StatusForbidden},
		{name: "outsider", actorID: "outsider", wantStatus: http.StatusNotFound, wantHidden: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			h := &Handler{Store: NewStore(db), ACL: NewACLEvaluator(NewStore(db))}
			mux := http.NewServeMux()
			h.RegisterAt(mux, "/internal/v1")
			mock.ExpectQuery(regexp.QuoteMeta("FROM tasks WHERE id = ?")).WithArgs("t1").
				WillReturnRows(taskListMockRows(taskListMockSpec{id: "t1", title: "t", status: "submitted"}))
			var members [][2]string
			if tc.role != "" {
				members = [][2]string{{tc.actorID, tc.role}}
			}
			expectACLLoad(mock, "p1", "team", members, nil)
			req := taskActionTestRequest(http.MethodPut, "/internal/v1/tasks/t1/meta", "human", tc.actorID, "", `{"status":"completed"}`)
			req.Header.Set("If-Match", "1")
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if w.Code != tc.wantStatus {
				t.Fatalf("status=%d want=%d body=%s", w.Code, tc.wantStatus, w.Body.String())
			}
			if tc.wantHidden && w.Header().Get("X-Atf-ACL-Hidden") != "1" {
				t.Fatalf("missing ACL-hidden marker: headers=%v", w.Header())
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
