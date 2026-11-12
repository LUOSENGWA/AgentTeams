// Package outbox implements the transactional outbox on ops.outbox
// (58 §4.2) and its single-writer dispatcher (R1: one instance, one
// dispatcher goroutine — no SKIP LOCKED, seekdb 5.7 compatible).
//
// Contract (frozen):
//   - Business writes enqueue the event on the SAME transaction as the
//     row write (InsertTx on the res pool connection; the table is
//     referenced schema-qualified as ops.outbox), so a commit either has
//     the row and the event or neither.
//   - The dispatcher polls due events, delivers them to the controller,
//     and retries with exponential backoff 5s*2^(n-1) capped at 5min;
//     5 failed attempts make the event dead (terminal, alert logged).
//   - The controller endpoints are idempotent on (name, generation), so
//     re-delivery after a crash is safe.
//   - Each cycle also purges expired idempotency_keys (58 §4.5 同频删除).
package outbox

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/adapter"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/config"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/idem"
)

// Event types (DDL comment: provision|deprovision|update). R1 dispatches
// provision only.
const (
	EventTypeProvision   = "provision"
	EventTypeDeprovision = "deprovision"
	EventTypeUpdate      = "update"
)

// Status values (DDL comment: pending|published|failed|dead).
const (
	StatusPending   = "pending"
	StatusPublished = "published"
	StatusFailed    = "failed"
	StatusDead      = "dead"
)

// Event is one outbox row.
type Event struct {
	ID          int64
	EventID     string
	IdemKey     string
	WorkerName  string
	Generation  int64
	EventType   string
	Payload     []byte
	Status      string
	Attempts    int
	NextAttempt *time.Time
}

// Store persists outbox events.
type Store interface {
	// InsertTx enqueues one event on the caller's transaction.
	InsertTx(ctx context.Context, tx *sql.Tx, eventID, idemKey, workerName string, generation int64, eventType string, payload []byte) error
	// ClaimDue returns due pending/failed events, oldest first.
	ClaimDue(ctx context.Context, limit int, now time.Time) ([]*Event, error)
	// MarkPublished finalizes a delivered event.
	MarkPublished(ctx context.Context, id int64, at time.Time) error
	// MarkFailed records one failed attempt; it reports whether the event
	// became dead (terminal).
	MarkFailed(ctx context.Context, id int64, attempts int, nextAttempt time.Time, lastError string, now time.Time) (bool, error)
}

// MySQL stores events in ops.outbox (schema-qualified for cross-schema
// same-transaction inserts from the res pool).
type MySQL struct{ db *sql.DB }

// NewMySQL builds the ops.outbox store.
func NewMySQL(db *sql.DB) *MySQL { return &MySQL{db: db} }

