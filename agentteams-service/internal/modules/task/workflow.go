package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// WorkflowImportReport is the reconciliation result of one import.
type WorkflowImportReport struct {
	// ProjectUID is the converged uid of the projects row this import
	// landed on (F-D): when a dual-write pair converges on a row owned by
	// an earlier import identity, this is that earlier uid, not the caller
	// uid. Instances, nodes, and events below reference it.
	ProjectUID      string
	InstanceID      string
	InstanceCreated bool
	Tasks           int
	Nodes           int
	Edges           int
	Skipped         int
}

var legacyStatusToState = map[string]State{
	"pending":     StatePlanned,
	"delegated":   StateAssigned,
	"assigned":    StateAssigned,
	"in_progress": StateInProgress,
	"submitted":   StateSubmitted,
	"completed":   StateCompleted,
	"revision":    StateRevision,
	"blocked":     StateBlocked,
	"cancelled":   StateCancelled,
}

// MapLegacyStatus maps a legacy project-task status to the nine-state model.
func MapLegacyStatus(s string) State {
	if st, ok := legacyStatusToState[strings.ToLower(strings.TrimSpace(s))]; ok {
		return st
	}
	return StatePlanned
}

// ImportProjectWorkflow imports a legacy project meta (tasks and depends_on)
// into work.projects/work.workflow_* and is safe to call on every meta write
// (the T4b dual-write primitive). It is idempotent: the instance is created
// once, nodes/edges are upserted, and stale dependency edges are removed.
// The input is the decoded project meta JSON.
//
// It is the single owner of the projects row for legacy imports (F-A): the
// ownership tuple comes from legacyOwnerScope (meta team field), shared with
// the tasks phase, so one import never writes two rows with contradictory
// scopes for the same key. A dual-write pair converges on the existing row
// and logs a kept_live conflict instead of hard-failing (F-B, design 28
// §V10), and the report carries the converged uid (F-D).
func (s *Store) ImportProjectWorkflow(ctx context.Context, projectUID string, legacy map[string]any, a Actor) (*WorkflowImportReport, error) {
	return s.importProjectWorkflow(ctx, projectUID, legacy, a, "")
}

