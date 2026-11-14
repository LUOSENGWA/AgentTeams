package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// TaskImportReport is the reconciliation result of one legacy task import.
type TaskImportReport struct {
	Tasks    int
	Inserted int
	// InsertedIDs lists task ids created by this run (used for import
	// provenance/rollback; not serialized to the HTTP response).
	InsertedIDs    []string
	Existing       int
	Dependencies   int
	Skipped        int
	StatusMismatch int
	// Conflicts counts V10 conflict rows written to import_conflicts.
	Conflicts int
}

// ImportProjectTasks imports legacy project meta tasks into work.tasks,
// work.task_dependencies and task_events (source=imported). It is
// insert-only: an existing task keeps its live state, and a status that no
// longer matches the legacy value is reported as a mismatch instead of being
// overwritten.
func (s *Store) ImportProjectTasks(ctx context.Context, projectUID string, legacy map[string]any, a Actor) (*TaskImportReport, error) {
	return s.importProjectTasks(ctx, projectUID, legacy, a, "")
}

// importProjectTasks is the internal form; batchID non-empty enables the V10
// conflict log (kept-live resolution, deduped by entity+field).
func (s *Store) importProjectTasks(ctx context.Context, projectUID string, legacy map[string]any, a Actor, batchID string) (*TaskImportReport, error) {
	if strings.TrimSpace(projectUID) == "" {
		return nil, errors.New("task: import tasks: project_uid is required")
	}
	tasks := legacyTasks(legacy)
	rep := &TaskImportReport{}
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		now := s.now()
		projectKey := metaString(legacy, "project_id")
		if projectKey == "" {
			projectKey = metaString(legacy, "title")
		}
		if projectKey == "" {
			return errors.New("task: import tasks: project_id or title is required")
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO projects (project_uid, project_key, owner_scope, name, status, version, created_at, updated_at) VALUES (?, ?, 'team', ?, 'active', 1, ?, ?) ON DUPLICATE KEY UPDATE name = VALUES(name), updated_at = VALUES(updated_at)",
			projectUID, projectKey, fallback(metaString(legacy, "title"), projectKey), now, now); err != nil {
			return fmt.Errorf("task: import tasks project: %w", err)
		}

		seen := map[string]bool{}
		for _, lt := range tasks {
			id := metaString(lt, "task_id")
			if id == "" {
				rep.Skipped++
				continue
			}
			seen[id] = true
			rep.Tasks++
			status := MapLegacyStatus(metaString(lt, "status"))
			meta, _ := json.Marshal(map[string]any{
				"legacy_status": metaString(lt, "status"),
				"legacy_source": "imported",
			})
			res, err := tx.ExecContext(ctx, "INSERT IGNORE INTO tasks (id, project_uid, title, status, priority, assignee_type, assignee_id, creator_type, version, metadata_json, created_at, updated_at) VALUES (?, ?, ?, ?, 3, 'worker', ?, 'imported', 1, ?, ?, ?)",
				id, projectUID, fallback(metaString(lt, "title"), id), string(status), nullStr(metaString(lt, "assigned_to")), meta, now, now)
			if err != nil {
				return fmt.Errorf("task: import task %q: %w", id, err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return fmt.Errorf("task: import task %q rows: %w", id, err)
			}
			if n == 1 {
				rep.Inserted++
				rep.InsertedIDs = append(rep.InsertedIDs, id)
				if _, err := tx.ExecContext(ctx, "INSERT INTO task_events (event_id, seq, task_id, project_uid, kind, from_status, to_status, actor_type, actor_id, action, payload_json, source, created_at) VALUES (?, 1, ?, ?, 'task.created', NULL, ?, 'system', ?, 'import', ?, 'imported', ?)",
					NewID(), id, projectUID, string(status), fallback(a.ID, "importer"), meta, now); err != nil {
					return fmt.Errorf("task: import event %q: %w", id, err)
				}
			} else {
				rep.Existing++
				var current string
				if err := tx.QueryRowContext(ctx, "SELECT status FROM tasks WHERE id = ?", id).Scan(&current); err != nil {
					return fmt.Errorf("task: import task %q status: %w", id, err)
				}
				if current != string(status) {
					rep.StatusMismatch++
					if batchID != "" {
						if _, err := tx.ExecContext(ctx, "INSERT INTO import_conflicts (id, batch_id, entity_type, entity_id, field, legacy_value, live_value, resolution, created_at) VALUES (?, ?, 'task', ?, 'status', ?, ?, 'kept_live', ?) ON DUPLICATE KEY UPDATE batch_id = VALUES(batch_id), legacy_value = VALUES(legacy_value), live_value = VALUES(live_value)",
							NewID(), batchID, id, string(status), current, now); err != nil {
							return fmt.Errorf("task: import conflict %q: %w", id, err)
						}
						rep.Conflicts++
					}
				}
			}
		}

		for _, lt := range tasks {
			id := metaString(lt, "task_id")
			if id == "" || !seen[id] {
				continue
			}
			for _, dep := range metaStrings(lt, "depends_on") {
				if dep == "" || !seen[dep] {
					rep.Skipped++
					continue
				}
				if _, err := tx.ExecContext(ctx, "INSERT IGNORE INTO task_dependencies (task_id, depends_on_task_id, state, updated_at) VALUES (?, ?, 'pending', ?)",
					id, dep, now); err != nil {
					return fmt.Errorf("task: import dependency %q->%q: %w", dep, id, err)
				}
				rep.Dependencies++
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return rep, nil
}