// NewEventID is the 64-hex-char random event_id (crypto/rand 32 bytes).
func NewEventID() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("outbox: event id: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// MakeIdemKey is the frozen (name, generation, event_type) key form.
func MakeIdemKey(name string, generation int64, eventType string) string {
	return fmt.Sprintf("%s|%d|%s", name, generation, eventType)
}

func (s *MySQL) InsertTx(ctx context.Context, tx *sql.Tx, eventID, idemKey, workerName string, generation int64, eventType string, payload []byte) error {
	_, err := tx.ExecContext(ctx,
		`INSERT INTO ops.outbox
			(event_id, idem_key, worker_name, generation, event_type, payload_json, status, attempts, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, 0, NOW(6), NOW(6))`,
		eventID, idemKey, workerName, generation, eventType, payload, StatusPending)
	return err
}

func (s *MySQL) ClaimDue(ctx context.Context, limit int, now time.Time) ([]*Event, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, event_id, idem_key, worker_name, generation, event_type, payload_json, status, attempts, next_attempt_at
		 FROM outbox
		 WHERE status IN (?, ?) AND (next_attempt_at IS NULL OR next_attempt_at <= ?)
		 ORDER BY id LIMIT ?`,
		StatusPending, StatusFailed, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Event
	for rows.Next() {
		ev := &Event{}
		if err := rows.Scan(&ev.ID, &ev.EventID, &ev.IdemKey, &ev.WorkerName, &ev.Generation,
			&ev.EventType, &ev.Payload, &ev.Status, &ev.Attempts, &ev.NextAttempt); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (s *MySQL) MarkPublished(ctx context.Context, id int64, at time.Time) error {
	_, err := s.db.ExecContext(ctx,
		"UPDATE outbox SET status = ?, published_at = ?, updated_at = ? WHERE id = ?",
		StatusPublished, at, at, id)
	return err
}

func (s *MySQL) MarkFailed(ctx context.Context, id int64, attempts int, nextAttempt time.Time, lastError string, now time.Time) (bool, error) {
	status := StatusFailed
	if attempts >= config.MaxOutboxAttempts {
		status = StatusDead
	}
	_, err := s.db.ExecContext(ctx,
		"UPDATE outbox SET status = ?, attempts = ?, next_attempt_at = ?, last_error = ?, updated_at = ? WHERE id = ?",
		status, attempts, nextAttempt, truncateErr(lastError), now, id)
	return status == StatusDead, err
}

func truncateErr(s string) string {
	const max = 1024
	if len(s) > max {
		return s[:max]
	}
	return s
}

// Backoff is the frozen retry schedule: 5s*2^(attempts-1), capped at 5min.
func Backoff(attempts int) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	d := config.OutboxBackoffBase
	for i := 1; i < attempts; i++ {
		d *= 2
	}
	if d > config.OutboxBackoffCap {
		d = config.OutboxBackoffCap
	}
	return d
}

// Sink delivers outbox events to their destination.
type Sink interface {
	Deliver(ctx context.Context, ev *Event) error
}

// ControllerSink routes events to the controller adapter (58 §5).
type ControllerSink struct{ c *adapter.Client }

// NewControllerSink builds the controller-facing sink.
func NewControllerSink(c *adapter.Client) *ControllerSink { return &ControllerSink{c: c} }

func (s *ControllerSink) Deliver(ctx context.Context, ev *Event) error {
	switch ev.EventType {
	case EventTypeProvision:
		var p adapter.ProvisionPayload
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			return fmt.Errorf("outbox: provision payload: %w", err)
		}
		return s.c.Provision(ctx, p.Name, p.Generation, p.Spec)
	case EventTypeDeprovision:
		var p adapter.DeprovisionPayload
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			return fmt.Errorf("outbox: deprovision payload: %w", err)
		}
		return s.c.Deprovision(ctx, p.Name, p.Generation)
	default:
		return fmt.Errorf("outbox: unknown event type %q", ev.EventType)
	}
}

// Dispatcher is the single-writer outbox loop.
type Dispatcher struct {
	Store     Store
	Sink      Sink
	Idem      idem.Store // optional; purged each cycle (58 §4.5)
	Interval  time.Duration
	BatchSize int
	Log       *slog.Logger
	Now       func() time.Time
}

// Run pumps the outbox until ctx is cancelled.
func (d *Dispatcher) Run(ctx context.Context) {
	if d.Interval <= 0 {
		d.Interval = config.DefaultOutboxInterval
	}
	if d.BatchSize <= 0 {
		d.BatchSize = 16
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	ticker := time.NewTicker(d.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := d.Tick(ctx); err != nil {
				d.Log.Warn("outbox tick failed", "err", err)
			}
		}
	}
}

// Tick runs one dispatch cycle; it returns the number of events handled.
func (d *Dispatcher) Tick(ctx context.Context) (int, error) {
	if d.Idem != nil {
		if n, err := d.Idem.PurgeExpired(ctx); err != nil {
			d.Log.Warn("idempotency purge failed", "err", err)
		} else if n > 0 {
			d.Log.Info("purged expired idempotency keys", "count", n)
		}
	}
	events, err := d.Store.ClaimDue(ctx, d.BatchSize, d.Now())
	if err != nil {
		return 0, fmt.Errorf("outbox: claim: %w", err)
	}
	for _, ev := range events {
		if err := d.Sink.Deliver(ctx, ev); err != nil {
			if errors.Is(err, adapter.ErrUnauthenticated) {
				// A 401 from the controller means the shared token is
				// misconfigured; retrying with backoff is the only sane
				// move (it will dead-letter after 5 attempts).
				d.Log.Error("outbox delivery unauthenticated (token misconfigured?)", "event_id", ev.EventID)
			}
			attempts := ev.Attempts + 1
			dead, err2 := d.Store.MarkFailed(ctx, ev.ID, attempts, d.Now().Add(Backoff(attempts)), err.Error(), d.Now())
			if err2 != nil {
				d.Log.Warn("outbox mark-failed", "event_id", ev.EventID, "err", err2)
			}
			if dead {
				d.Log.Warn("outbox event dead", "event_id", ev.EventID, "worker", ev.WorkerName,
					"generation", ev.Generation, "type", ev.EventType, "attempts", attempts, "last_err", err)
			}
			continue
		}
		if err := d.Store.MarkPublished(ctx, ev.ID, d.Now()); err != nil {
			d.Log.Warn("outbox mark-published", "event_id", ev.EventID, "err", err)
		}
	}
	return len(events), nil
}