func (s *Store) importProjectWorkflow(ctx context.Context, projectUID string, legacy map[string]any, a Actor, batchID string) (*WorkflowImportReport, error) {
	if strings.TrimSpace(projectUID) == "" {
		return nil, invalidRequest("task: import workflow: project_uid is required")
	}
	rep := &WorkflowImportReport{}
	tasks := legacyTasks(legacy)
	err := s.withTx(ctx, func(tx *sql.Tx) error {
		now := s.now()
		projectKey := legacyProjectKey(legacy)
		if projectKey == "" {
			return invalidRequest("task: import workflow: project_id or title is required")
		}
		title := fallback(metaString(legacy, "title"), projectKey)
		ownerScope, ownerTeamID := legacyOwnerScope(legacy)
		uid, err := s.ensureProjectRow(ctx, tx, projectUID, projectKey, title, ownerScope, ownerTeamID, batchID, now)
		if err != nil {
			return err
		}
		rep.ProjectUID = uid

		instanceID := ""
		err = tx.QueryRowContext(ctx, "SELECT instance_id FROM workflow_instances WHERE project_uid = ? AND scope = 'project' AND instance_key = 'default'", uid).Scan(&instanceID)
		if errors.Is(err, sql.ErrNoRows) {
			instanceID = NewID()
			principal := a.ID
			if principal == "" {
				principal = NewID()
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO workflow_instances (instance_id, project_uid, scope, instance_key, status, version, created_by_type, created_by_principal_uid, created_at, updated_at) VALUES (?, ?, 'project', 'default', 'active', 1, 'system', ?, ?, ?)",
				instanceID, uid, principal, now, now); err != nil {
				return fmt.Errorf("task: import workflow instance: %w", err)
			}
			rep.InstanceCreated = true
		} else if err != nil {
			return fmt.Errorf("task: import workflow instance lookup: %w", err)
		}
		rep.InstanceID = instanceID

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
			cfg, _ := json.Marshal(map[string]any{"legacy_status": metaString(lt, "status"), "assigned_to": metaString(lt, "assigned_to")})
			if _, err := tx.ExecContext(ctx, "INSERT INTO workflow_nodes (instance_id, node_key, node_type, title, status, task_id, config_json, updated_at, version) VALUES (?, ?, 'task', ?, ?, ?, ?, ?, 1) ON DUPLICATE KEY UPDATE title = VALUES(title), status = VALUES(status), task_id = VALUES(task_id), config_json = VALUES(config_json), updated_at = VALUES(updated_at), version = version + 1",
				instanceID, id, fallback(metaString(lt, "title"), id), string(status), id, cfg, now); err != nil {
				return fmt.Errorf("task: import workflow node %q: %w", id, err)
			}
			rep.Nodes++
		}

		if _, err := tx.ExecContext(ctx, "DELETE FROM workflow_edges WHERE instance_id = ? AND edge_type = 'depends_on'", instanceID); err != nil {
			return fmt.Errorf("task: import workflow clear edges: %w", err)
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
				if _, err := tx.ExecContext(ctx, "INSERT INTO workflow_edges (instance_id, from_node, to_node, edge_type) VALUES (?, ?, ?, 'depends_on') ON DUPLICATE KEY UPDATE edge_type = VALUES(edge_type)",
					instanceID, dep, id); err != nil {
					return fmt.Errorf("task: import workflow edge %q->%q: %w", dep, id, err)
				}
				rep.Edges++
			}
		}

		if rep.InstanceCreated {
			payload, _ := json.Marshal(rep)
			if _, err := tx.ExecContext(ctx, "INSERT INTO workflow_events (event_id, project_uid, instance_id, seq, event_type, payload_json, source, created_at) VALUES (?, ?, ?, 1, 'imported', ?, 'imported', ?)",
				NewID(), uid, instanceID, payload, now); err != nil {
				return fmt.Errorf("task: import workflow event: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return rep, nil
}

// WorkflowView is the read side of one project workflow instance.
type WorkflowView struct {
	InstanceID string
	Status     string
	// Version is the workflow_instances version counter, exposed so
	// service-backed readers (U4-3) can anchor consistency checks the same
	// way the legacy meta path anchors on the object ETag.
	Version int64
	Nodes   []WorkflowNode
	Edges   []WorkflowEdge
}

// WorkflowNode is one workflow node row.
type WorkflowNode struct {
	NodeKey string
	Title   string
	Status  string
	TaskID  string
}

// WorkflowEdge is one dependency edge.
type WorkflowEdge struct {
	From string
	To   string
}

// GetProjectWorkflow reads the project workflow instance, nodes and edges.
func (s *Store) GetProjectWorkflow(ctx context.Context, projectUID string) (*WorkflowView, error) {
	view := &WorkflowView{}
	err := s.DB.QueryRowContext(ctx, "SELECT instance_id, status, version FROM workflow_instances WHERE project_uid = ? AND scope = 'project' AND instance_key = 'default'", projectUID).Scan(&view.InstanceID, &view.Status, &view.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("task: get workflow instance: %w", err)
	}
	rows, err := s.DB.QueryContext(ctx, "SELECT node_key, title, status, COALESCE(task_id, '') FROM workflow_nodes WHERE instance_id = ? ORDER BY node_key", view.InstanceID)
	if err != nil {
		return nil, fmt.Errorf("task: get workflow nodes: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var n WorkflowNode
		if err := rows.Scan(&n.NodeKey, &n.Title, &n.Status, &n.TaskID); err != nil {
			return nil, fmt.Errorf("task: scan workflow node: %w", err)
		}
		view.Nodes = append(view.Nodes, n)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows2, err := s.DB.QueryContext(ctx, "SELECT from_node, to_node FROM workflow_edges WHERE instance_id = ? AND edge_type = 'depends_on' ORDER BY from_node, to_node", view.InstanceID)
	if err != nil {
		return nil, fmt.Errorf("task: get workflow edges: %w", err)
	}
	defer rows2.Close()
	for rows2.Next() {
		var e WorkflowEdge
		if err := rows2.Scan(&e.From, &e.To); err != nil {
			return nil, fmt.Errorf("task: scan workflow edge: %w", err)
		}
		view.Edges = append(view.Edges, e)
	}
	return view, rows2.Err()
}

func metaString(m map[string]any, key string) string {
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

func metaStrings(m map[string]any, key string) []string {
	raw, ok := m[key].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func legacyTasks(legacy map[string]any) []map[string]any {
	raw, ok := legacy["tasks"].([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(raw))
	for _, v := range raw {
		if m, ok := v.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func fallback(v, def string) string {
	if strings.TrimSpace(v) != "" {
		return v
	}
	return def
}

var _ = time.Now
