package taskforge

// R3-2 outbox dispatcher skeleton: claim due rows with SKIP LOCKED, publish
// outside the transaction, then mark published/dead or schedule a bounded
// retry. The Matrix/Controller publisher is an interface so the runtime can
// plug in its transport without changing the store semantics.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

type OutboxEvent struct {
	ID             int64
	EventID        string
	Scope          string
	TeamUID        string
	ProjectUID     string
	TaskID         string
	EventType      string
	Destination    string
	DestinationRef string
	Payload        json.RawMessage
	Attempts       int
}

type Publisher interface {
	Publish(ctx context.Context, event OutboxEvent) error
}

type Dispatcher struct {
	DB          *sql.DB
	Publisher   Publisher
	Now         func() time.Time
	Batch       int
	Lease       time.Duration
	MaxAttempts int
	BaseBackoff time.Duration
	MaxBackoff  time.Duration
}

type DispatchResult struct {
	Claimed   int
	Published int
	Failed    int
	Dead      int
}

func (d *Dispatcher) now() time.Time {
	if d.Now != nil {
		return d.Now()
	}
	return time.Now().UTC()
}

func (d *Dispatcher) batch() int {
	if d.Batch <= 0 {
		return 20
	}
	return d.Batch
}

func (d *Dispatcher) maxAttempts() int {
	if d.MaxAttempts <= 0 {
		return 5
	}
	return d.MaxAttempts
}

func (d *Dispatcher) lease() time.Duration {
	if d.Lease <= 0 {
		return 30 * time.Second
	}
	return d.Lease
}

func (d *Dispatcher) backoff(attempts int) time.Duration {
	base := d.BaseBackoff
	if base <= 0 {
		base = time.Second
	}
	max := d.MaxBackoff
	if max <= 0 {
		max = time.Minute
	}
	delay := base
	for i := 1; i < attempts && delay < max; i++ {
		delay *= 2
	}
	if delay > max {
		delay = max
	}
	return delay
}

// RunOnce publishes at most Batch due rows. A publish error is contained to
// that row; the caller decides whether to keep looping.
func (d *Dispatcher) RunOnce(ctx context.Context) (DispatchResult, error) {
	var result DispatchResult
	if d.Publisher == nil {
		return result, errors.New("taskforge: dispatcher publisher is nil")
	}
	now := d.now()
	events, err := d.claim(ctx, now)
	if err != nil {
		return result, err
	}
	result.Claimed = len(events)
	for _, event := range events {
		if err := d.Publisher.Publish(ctx, event); err != nil {
			result.Failed++
			if event.Attempts >= d.maxAttempts() {
				result.Dead++
				if _, uerr := d.DB.ExecContext(ctx,
					"UPDATE outbox SET status = 'dead', last_error = ?, updated_at = ? WHERE id = ?",
					truncateError(err.Error()), d.now(), event.ID); uerr != nil {
					return result, fmt.Errorf("taskforge: mark dead: %w", uerr)
				}
				continue
			}
			if _, uerr := d.DB.ExecContext(ctx,
				"UPDATE outbox SET status = 'pending', next_attempt_at = ?, last_error = ?, updated_at = ? WHERE id = ?",
				d.now().Add(d.backoff(event.Attempts)), truncateError(err.Error()), d.now(), event.ID); uerr != nil {
				return result, fmt.Errorf("taskforge: schedule retry: %w", uerr)
			}
			continue
		}
		result.Published++
		if _, err := d.DB.ExecContext(ctx,
			"UPDATE outbox SET status = 'published', published_at = ?, last_error = NULL, updated_at = ? WHERE id = ?",
			d.now(), d.now(), event.ID); err != nil {
			return result, fmt.Errorf("taskforge: mark published: %w", err)
		}
	}
	return result, nil
}

func (d *Dispatcher) claim(ctx context.Context, now time.Time) ([]OutboxEvent, error) {
	tx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("taskforge: begin claim: %w", err)
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `
SELECT id, event_id, scope, COALESCE(team_uid,''), COALESCE(project_uid,''), COALESCE(task_id,''),
       event_type, destination, COALESCE(destination_ref,''), payload_json, attempts
FROM outbox
WHERE status = 'pending' AND (next_attempt_at IS NULL OR next_attempt_at <= ?)
ORDER BY id ASC
LIMIT ? FOR UPDATE SKIP LOCKED`, now, d.batch())
	if err != nil {
		return nil, fmt.Errorf("taskforge: claim outbox: %w", err)
	}
	var events []OutboxEvent
	for rows.Next() {
		var event OutboxEvent
		if err := rows.Scan(&event.ID, &event.EventID, &event.Scope, &event.TeamUID, &event.ProjectUID,
			&event.TaskID, &event.EventType, &event.Destination, &event.DestinationRef, &event.Payload, &event.Attempts); err != nil {
			rows.Close()
			return nil, fmt.Errorf("taskforge: scan outbox: %w", err)
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("taskforge: claim outbox: %w", err)
	}
	rows.Close()
	leaseUntil := now.Add(d.lease())
	for i := range events {
		events[i].Attempts++
		if _, err := tx.ExecContext(ctx,
			"UPDATE outbox SET attempts = ?, next_attempt_at = ?, updated_at = ? WHERE id = ?",
			events[i].Attempts, leaseUntil, now, events[i].ID); err != nil {
			return nil, fmt.Errorf("taskforge: lease outbox: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("taskforge: commit claim: %w", err)
	}
	return events, nil
}

func truncateError(message string) string {
	if len(message) > 1000 {
		return message[:1000]
	}
	return message
}
