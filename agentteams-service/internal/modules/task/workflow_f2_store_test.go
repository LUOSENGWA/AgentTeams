// F2 store-level tests: workstream lazy generation (U6), idempotency,
// team-partition reads (16 section 10: cross-team 404), and list scoping.
package task

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
)

func TestEnsureWorkstreamInstance(t *testing.T) {
	t.Run("lazy chain creates project instance and workstream", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatalf("sqlmock.New: %v", err)
		}
		t.Cleanup(func() { db.Close() })
		s := &Store{DB: db}
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT instance_id FROM workflow_instances WHERE project_uid").
			WithArgs("p1", "default").
			WillReturnError(sql.ErrNoRows)
		mock.ExpectExec("INSERT INTO workflow_instances \\(instance_id, project_uid, scope, instance_key").
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec("INSERT INTO workflow_events.*'instantiated'").
			WillReturnResult(sqlmock.NewResult(2, 1))
		mock.ExpectQuery("scope = \\? AND team_uid").
			WithArgs("p1", "workstream", "team-a", "team-team-a").
			WillReturnError(sql.ErrNoRows)
		mock.ExpectExec("INSERT INTO workflow_instances \\(instance_id, project_uid, team_uid, parent_instance_id").
			WillReturnResult(sqlmock.NewResult(3, 1))
		mock.ExpectExec("INSERT INTO workflow_events.*'workstream_created'").
			WillReturnResult(sqlmock.NewResult(4, 1))
		mock.ExpectExec("INSERT INTO workflow_nodes.*ON DUPLICATE KEY UPDATE").
			WillReturnResult(sqlmock.NewResult(5, 1))
		mock.ExpectCommit()
		rep, err := s.EnsureWorkstreamInstance(context.Background(), "p1", "team-a", Actor{ID: "u1"})
		if err != nil {
			t.Fatalf("Ensure: %v", err)
		}
		if !rep.Created || !rep.ProjectInstanceCreated {
			t.Fatalf("rep = %+v, want both created", rep)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("expectations: %v", err)
		}
	})
	t.Run("idempotent second call", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatalf("sqlmock.New: %v", err)
		}
		t.Cleanup(func() { db.Close() })
		s := &Store{DB: db}
		mock.ExpectBegin()
		mock.ExpectQuery("SELECT instance_id FROM workflow_instances WHERE project_uid").
			WithArgs("p1", "default").
			WillReturnRows(sqlmock.NewRows([]string{"instance_id"}).AddRow("pi1"))
		mock.ExpectQuery("scope = \\? AND team_uid").
			WithArgs("p1", "workstream", "team-a", "team-team-a").
			WillReturnRows(sqlmock.NewRows([]string{"instance_id"}).AddRow("ws1"))
		mock.ExpectExec("INSERT INTO workflow_nodes.*ON DUPLICATE KEY UPDATE").
			WillReturnResult(sqlmock.NewResult(6, 1))
		mock.ExpectCommit()
		rep, err := s.EnsureWorkstreamInstance(context.Background(), "p1", "team-a", Actor{ID: "u1"})
		if err != nil {
			t.Fatalf("Ensure: %v", err)
		}
		if rep.Created || rep.ProjectInstanceCreated {
			t.Fatalf("rep = %+v, want no creation", rep)
		}
		if rep.InstanceID != "ws1" || rep.ProjectInstanceID != "pi1" {
			t.Fatalf("ids = %+v, want ws1/pi1", rep)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("expectations: %v", err)
		}
	})
	t.Run("blank team rejected", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatalf("sqlmock.New: %v", err)
		}
		t.Cleanup(func() { db.Close() })
		s := &Store{DB: db}
		mock.ExpectBegin()
		mock.ExpectRollback()
		if _, err := s.EnsureWorkstreamInstance(context.Background(), "p1", "  ", Actor{ID: "u1"}); err == nil {
			t.Fatal("want error for blank team")
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("expectations: %v", err)
		}
	})
}

