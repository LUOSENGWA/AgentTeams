package task

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// ValidationError is one legacy-import rule violation (13/28 §9).
type ValidationError struct {
	Code     string `json:"code"`
	EntityID string `json:"entity_id,omitempty"`
	Field    string `json:"field,omitempty"`
	Message  string `json:"message"`
}

// ValidationReport is the V1-V9 outcome for one legacy project.
type ValidationReport struct {
	Errors       []ValidationError `json:"errors"`
	Quarantined  []string          `json:"quarantined,omitempty"`
	StatusMapped int               `json:"status_mapped"`
}

var roomIDPattern = regexp.MustCompile(`^![^:]+:.+$`)

var extraLegacyStatus = map[string]State{
	"todo":    StatePlanned,
	"active":  StateInProgress,
	"done":    StateCompleted,
	"failed":  StateRevision,
	"review":  StateSubmitted,
	"waiting": StateBlocked,
}

func legacyStatusKnown(s string) (State, bool) {
	k := strings.ToLower(strings.TrimSpace(s))
	if st, ok := legacyStatusToState[k]; ok {
		return st, true
	}
	if st, ok := extraLegacyStatus[k]; ok {
		return st, true
	}
	return StatePlanned, false
}

// ValidateLegacyProject applies the import rules that do not need a live
// DB (V1/V2/V4/V5/V6/V8/V9). V3/V7/V12 are handled by the importer.
func ValidateLegacyProject(meta map[string]any, dirName string) *ValidationReport {
	rep := &ValidationReport{}
	if meta == nil {
		rep.Errors = append(rep.Errors, ValidationError{Code: "V1", Message: "meta.json is missing or empty"})
		return rep
	}
	projectID := metaString(meta, "project_id")
	if projectID == "" {
		projectID = metaString(meta, "id")
	}
	if dirName != "" && projectID != "" && projectID != dirName {
		rep.Errors = append(rep.Errors, ValidationError{Code: "V2", EntityID: projectID, Message: "project id does not match directory name"})
	}
	if room := metaString(meta, "room_id"); room != "" && !roomIDPattern.MatchString(room) {
		rep.Errors = append(rep.Errors, ValidationError{Code: "V6", EntityID: projectID, Field: "room_id", Message: "invalid matrix room id"})
	}
	for _, field := range []string{"created_at", "updated_at", "completed_at", "confirmed_at"} {
		if v := metaString(meta, field); v != "" {
			if _, err := time.Parse(time.RFC3339, v); err != nil {
				rep.Errors = append(rep.Errors, ValidationError{Code: "V8", EntityID: projectID, Field: field, Message: "time is not RFC3339"})
			}
		}
	}
	tasks := legacyTasks(meta)
	known := map[string]bool{}
	for _, t := range tasks {
		id := metaString(t, "task_id")
		if id != "" {
			known[id] = true
		}
	}
	for _, t := range tasks {
		id := metaString(t, "task_id")
		if raw := metaString(t, "status"); raw != "" {
			if _, ok := legacyStatusKnown(raw); ok {
				rep.StatusMapped++
			} else {
				rep.Errors = append(rep.Errors, ValidationError{Code: "V4", EntityID: id, Field: "status", Message: "unknown legacy status " + raw})
				rep.Quarantined = append(rep.Quarantined, id)
			}
		}
		if room := metaString(t, "room_id"); room != "" && !roomIDPattern.MatchString(room) {
			rep.Errors = append(rep.Errors, ValidationError{Code: "V6", EntityID: id, Field: "room_id", Message: "invalid matrix room id"})
		}
		for _, field := range []string{"created_at", "updated_at", "completed_at", "confirmed_at"} {
			if v := metaString(t, field); v != "" {
				if _, err := time.Parse(time.RFC3339, v); err != nil {
					rep.Errors = append(rep.Errors, ValidationError{Code: "V8", EntityID: id, Field: field, Message: "time is not RFC3339"})
				}
			}
		}
		for _, dep := range metaStrings(t, "depends_on") {
			if dep == id {
				rep.Errors = append(rep.Errors, ValidationError{Code: "V5", EntityID: id, Field: "depends_on", Message: "self dependency"})
			} else if !known[dep] {
				rep.Errors = append(rep.Errors, ValidationError{Code: "V5", EntityID: id, Field: "depends_on", Message: "dependency target not in payload: " + dep})
			}
		}
		for _, f := range metaStrings(t, "artifacts") {
			if strings.HasPrefix(f, "/") || strings.Contains(f, "..") {
				rep.Errors = append(rep.Errors, ValidationError{Code: "V9", EntityID: id, Field: "artifacts", Message: "unsafe artifact path"})
			}
		}
	}
	if cycle := detectDependencyCycle(tasks); cycle != "" {
		rep.Errors = append(rep.Errors, ValidationError{Code: "V5", EntityID: cycle, Field: "depends_on", Message: "dependency cycle"})
	}
	return rep
}

