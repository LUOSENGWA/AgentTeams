package task

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
)

// TestValidationErrorsReturn400 verifies that field-level validation failures
// map to 400 invalid_request via the ErrInvalidRequest sentinel instead of
// falling through to 500 internal. Every case below must reject before any
// DB access; the empty sqlmock expectation set enforces that.
func TestValidationErrorsReturn400(t *testing.T) {
	cases := []struct {
		name string
		path string
		body string
	}{
		{"template missing key", "/internal/v1/workflows/templates", "{\"name\":\"t\"}"},
		{"template invalid json", "/internal/v1/workflows/templates", "{bad json"},
		{"loop missing project and team", "/internal/v1/loops", "{\"name\":\"l\"}"},
		{"checkpoint invalid kind", "/internal/v1/tasks/task-1/checkpoints", "{\"kind\":\"bogus\"}"},

		{"project invalid json", "/internal/v1/projects", "{bad json"},
		{"project missing uid key name", "/internal/v1/projects", "{\"owner_scope\":\"team\"}"},
	}
	// The unblock kind validation is reachable only through the upsert path
	// (block transition), not the POST /unblock read route; test it directly.
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	mock.ExpectBegin()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := upsertUnblockConditionTx(context.Background(), tx, "task-1", "bogus", "x", time.Time{}, time.Now()); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("want ErrInvalidRequest, got %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// Unique-key violation (1062) maps to 409 conflict, not 500 internal.
	db2, mock2, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	mock2.ExpectBegin()
	mock2.ExpectQuery("SELECT current_version FROM workflow_templates WHERE template_id = ?").
		WithArgs("dup-tpl").
		WillReturnRows(sqlmock.NewRows([]string{"current_version"}))
	mock2.ExpectExec("INSERT INTO workflow_templates").
		WillReturnError(fmt.Errorf("Error 1062 (23000): Duplicate entry 'global---dup' for key 'uk_workflow_templates_key'"))
	mock2.ExpectRollback()
	h2 := &Handler{Store: NewStore(db2)}
	mux2 := http.NewServeMux()
	h2.RegisterAt(mux2, "/internal/v1")
	req2 := httptest.NewRequest(http.MethodPost, "/internal/v1/workflows/templates", strings.NewReader("{\"template_id\":\"dup-tpl\",\"key\":\"dup\",\"name\":\"dup\"}"))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("X-Atf-Actor-Type", "system")
	req2.Header.Set("X-Atf-Actor", "svc-test")
	w2 := httptest.NewRecorder()
	mux2.ServeHTTP(w2, req2)
	if w2.Code != http.StatusConflict {
		t.Fatalf("want 409 for duplicate key, got %d, body=%s", w2.Code, w2.Body.String())
	}
	if !strings.Contains(w2.Body.String(), "conflict") {
		t.Fatalf("want code conflict, body=%s", w2.Body.String())
	}
	if err := mock2.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			h := &Handler{Store: NewStore(db)}
			mux := http.NewServeMux()
			h.RegisterAt(mux, "/internal/v1")
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Atf-Actor-Type", "system")
			req.Header.Set("X-Atf-Actor", "svc-test")
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, req)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("want 400, got %d, body=%s", w.Code, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), "invalid_request") {
				t.Fatalf("want code invalid_request, body=%s", w.Body.String())
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatalf("unmet expectations: %v", err)
			}
		})
	}
}