func TestGetWorkstreamInstance(t *testing.T) {
	instanceRows := func() *sqlmock.Rows {
		return sqlmock.NewRows([]string{"instance_id", "project_uid", "team_uid", "parent_instance_id", "status", "version", "owner"}).
			AddRow("ws1", "p1", "team-b", "pi1", "active", 1, "team-a")
	}
	lookup := func(mock sqlmock.Sqlmock) {
		mock.ExpectQuery("SELECT wi\\.instance_id, wi\\.project_uid, wi\\.team_uid").
			WithArgs("p1", "workstream", "team-b", "team-team-b").
			WillReturnRows(instanceRows())
	}
	t.Run("own team", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatalf("sqlmock.New: %v", err)
		}
		t.Cleanup(func() { db.Close() })
		s := &Store{DB: db}
		lookup(mock)
		mock.ExpectQuery("SELECT node_key, title, status").
			WillReturnRows(sqlmock.NewRows([]string{"node_key", "title", "status", "task_id"}).AddRow("t1", "Task one", "planned", "t1"))
		mock.ExpectQuery("SELECT from_node, to_node FROM workflow_edges").
			WillReturnRows(sqlmock.NewRows([]string{"from_node", "to_node"}))
		v, err := s.GetWorkstreamInstance(context.Background(), "p1", "team-b", "team-b")
		if err != nil {
			t.Fatalf("Get: %v", err)
		}
		if v.InstanceID != "ws1" || len(v.Nodes) != 1 || v.Nodes[0].TaskID != "t1" {
			t.Fatalf("view = %+v", v)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("expectations: %v", err)
		}
	})
	t.Run("project owner team", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatalf("sqlmock.New: %v", err)
		}
		t.Cleanup(func() { db.Close() })
		s := &Store{DB: db}
		lookup(mock)
		mock.ExpectQuery("SELECT node_key, title, status").
			WillReturnRows(sqlmock.NewRows([]string{"node_key", "title", "status", "task_id"}))
		mock.ExpectQuery("SELECT from_node, to_node FROM workflow_edges").
			WillReturnRows(sqlmock.NewRows([]string{"from_node", "to_node"}))
		if _, err := s.GetWorkstreamInstance(context.Background(), "p1", "team-b", "team-a"); err != nil {
			t.Fatalf("Get: %v", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("expectations: %v", err)
		}
	})
	t.Run("cross team is 404", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatalf("sqlmock.New: %v", err)
		}
		t.Cleanup(func() { db.Close() })
		s := &Store{DB: db}
		lookup(mock)
		if _, err := s.GetWorkstreamInstance(context.Background(), "p1", "team-b", "team-c"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("expectations: %v", err)
		}
	})
	t.Run("empty caller is 404 fail-closed", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatalf("sqlmock.New: %v", err)
		}
		t.Cleanup(func() { db.Close() })
		s := &Store{DB: db}
		lookup(mock)
		if _, err := s.GetWorkstreamInstance(context.Background(), "p1", "team-b", ""); !errors.Is(err, ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("expectations: %v", err)
		}
	})
	t.Run("missing instance is 404", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatalf("sqlmock.New: %v", err)
		}
		t.Cleanup(func() { db.Close() })
		s := &Store{DB: db}
		mock.ExpectQuery("SELECT wi\\.instance_id, wi\\.project_uid, wi\\.team_uid").
			WithArgs("p1", "workstream", "team-b", "team-team-b").
			WillReturnError(sql.ErrNoRows)
		if _, err := s.GetWorkstreamInstance(context.Background(), "p1", "team-b", "team-b"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("expectations: %v", err)
		}
	})
}