func detectDependencyCycle(tasks []map[string]any) string {
	graph := map[string][]string{}
	for _, t := range tasks {
		id := metaString(t, "task_id")
		if id == "" {
			continue
		}
		for _, dep := range metaStrings(t, "depends_on") {
			if dep != id {
				graph[id] = append(graph[id], dep)
			}
		}
	}
	const (
		white = 0
		gray  = 1
		black = 2
	)
	color := map[string]int{}
	var visit func(string) string
	visit = func(n string) string {
		color[n] = gray
		for _, dep := range graph[n] {
			if color[dep] == gray {
				return n
			}
			if color[dep] == white {
				if bad := visit(dep); bad != "" {
					return bad
				}
			}
		}
		color[n] = black
		return ""
	}
	for id := range graph {
		if color[id] == white {
			if bad := visit(id); bad != "" {
				return bad
			}
		}
	}
	return ""
}

// LegacyImportRequest is one legacy meta import (single project).
type LegacyImportRequest struct {
	Source     string
	Scope      string
	Path       string
	SHA256     string
	DirName    string
	ProjectUID string
	Meta       map[string]any
	DryRun     bool
}

// Reconciliation is the V12 pre/post count check.
type Reconciliation struct {
	BeforeTasks   int     `json:"before_tasks"`
	ExpectedTasks int     `json:"expected_tasks"`
	ActualTasks   int     `json:"actual_tasks"`
	ExpectedEdges int     `json:"expected_edges"`
	ActualEdges   int     `json:"actual_edges"`
	Threshold     float64 `json:"threshold"`
	OK            bool    `json:"ok"`
}

// LegacyImportReport is the result of one legacy import.
type LegacyImportReport struct {
	BatchID        string                `json:"batch_id"`
	Reused         bool                  `json:"reused"`
	DryRun         bool                  `json:"dry_run"`
	Validation     *ValidationReport     `json:"validation"`
	Workflow       *WorkflowImportReport `json:"workflow,omitempty"`
	Tasks          *TaskImportReport     `json:"tasks,omitempty"`
	Reconciliation *Reconciliation       `json:"reconciliation,omitempty"`
	Conflicts      int                   `json:"conflicts"`
}

// reconcileImport checks that the rows the import claims to have created are
// actually present (V12). A tolerance of importReconcileThreshold absorbs
// pre-existing live rows; a larger gap aborts the batch.
func (s *Store) reconcileImport(ctx context.Context, projectUID string, wf *WorkflowImportReport, beforeTasks int, tk *TaskImportReport) (*Reconciliation, error) {
	rec := &Reconciliation{BeforeTasks: beforeTasks, ExpectedTasks: beforeTasks + tk.Inserted, ExpectedEdges: wf.Edges, Threshold: importReconcileThreshold}
	if err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM tasks WHERE project_uid = ?", projectUID).Scan(&rec.ActualTasks); err != nil {
		return nil, fmt.Errorf("task: reconcile tasks: %w", err)
	}
	if wf.InstanceID != "" {
		if err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM workflow_edges WHERE instance_id = ? AND edge_type = 'depends_on'", wf.InstanceID).Scan(&rec.ActualEdges); err != nil {
			return nil, fmt.Errorf("task: reconcile edges: %w", err)
		}
	}
	diff := func(want, got int) float64 {
		if want == 0 {
			if got == 0 {
				return 0
			}
			return 1
		}
		ratio := float64(got-want) / float64(want)
		if ratio < 0 {
			ratio = -ratio
		}
		return ratio
	}
	rec.OK = diff(rec.ExpectedTasks, rec.ActualTasks) <= rec.Threshold && diff(rec.ExpectedEdges, rec.ActualEdges) <= rec.Threshold
	return rec, nil
}

