package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// metadataDependsOn reads the legacy/controller meta.json dependency list.
// It is deliberately tolerant: task metadata is a residual document and an
// unrelated malformed field must not block task creation.
func metadataDependsOn(raw json.RawMessage) []string {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil
	}
	return metaStrings(doc, "depends_on")
}

// materializeTaskDependenciesTx writes the declared dependencies of a newly
// created task. Only existing tasks in the same project are linked: a
// metadata reference must never create a cross-project edge or a dangling
// prerequisite row. Self and duplicate references are ignored.
func (s *Store) materializeTaskDependenciesTx(
	ctx context.Context,
	tx *sql.Tx,
	t *Task,
	now time.Time,
) error {
	deps := metadataDependsOn(t.MetadataJSON)
	if t.ProjectUID == "" || len(deps) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(deps))
	unique := make([]string, 0, len(deps))
	for _, dep := range deps {
		dep = strings.TrimSpace(dep)
		if dep == "" || dep == t.ID || seen[dep] {
			continue
		}
		seen[dep] = true
		unique = append(unique, dep)
	}
	if len(unique) == 0 {
		return nil
	}
	sort.Strings(unique)
	marks := strings.TrimSuffix(strings.Repeat("?,", len(unique)), ",")
	args := make([]any, 0, len(unique)+1)
	args = append(args, t.ProjectUID)
	for _, dep := range unique {
		args = append(args, dep)
	}
	rows, err := tx.QueryContext(
		ctx,
		"SELECT id, status FROM tasks WHERE project_uid = ? AND id IN ("+marks+")",
		args...,
	)
	if err != nil {
		return err
	}
	defer rows.Close()
	statuses := make(map[string]string, len(unique))
	for rows.Next() {
		var id, status string
		if err := rows.Scan(&id, &status); err != nil {
			return err
		}
		statuses[id] = status
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, dep := range unique {
		status, ok := statuses[dep]
		if !ok {
			continue
		}
		state := "pending"
		if status == string(StateCompleted) {
			state = "satisfied"
		}
		if _, err := tx.ExecContext(
			ctx,
			"INSERT IGNORE INTO task_dependencies (task_id, depends_on_task_id, state, updated_at) VALUES (?, ?, ?, ?)",
			t.ID, dep, state, now,
		); err != nil {
			return fmt.Errorf("task: create dependency %q->%q: %w", dep, t.ID, err)
		}
	}
	return nil
}