func TestListProjectWorkstreams(t *testing.T) {
	t.Run("owner team sees all", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatalf("sqlmock.New: %v", err)
		}
		t.Cleanup(func() { db.Close() })
		s := &Store{DB: db}
		mock.ExpectQuery("FROM projects WHERE project_uid").
			WithArgs("p1").
			WillReturnRows(sqlmock.NewRows([]string{"owner"}).AddRow("team-a"))
		mock.ExpectQuery("SELECT wi\\.instance_id, wi\\.team_uid").
			WillReturnRows(sqlmock.NewRows([]string{"instance_id", "team_uid", "status", "version", "node_count"}).
				AddRow("ws1", "team-a", "active", 1, 2).
				AddRow("ws2", "team-b", "active", 1, 5))
		out, err := s.ListProjectWorkstreams(context.Background(), "p1", "team-a")
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		if len(out) != 2 {
			t.Fatalf("len = %d, want 2", len(out))
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("expectations: %v", err)
		}
	})
	t.Run("member team sees only own", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatalf("sqlmock.New: %v", err)
		}
		t.Cleanup(func() { db.Close() })
		s := &Store{DB: db}
		mock.ExpectQuery("FROM projects WHERE project_uid").
			WithArgs("p1").
			WillReturnRows(sqlmock.NewRows([]string{"owner"}).AddRow("team-a"))
		mock.ExpectQuery("SELECT wi\\.instance_id, wi\\.team_uid").
			WillReturnRows(sqlmock.NewRows([]string{"instance_id", "team_uid", "status", "version", "node_count"}).
				AddRow("ws1", "team-a", "active", 1, 2).
				AddRow("ws2", "team-b", "active", 1, 5))
		out, err := s.ListProjectWorkstreams(context.Background(), "p1", "team-b")
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		if len(out) != 1 || out[0].TeamID != "team-b" {
			t.Fatalf("out = %+v, want only team-b", out)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("expectations: %v", err)
		}
	})
	t.Run("empty caller is 404 fail-closed", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatalf("sqlmock.New: %v", err)
		}
		t.Cleanup(func() { db.Close() })
		s := &Store{DB: db}
		mock.ExpectQuery("FROM projects WHERE project_uid").
			WithArgs("p1").
			WillReturnRows(sqlmock.NewRows([]string{"owner"}).AddRow("team-a"))
		if _, err := s.ListProjectWorkstreams(context.Background(), "p1", ""); !errors.Is(err, ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("expectations: %v", err)
		}
	})
	t.Run("missing project is 404", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatalf("sqlmock.New: %v", err)
		}
		t.Cleanup(func() { db.Close() })
		s := &Store{DB: db}
		mock.ExpectQuery("FROM projects WHERE project_uid").
			WithArgs("p1").
			WillReturnError(sql.ErrNoRows)
		if _, err := s.ListProjectWorkstreams(context.Background(), "p1", "team-a"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
		if err := mock.ExpectationsWereMet(); err != nil {
			t.Fatalf("expectations: %v", err)
		}
	})
}

// TestCreateLazyWorkstream pins the U6 hook: the first task created for a
// project dispatch team creates the workstream instance in the same
// transaction as the task row.
func TestCreateLazyWorkstream(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	s := &Store{DB: db}
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO tasks").WillReturnResult(sqlmock.NewResult(1, 1))
	// Project instance already exists (created by an earlier import).
	mock.ExpectQuery("SELECT instance_id FROM workflow_instances WHERE project_uid").
		WithArgs("p1", "default").
		WillReturnRows(sqlmock.NewRows([]string{"instance_id"}).AddRow("pi1"))
	// The workstream does not exist yet: create it + event + node.
	mock.ExpectQuery("scope = \\? AND team_uid").
		WithArgs("p1", "workstream", "team-a", "team-team-a").
		WillReturnError(sql.ErrNoRows)
	mock.ExpectExec("INSERT INTO workflow_instances \\(instance_id, project_uid, team_uid, parent_instance_id").
		WillReturnResult(sqlmock.NewResult(2, 1))
	mock.ExpectExec("INSERT INTO workflow_events.*'workstream_created'").
		WillReturnResult(sqlmock.NewResult(3, 1))
	mock.ExpectExec("INSERT INTO workflow_nodes.*ON DUPLICATE KEY UPDATE").
		WillReturnResult(sqlmock.NewResult(4, 1))
	// The task event and the audit record.
	mock.ExpectQuery("SELECT COALESCE\\(MAX\\(seq\\), 0\\) \\+ 1 FROM task_events").
		WillReturnRows(sqlmock.NewRows([]string{"seq"}).AddRow(1))
	mock.ExpectExec("INSERT INTO task_events").WillReturnResult(sqlmock.NewResult(5, 1))
	mock.ExpectExec("INSERT INTO .*audit_events").WillReturnResult(sqlmock.NewResult(6, 1))
	mock.ExpectCommit()
	tk := &Task{ID: "t1", ProjectUID: "p1", TeamID: "team-a", Title: "first team task"}
	if _, err := s.Create(context.Background(), tk, Actor{ID: "u1"}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("expectations: %v", err)
	}
}