const importReconcileThreshold = 0.10

// ImportBatch is one import_batches row.
type ImportBatch struct {
	ID           string          `json:"id"`
	Source       string          `json:"source"`
	Scope        string          `json:"scope"`
	Path         string          `json:"path,omitempty"`
	ContentSHA   string          `json:"content_sha256,omitempty"`
	Status       string          `json:"status"`
	Stats        json.RawMessage `json:"stats,omitempty"`
	Errors       json.RawMessage `json:"errors,omitempty"`
	StartedAt    time.Time       `json:"started_at"`
	FinishedAt   time.Time       `json:"finished_at,omitempty"`
	RolledBackAt time.Time       `json:"rolled_back_at,omitempty"`
}

func contentHash(v any) string {
	raw, _ := json.Marshal(v)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ImportLegacyProject validates and imports one legacy project meta.
func (s *Store) ImportLegacyProject(ctx context.Context, req LegacyImportRequest, a Actor) (*LegacyImportReport, error) {
	if req.Source == "" {
		req.Source = "legacy-meta"
	}
	if req.Scope == "" {
		req.Scope = "global"
	}
	if strings.TrimSpace(req.ProjectUID) == "" {
		return nil, invalidRequest("task: import legacy: project_uid is required (map the legacy project_id first)")
	}
	val := ValidateLegacyProject(req.Meta, req.DirName)
	rep := &LegacyImportReport{DryRun: req.DryRun, Validation: val}
	if req.DryRun {
		return rep, nil
	}
	if req.SHA256 == "" {
		req.SHA256 = contentHash(req.Meta)
	}
	// Idempotent rerun: same source/path/content already completed.
	var existingID string
	// NULL-safe path equality: pathless imports store NULL, and NULL = NULL
	// never matches, which broke idempotent reruns (duplicate batches).
	err := s.DB.QueryRowContext(ctx, "SELECT id FROM import_batches WHERE source = ? AND path <=> ? AND content_sha256 = ? AND status = 'completed' LIMIT 1", req.Source, nullStr(req.Path), req.SHA256).Scan(&existingID)
	if err == nil {
		rep.BatchID, rep.Reused = existingID, true
		return rep, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("task: import legacy lookup: %w", err)
	}
	now := s.now()
	var beforeTasks int
	if err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM tasks WHERE project_uid = ?", req.ProjectUID).Scan(&beforeTasks); err != nil {
		return nil, fmt.Errorf("task: import legacy pre-count: %w", err)
	}
	batchID := NewID()
	errJSON, _ := json.Marshal(val.Errors)
	if _, err := s.DB.ExecContext(ctx, "INSERT INTO import_batches (id, source, scope, path, content_sha256, status, stats_json, errors_json, started_at) VALUES (?, ?, ?, ?, ?, 'running', NULL, ?, ?)",
		batchID, req.Source, req.Scope, nullStr(req.Path), nullStr(req.SHA256), string(errJSON), now); err != nil {
		return nil, fmt.Errorf("task: import legacy batch: %w", err)
	}
	finish := func(status string, stats map[string]any) error {
		raw, _ := json.Marshal(stats)
		_, err := s.DB.ExecContext(ctx, "UPDATE import_batches SET status = ?, stats_json = ?, finished_at = ? WHERE id = ?", status, string(raw), s.now(), batchID)
		return err
	}
	projKey := metaString(req.Meta, "project_id")
	if projKey != "" {
		if _, err := s.DB.ExecContext(ctx, "INSERT INTO project_aliases (alias_key, project_uid, source, created_at) VALUES (?, ?, 'legacy', ?) ON DUPLICATE KEY UPDATE project_uid = VALUES(project_uid)", projKey, req.ProjectUID, now); err != nil {
			_ = finish("failed", map[string]any{"error": "project alias"})
			return nil, fmt.Errorf("task: import legacy alias: %w", err)
		}
	}
	wf, err := s.ImportProjectWorkflow(ctx, req.ProjectUID, req.Meta, a)
	if err != nil {
		_ = finish("failed", map[string]any{"error": err.Error()})
		return nil, err
	}
	tk, err := s.importProjectTasks(ctx, req.ProjectUID, req.Meta, a, batchID)
	if err != nil {
		_ = finish("failed", map[string]any{"error": err.Error()})
		return nil, err
	}
	var conflicts int
	if err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM import_conflicts WHERE batch_id = ?", batchID).Scan(&conflicts); err != nil {
		return nil, fmt.Errorf("task: import legacy conflicts: %w", err)
	}
	rec, err := s.reconcileImport(ctx, req.ProjectUID, wf, beforeTasks, tk)
	if err != nil {
		_ = finish("failed", map[string]any{"error": err.Error()})
		return nil, err
	}
	if !rec.OK {
		raw, _ := json.Marshal(rec)
		_, _ = s.DB.ExecContext(ctx, "UPDATE import_batches SET status = 'failed', errors_json = ?, finished_at = ? WHERE id = ?", string(raw), s.now(), batchID)
		return nil, fmt.Errorf("task: import legacy reconciliation failed for batch %s: tasks %d/%d edges %d/%d", batchID, rec.ActualTasks, rec.ExpectedTasks, rec.ActualEdges, rec.ExpectedEdges)
	}
	if _, err := s.DB.ExecContext(ctx, "INSERT INTO legacy_sources (id, scope, path, sha256, imported_at) VALUES (?, ?, ?, ?, ?) ON DUPLICATE KEY UPDATE sha256 = VALUES(sha256), imported_at = VALUES(imported_at)", NewID(), req.Scope, req.Path, req.SHA256, now); err != nil {
		return nil, fmt.Errorf("task: import legacy source: %w", err)
	}
	for _, id := range tk.InsertedIDs {
		if _, err := s.DB.ExecContext(ctx, "INSERT IGNORE INTO import_rows (id, batch_id, entity_type, entity_id, content_hash, created_at) VALUES (?, ?, 'task', ?, NULL, ?)", NewID(), batchID, id, now); err != nil {
			return nil, fmt.Errorf("task: import legacy row: %w", err)
		}
	}
	if wf.InstanceID != "" {
		if _, err := s.DB.ExecContext(ctx, "INSERT IGNORE INTO import_rows (id, batch_id, entity_type, entity_id, content_hash, created_at) VALUES (?, ?, 'workflow_instance', ?, NULL, ?)", NewID(), batchID, wf.InstanceID, now); err != nil {
			return nil, fmt.Errorf("task: import legacy workflow row: %w", err)
		}
	}
	stats := map[string]any{
		"validation_errors": len(val.Errors), "quarantined": len(val.Quarantined),
		"tasks": tk.Tasks, "inserted": tk.Inserted, "existing": tk.Existing,
		"nodes": wf.Nodes, "edges": wf.Edges,
		"conflicts": conflicts, "reconciliation": rec,
	}
	if err := finish("completed", stats); err != nil {
		return nil, err
	}
	rep.BatchID, rep.Workflow, rep.Tasks, rep.Reconciliation, rep.Conflicts = batchID, wf, tk, rec, conflicts
	return rep, nil
}

