package task

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

// TestGetProjectEnforcesReadACL verifies GET /projects/{uid} is read-gated by
// the project ACL matrix (P0-10): members/viewers/owners read, outsiders are
// denied before the project row is served.
func TestGetProjectEnforcesReadACL(t *testing.T) {
	const uid = "prj-t"
	cases := []struct {
		name  string
		ctype string
		cid   string
		team  string
		role  string // member row role for cid; "" = no membership
		want  int
	}{
		{name: "system actor reads", ctype: "system", cid: "svc-x", want: http.StatusOK},
		{name: "member reads", ctype: "human", cid: "h-m", role: "member", want: http.StatusOK},
		{name: "viewer reads", ctype: "human", cid: "h-v", role: "viewer", want: http.StatusOK},
		{name: "owner team reads", ctype: "human", cid: "h-t", team: "team-1", want: http.StatusOK},
		{name: "outsider denied", ctype: "human", cid: "h-o", want: http.StatusForbidden},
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

			now := time.Now()
			// Authorize always loads the project ACL (owner row, members, teams).
			mock.ExpectQuery(regexp.QuoteMeta("SELECT COALESCE(owner_type,''), COALESCE(owner_id,''), COALESCE(owner_team_id,'') FROM projects WHERE project_uid = ?")).
				WithArgs(uid).
				WillReturnRows(sqlmock.NewRows([]string{"owner_type", "owner_id", "owner_team_id"}).AddRow("team", "", "team-1"))
			mrows := sqlmock.NewRows([]string{"principal_uid", "role"})
			if tc.role != "" {
				mrows.AddRow(tc.cid, tc.role)
			}
			mock.ExpectQuery(regexp.QuoteMeta("SELECT principal_uid, role FROM project_members WHERE project_uid = ?")).
				WithArgs(uid).
				WillReturnRows(mrows)
			mock.ExpectQuery(regexp.QuoteMeta("SELECT team_uid, access_mode FROM project_teams WHERE project_uid = ?")).
				WithArgs(uid).
				WillReturnRows(sqlmock.NewRows([]string{"team_uid", "access_mode"}))
			if tc.want == http.StatusOK {
				mock.ExpectQuery(regexp.QuoteMeta("FROM projects WHERE project_uid = ?")).
					WithArgs(uid).
					WillReturnRows(sqlmock.NewRows([]string{
						"project_uid", "project_key", "owner_scope", "owner_team_id", "name", "status",
						"created_by_type", "created_by_id", "pause_sources_json", "version", "created_at", "updated_at",
					}).AddRow(uid, "key-t", "team", "team-1", "name-t", "active", "team", "", []byte{}, int64(1), now, now))
			}

			req := httptest.NewRequest(http.MethodGet, "/internal/v1/projects/"+uid, nil)
			req.Header.Set("X-Atf-Actor-Type", tc.ctype)
			req.Header.Set("X-Atf-Actor", tc.cid)
			if tc.team != "" {
				req.Header.Set("X-Atf-Team", tc.team)
			}
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Fatalf("want %d, got %d, body=%s", tc.want, w.Code, w.Body.String())
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatalf("unmet expectations: %v", err)
			}
		})
	}
}

// TestGetProjectUnknownReturns404 pins the unknown-project semantics for the
// ACL-gated metadata read: authorization stays closed, but the handler
// surfaces 404 not_found (not 403) so API callers can distinguish "does not
// exist" from "denied" - matching the pre-ACL gateway contract.
func TestGetProjectUnknownReturns404(t *testing.T) {
	cases := []struct {
		name  string
		ctype string
		cid   string
	}{
		{name: "system actor", ctype: "system", cid: "svc-x"},
		{name: "outsider", ctype: "human", cid: "h-o"},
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
			mock.ExpectQuery(regexp.QuoteMeta("SELECT COALESCE(owner_type,''), COALESCE(owner_id,''), COALESCE(owner_team_id,'') FROM projects WHERE project_uid = ?")).
				WithArgs("zz-miss").
				WillReturnRows(sqlmock.NewRows([]string{"owner_type", "owner_id", "owner_team_id"}))
			req := httptest.NewRequest(http.MethodGet, "/internal/v1/projects/zz-miss", nil)
			req.Header.Set("X-Atf-Actor-Type", tc.ctype)
			req.Header.Set("X-Atf-Actor", tc.cid)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if w.Code != http.StatusNotFound {
				t.Fatalf("want 404, got %d, body=%s", w.Code, w.Body.String())
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatalf("unmet expectations: %v", err)
			}
		})
	}
}
