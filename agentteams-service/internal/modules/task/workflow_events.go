// F1 (DAG-DESIGN-FINAL section 5): the workflow event timeline API
// (16 section 6: the event timeline is paginated by the instance's seq).
// work.workflow_events is append-only with UNIQUE (instance_id, seq), so
// keyset pagination on seq is stable under concurrent appends.
package task

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// WorkflowEvent is one row of work.workflow_events as served by the
// timeline API.
type WorkflowEvent struct {
	EventID     string          `json:"event_id"`
	Seq         int64           `json:"seq"`
	EventType   string          `json:"event_type"`
	NodeKey     string          `json:"node_key,omitempty"`
	FromStatus  string          `json:"from_status,omitempty"`
	ToStatus    string          `json:"to_status,omitempty"`
	ActorType   string          `json:"actor_type,omitempty"`
	ActorID     string          `json:"actor_id,omitempty"`
	TaskEventID *int64          `json:"task_event_id,omitempty"`
	Payload     json.RawMessage `json:"payload,omitempty"`
	Source      string          `json:"source,omitempty"`
	CreatedAt   time.Time       `json:"created_at"`
}

const (
	defaultWorkflowEventLimit = 50
	maxWorkflowEventLimit     = 200
)

// ListWorkflowEvents returns one project's default workflow instance event
// timeline, keyset-paginated: seq > cursorSeq, ascending, bounded.
// teamUID non-empty enforces the team partition (16 section 6: a project
// owned by another team is a 404, hiding existence).
func (s *Store) ListWorkflowEvents(ctx context.Context, projectUID, teamUID string, cursorSeq int64, limit int) ([]WorkflowEvent, error) {
	if limit <= 0 {
		limit = defaultWorkflowEventLimit
	}
	if limit > maxWorkflowEventLimit {
		limit = maxWorkflowEventLimit
	}
	instanceID, err := s.workflowInstanceForRead(ctx, projectUID, teamUID)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx,
		"SELECT event_id, seq, event_type, COALESCE(node_key, ''), COALESCE(from_status, ''), COALESCE(to_status, ''), COALESCE(actor_type, ''), COALESCE(actor_id, ''), task_event_id, COALESCE(payload_json, ''), COALESCE(source, ''), created_at FROM workflow_events WHERE instance_id = ? AND seq > ? ORDER BY seq LIMIT ?",
		instanceID, cursorSeq, limit)
	if err != nil {
		return nil, fmt.Errorf("task: list workflow events: %w", err)
	}
	defer rows.Close()
	out := make([]WorkflowEvent, 0, limit)
	for rows.Next() {
		var ev WorkflowEvent
		var payload string
		if err := rows.Scan(&ev.EventID, &ev.Seq, &ev.EventType, &ev.NodeKey, &ev.FromStatus, &ev.ToStatus, &ev.ActorType, &ev.ActorID, &ev.TaskEventID, &payload, &ev.Source, &ev.CreatedAt); err != nil {
			return nil, fmt.Errorf("task: scan workflow event: %w", err)
		}
		if payload != "" {
			ev.Payload = json.RawMessage(payload)
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}
