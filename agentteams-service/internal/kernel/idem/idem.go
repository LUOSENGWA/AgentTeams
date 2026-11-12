// Package idem implements Idempotency-Key storage on ops.idempotency_keys
// (58 §1.2/§4.5).
//
// Semantics (frozen):
//   - The key is consulted AFTER request validation, BEFORE any side
//     effect; a non-expired hit replays the stored response bytes with the
//     stored status.
//   - Only first outcomes of 201 and 409 are recorded (DDL comment:
//     response_status 201/409…); other outcomes are not stored, so a
//     retried failed request is re-evaluated.
//   - Rows are kept 24h (IdempotencyTTL) and purged at the outbox scan
//     cadence (58 §4.5 "随 outbox 扫描同频删除").
package idem

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/config"
)

// Entry is a stored first outcome for one Idempotency-Key.
type Entry struct {
	IdemKey        string
	WorkerName     string
	ResponseStatus int
	ResponseBody   []byte
	CreatedAt      time.Time
	ExpiresAt      time.Time
}

// Store persists idempotency entries.
type Store interface {
	// Lookup returns the non-expired entry for key, or (nil, nil) on miss.
	Lookup(ctx context.Context, key string) (*Entry, error)
	// Store records (or refreshes) the first outcome for key.
	Store(ctx context.Context, e *Entry) error
	// PurgeExpired deletes rows past expires_at and returns the count.
	PurgeExpired(ctx context.Context) (int64, error)
}

// MySQL stores entries in ops.idempotency_keys.
type MySQL struct{ db *sql.DB }

// NewMySQL builds the ops.idempotency_keys store.
func NewMySQL(db *sql.DB) *MySQL { return &MySQL{db: db} }

// TTL is the frozen row lifetime.
const TTL = config.IdempotencyTTL

func (s *MySQL) Lookup(ctx context.Context, key string) (*Entry, error) {
	var e Entry
	err := s.db.QueryRowContext(ctx,
		`SELECT idem_key, worker_name, response_status, response_body, created_at, expires_at
		 FROM idempotency_keys WHERE idem_key = ? AND expires_at > NOW(6)`, key,
	).Scan(&e.IdemKey, &e.WorkerName, &e.ResponseStatus, &e.ResponseBody, &e.CreatedAt, &e.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

func (s *MySQL) Store(ctx context.Context, e *Entry) error {
	if e.ExpiresAt.IsZero() {
		e.ExpiresAt = time.Now().Add(TTL)
	}
	if e.CreatedAt.IsZero() {
		e.CreatedAt = time.Now()
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO idempotency_keys (idem_key, worker_name, response_status, response_body, created_at, expires_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON DUPLICATE KEY UPDATE
		   response_status = VALUES(response_status),
		   response_body   = VALUES(response_body),
		   expires_at      = VALUES(expires_at)`,
		e.IdemKey, e.WorkerName, e.ResponseStatus, e.ResponseBody, e.CreatedAt, e.ExpiresAt)
	return err
}

func (s *MySQL) PurgeExpired(ctx context.Context) (int64, error) {
	res, err := s.db.ExecContext(ctx, "DELETE FROM idempotency_keys WHERE expires_at <= NOW(6)")
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
