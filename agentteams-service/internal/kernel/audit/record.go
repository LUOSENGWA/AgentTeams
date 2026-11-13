// Package audit writes ops.audit_events rows inside the caller's business
// transaction (58 §2/§4.3; 15 号审计模型). Only the service-originated
// decision stream lives here; controller/agent events are not recorded.
package audit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Event is one service audit record. Empty optional fields are stored as
// NULL; Decision defaults to "allow" because handlers call Record only for
// the decision they actually took.
type Event struct {
	RequestID       string
	ActorType       string
	ActorID         string
	OnBehalfOfType  string
	OnBehalfOfID    string
	TeamUID         string
	ProjectUID      string
	TaskID          string
	Action          string
	Decision        string
	DenyReason      string
	BeforeDigest    string
	AfterDigest     string
	TokenJTI        string
	Client          string
	ResourceVersion *int64
}

// sourceService is frozen by 58 §4.3 (the only source this service writes).
const sourceService = "service"

// insertSQL names every column. trace_id is inserted as NULL: the service
// audit model does not carry a trace id yet (58 §4.3 keeps it nullable).
const insertSQL = "INSERT INTO ops.audit_events (request_id, trace_id, actor_type, actor_id, on_behalf_of_type, on_behalf_of_id, team_uid, project_uid, task_id, action, resource_version, decision, deny_reason, before_digest, after_digest, source, token_jti, client, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"

// Record inserts one audit row through tx so it commits or rolls back with
// the mutation it describes.
func Record(ctx context.Context, tx *sql.Tx, e Event, now time.Time) error {
	if tx == nil {
		return errors.New("audit: nil transaction")
	}
	decision := e.Decision
	if decision == "" {
		decision = "allow"
	}
	if _, err := tx.ExecContext(ctx, insertSQL,
		e.RequestID,
		nil, // trace_id
		e.ActorType,
		e.ActorID,
		nullable(e.OnBehalfOfType),
		nullable(e.OnBehalfOfID),
		nullable(e.TeamUID),
		nullable(e.ProjectUID),
		nullable(e.TaskID),
		e.Action,
		nullableInt64(e.ResourceVersion),
		decision,
		nullable(e.DenyReason),
		nullable(e.BeforeDigest),
		nullable(e.AfterDigest),
		sourceService,
		nullable(e.TokenJTI),
		nullable(e.Client),
		now.UTC(),
	); err != nil {
		return fmt.Errorf("audit: record %q for request %q: %w", e.Action, e.RequestID, err)
	}
	return nil
}

// nullable maps an empty string to SQL NULL.
func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// nullableInt64 maps a nil pointer to SQL NULL.
func nullableInt64(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}