// GetImportBatch reads one batch.
func (s *Store) GetImportBatch(ctx context.Context, id string) (*ImportBatch, error) {
	var b ImportBatch
	var path, sha sql.NullString
	var stats, errs []byte
	var finished, rolled sql.NullTime
	err := s.DB.QueryRowContext(ctx, "SELECT id, source, scope, path, content_sha256, status, stats_json, errors_json, started_at, finished_at, rolled_back_at FROM import_batches WHERE id = ?", id).
		Scan(&b.ID, &b.Source, &b.Scope, &path, &sha, &b.Status, &stats, &errs, &b.StartedAt, &finished, &rolled)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("task: get import batch: %w", err)
	}
	b.Path, b.ContentSHA = path.String, sha.String
	b.Stats, b.Errors = stats, errs
	if finished.Valid {
		b.FinishedAt = finished.Time
	}
	if rolled.Valid {
		b.RolledBackAt = rolled.Time
	}
	return &b, nil
}

// ListImportBatches lists recent batches.
func (s *Store) ListImportBatches(ctx context.Context, limit int) ([]*ImportBatch, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.DB.QueryContext(ctx, "SELECT id FROM import_batches ORDER BY started_at DESC LIMIT ?", limit)
	if err != nil {
		return nil, fmt.Errorf("task: list import batches: %w", err)
	}
	defer rows.Close()
	var out []*ImportBatch
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		b, err := s.GetImportBatch(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// RollbackImportBatch removes the rows created by one completed batch.
func (s *Store) RollbackImportBatch(ctx context.Context, batchID string, a Actor) error {
	now := s.now()
	return s.withTx(ctx, func(tx *sql.Tx) error {
		var status string
		if err := tx.QueryRowContext(ctx, "SELECT status FROM import_batches WHERE id = ? FOR UPDATE", batchID).Scan(&status); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if status != "completed" {
			return stateConflict("task: rollback requires a completed batch")
		}
		rows, err := tx.QueryContext(ctx, "SELECT entity_type, entity_id FROM import_rows WHERE batch_id = ?", batchID)
		if err != nil {
			return fmt.Errorf("task: rollback rows: %w", err)
		}
		type row struct{ kind, id string }
		var list []row
		for rows.Next() {
			var r row
			if err := rows.Scan(&r.kind, &r.id); err != nil {
				rows.Close()
				return err
			}
			list = append(list, r)
		}
		rows.Close()
		for _, r := range list {
			switch r.kind {
			case "task":
				for _, q := range []string{
					"DELETE FROM task_events WHERE task_id = ?",
					"DELETE FROM task_dependencies WHERE task_id = ? OR depends_on_task_id = ?",
					"DELETE FROM task_checkpoints WHERE task_id = ?",
					"DELETE FROM task_artifacts WHERE task_id = ?",
					"DELETE FROM tasks WHERE id = ?",
				} {
					if strings.Contains(q, "OR depends_on_task_id") {
						if _, err := tx.ExecContext(ctx, q, r.id, r.id); err != nil {
							return fmt.Errorf("task: rollback %s: %w", r.id, err)
						}
					} else if _, err := tx.ExecContext(ctx, q, r.id); err != nil {
						return fmt.Errorf("task: rollback %s: %w", r.id, err)
					}
				}
			case "workflow_instance":
				for _, q := range []string{
					"DELETE FROM workflow_events WHERE instance_id = ?",
					"DELETE FROM workflow_edges WHERE instance_id = ?",
					"DELETE FROM workflow_nodes WHERE instance_id = ?",
					"DELETE FROM workflow_approvals WHERE instance_id = ?",
					"DELETE FROM workflow_checkpoints WHERE instance_id = ?",
					"DELETE FROM workflow_instances WHERE instance_id = ?",
				} {
					if _, err := tx.ExecContext(ctx, q, r.id); err != nil {
						return fmt.Errorf("task: rollback instance %s: %w", r.id, err)
					}
				}
			}
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM import_rows WHERE batch_id = ?", batchID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE import_batches SET status = 'rolled_back', rolled_back_at = ? WHERE id = ?", now, batchID); err != nil {
			return err
		}
		return recordProjectAudit(ctx, tx, batchID, a, "import.rollback", now)
	})
}
