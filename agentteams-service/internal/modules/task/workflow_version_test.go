package task

import (
	"time"
	"context"
	"database/sql"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
)

// S1: the workflow instance view must expose the version counter so
// service-backed readers can anchor consistency checks (the service-side
// equivalent of the legacy meta ETag anchor).
func TestGetProjectWorkflowExposesVersion(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()
	s := &Store{DB: db}

	mock.ExpectQuery("SELECT instance_id, status, version, COALESCE\\(template_id, ''\\), COALESCE\\(template_version, 0\\) FROM workflow_instances").
		WithArgs("p1").
		WillReturnRows(sqlmock.NewRows([]string{"instance_id", "status", "version", "template_id", "template_version"}).AddRow("inst-1", "active", int64(7), "tpl-1", int64(3)))
	mock.ExpectQuery("FROM workflow_nodes").
		WithArgs("inst-1").
		WillReturnRows(sqlmock.NewRows([]string{"node_key", "title", "status", "task_id", "config_json", "node_type", "child_instance_id"}).
			AddRow("n1", "node one", "in_progress", "t1", `{"legacy_status":"in_progress","position":0}`, "task", ""))
	mock.ExpectQuery("FROM workflow_edges").
		WithArgs("inst-1").
		WillReturnRows(sqlmock.NewRows([]string{"from_node", "to_node"}))
	mock.ExpectQuery("FROM projects WHERE project_uid").
		WithArgs("p1").
		WillReturnRows(sqlmock.NewRows([]string{"project_key", "name", "status", "metadata_json"}).
			AddRow("proj-1", "Project One", "active", `{"team_id":"team-a","plan_type":"task","mode":"standard"}`))
	mock.ExpectQuery("FROM loops WHERE project_uid").
		WithArgs("p1").
		WillReturnError(sql.ErrNoRows)

	view, err := s.GetProjectWorkflow(context.Background(), "p1")
	if err != nil {
		t.Fatalf("GetProjectWorkflow: %v", err)
	}
	if view.Version != 7 {
		t.Fatalf("version = %d, want 7", view.Version)
	}
	if view.TemplateID != "tpl-1" || view.TemplateVersion != 3 {
		t.Fatalf("template pin = %q/%d, want tpl-1/3", view.TemplateID, view.TemplateVersion)
	}
	if view.InstanceID != "inst-1" || view.Status != "active" {
		t.Fatalf("view = %+v, want inst-1/active", view)
	}
	if len(view.Nodes) != 1 || view.Nodes[0].NodeKey != "n1" || view.Nodes[0].TaskID != "t1" {
		t.Fatalf("nodes = %+v", view.Nodes)
	}
	// F1: the five-tuple is computed from the same facts; an in-progress
	// legacy node is not a next candidate, values count by normalized status.
	if len(view.Next) != 0 {
		t.Fatalf("next = %v, want empty", view.Next)
	}
	if view.Values == nil || view.Values.TaskCount["in-progress"] != 1 {
		t.Fatalf("values = %+v, want one in-progress", view.Values)
	}
	if view.ProjectID != "proj-1" || view.TeamID != "team-a" || view.PlanType != "task" || view.Mode != "standard" {
		t.Fatalf("project fields = %+v", view)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

// A missing project instance is still ErrNotFound (the 404 fallback
// contract the controller reader relies on).
func TestGetProjectWorkflowNotFound(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()
	s := &Store{DB: db}
	mock.ExpectQuery("SELECT instance_id, status, version, COALESCE\\(template_id, ''\\), COALESCE\\(template_version, 0\\) FROM workflow_instances").
		WithArgs("nope").
		WillReturnError(sql.ErrNoRows)
	if _, err := s.GetProjectWorkflow(context.Background(), "nope"); err != ErrNotFound {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestListWorkflowTemplateVersions(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()
	s := &Store{DB: db}
	mock.ExpectQuery("SELECT version, status, COALESCE\\(published_at, ''\\) FROM workflow_template_versions WHERE template_id = \\? ORDER BY version").
		WithArgs("tpl-1").
		WillReturnRows(sqlmock.NewRows([]string{"version", "status", "published_at"}).
			AddRow(1, "published", "2026-12-20T00:00:00Z").
			AddRow(2, "draft", ""))
	list, err := s.ListWorkflowTemplateVersions(context.Background(), "tpl-1")
	if err != nil {
		t.Fatalf("ListWorkflowTemplateVersions: %v", err)
	}
	if len(list) != 2 || list[0].Version != 1 || list[0].Status != "published" || list[0].PublishedAt != "2026-12-20T00:00:00Z" || list[1].Version != 2 || list[1].Status != "draft" || list[1].PublishedAt != "" {
		t.Fatalf("list = %+v", list)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}

func TestArtifactsForProjectsEmptyAndQuery(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()
	s := &Store{DB: db}
	// Empty UID set: no query, empty page.
	list, err := s.ArtifactsForProjects(context.Background(), nil, 0, 0)
	if err != nil || len(list) != 0 {
		t.Fatalf("empty set: list=%v err=%v", list, err)
	}
	// Two UIDs: IN placeholders duplicated (project_uid + scope_id), then limit/offset.
	mock.ExpectQuery("SELECT .+ FROM task_artifacts WHERE project_uid IN \\(\\?,\\?\\) OR \\(scope_kind = 'project' AND scope_id IN \\(\\?,\\?\\)\\) ORDER BY created_at DESC, artifact_id DESC LIMIT \\? OFFSET \\?").
		WithArgs("p1", "p2", "p1", "p2", 50, 0).
		WillReturnRows(sqlmock.NewRows([]string{"artifact_id", "name", "object_key", "provider", "bucket", "version_id", "etag", "snapshot_id", "size", "version", "sha256", "created_at", "task_id", "project_uid", "content_type", "source", "scope_kind", "scope_id", "kind", "state", "content_ref_json", "provenance_json", "declared_flag"}).
			AddRow("a1", "doc", "shared/doc.md", "", "", "", "", "", int64(10), int64(1), "", time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC), "", "p1", "", "", "project", "p1", "file", "active", "", "", int64(0)))
	list, err = s.ArtifactsForProjects(context.Background(), []string{"p1", "p2"}, 0, 0)
	if err != nil {
		t.Fatalf("ArtifactsForProjects: %v", err)
	}
	if len(list) != 1 || list[0].ArtifactID != "a1" || list[0].ScopeID != "p1" {
		t.Fatalf("list = %+v", list)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("unmet expectations: %v", err)
	}
}
