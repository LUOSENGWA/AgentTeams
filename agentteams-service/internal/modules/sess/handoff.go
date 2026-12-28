package sess

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// Handoff state machine (session_handoffs). A handoff is created in
// prepared with the canonical resume manifest pinned to the boundary seq;
// it then advances strictly forward, one step at a time:
//
//	prepared -> committed -> delivered -> acknowledged
//	any non-terminal state -> failed
//
// acknowledged and failed are terminal. A transition stamps the matching
// *_at column (committed_at / delivered_at / acknowledged_at) and writes an
// ids-only outbox row in the same transaction. Creation is idempotent on
// (session_id, boundary_seq, target_runtime): a retry returns the existing
// row unchanged (created=false), whatever state it has reached, instead of
// resetting it to prepared.
const (
	HandoffPrepared     = "prepared"
	HandoffCommitted    = "committed"
	HandoffDelivered    = "delivered"
	HandoffAcknowledged = "acknowledged"
	HandoffFailed       = "failed"
)

var handoffTransitions = map[string]map[string]bool{
	HandoffPrepared:     {HandoffCommitted: true, HandoffFailed: true},
	HandoffCommitted:    {HandoffDelivered: true, HandoffFailed: true},
	HandoffDelivered:    {HandoffAcknowledged: true, HandoffFailed: true},
	HandoffAcknowledged: {},
	HandoffFailed:       {},
}

// Handoff is one row of session_handoffs. Manifest is the parsed canonical
// resume manifest stored in resume_manifest; ManifestJSON is its exact
// stored byte form.
type Handoff struct {
	HandoffID      string
	SessionID      string
	BoundarySeq    int64
	Source         ResumeEndpoint
	Target         ResumeEndpoint
	State          string
	Manifest       ResumeManifest
	ManifestJSON   []byte
	PCHandoffRef   string
	CreatedAt      time.Time
	CommittedAt    *time.Time
	DeliveredAt    *time.Time
	AcknowledgedAt *time.Time
}

const handoffColumns = "handoff_id, session_id, boundary_seq, source_runtime, source_instance_id, source_process_id, source_generation, target_runtime, target_instance_id, target_process_id, target_generation, state, resume_manifest, pc_handoff_ref, created_at, committed_at, delivered_at, acknowledged_at"

// CreateHandoff builds the resume manifest for [fromSeq,toSeq] under the
// session row lock and persists it as a prepared handoff. The manifest is
// built from the same locked range, so the boundary cannot move while the
// row is written. The session must be active; handoffs on ended, archived
// or deleted sessions are rejected.
func (s *Store) CreateHandoff(ctx context.Context, sessionID string, fromSeq, toSeq int64, target ResumeEndpoint, pcHandoffRef string) (*Handoff, bool, error) {
	if err := maxRunes("pc_handoff_ref", pcHandoffRef, 512); err != nil {
		return nil, false, fmt.Errorf("%w: %v", ErrInvalidHandoff, err)
	}
	now := s.now()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, fmt.Errorf("sess: handoff begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	sess, err := s.selectSessionForUpdate(ctx, tx, sessionID)
	if err != nil {
		return nil, false, err
	}
	switch sess.Status {
	case StatusDeleted:
		return nil, false, ErrNotFound
	case StatusEnded, StatusArchived:
		return nil, false, ErrSessionEnded
	}
	_, events, gaps, fromSeq, toSeq, err := s.loadRangeOn(ctx, tx, sess, fromSeq, toSeq)
	if err != nil {
		return nil, false, err
	}
	result, err := BuildResumeManifest(sess, events, gaps, fromSeq, toSeq, target, now)
	if err != nil {
		return nil, false, err
	}
	manifest := result.Manifest
	sourceGen := int64(0)
	if sess.CurrentGeneration != nil {
		sourceGen = *sess.CurrentGeneration
	}
	handoffID := s.newID("ho_")
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO session_handoffs ("+handoffColumns+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, NULL, NULL) ON DUPLICATE KEY UPDATE handoff_id = handoff_id",
		handoffID, sessionID, manifest.BoundarySeq,
		manifest.Source.Runtime, manifest.Source.InstanceID, manifest.Source.ProcessID, sourceGen,
		manifest.Target.Runtime, nullIfEmpty(manifest.Target.InstanceID), nullIfEmpty(manifest.Target.ProcessID),
		nullableInt64(manifest.Target.Generation), HandoffPrepared, string(result.ManifestJSON),
		nullIfEmpty(pcHandoffRef), now); err != nil {
		return nil, false, fmt.Errorf("sess: insert handoff: %w", err)
	}
	got, err := s.handoffByKey(ctx, tx, sessionID, manifest.BoundarySeq, manifest.Target.Runtime)
	if err != nil {
		return nil, false, err
	}
	if got.HandoffID != handoffID {
		// Idempotent retry on (session_id, boundary_seq, target_runtime):
		// return the existing row in whatever state it has reached.
		if err := tx.Commit(); err != nil {
			return nil, false, fmt.Errorf("sess: handoff commit: %w", err)
		}
		return got, false, nil
	}
	if err := insertOutbox(ctx, tx, "session.handoff_prepared", sess, map[string]any{
		"session_id": sessionID, "handoff_id": handoffID, "boundary_seq": manifest.BoundarySeq,
		"source_runtime": manifest.Source.Runtime, "target_runtime": manifest.Target.Runtime,
	}, now); err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, fmt.Errorf("sess: handoff commit: %w", err)
	}
	return got, true, nil
}

// GetHandoff returns one handoff by id.
func (s *Store) GetHandoff(ctx context.Context, handoffID string) (*Handoff, error) {
	row := s.DB.QueryRowContext(ctx, "SELECT "+handoffColumns+" FROM session_handoffs WHERE handoff_id = ?", handoffID)
	h, err := scanHandoff(row)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("sess: get handoff: %w", err)
	}
	return h, nil
}

// ListHandoffs returns a session's handoffs in creation order.
func (s *Store) ListHandoffs(ctx context.Context, sessionID string) ([]Handoff, error) {
	if _, err := s.GetSession(ctx, sessionID); err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx, "SELECT "+handoffColumns+" FROM session_handoffs WHERE session_id = ? ORDER BY created_at ASC, handoff_id ASC", sessionID)
	if err != nil {
		return nil, fmt.Errorf("sess: list handoffs: %w", err)
	}
	defer rows.Close()
	out := make([]Handoff, 0)
	for rows.Next() {
		h, err := scanHandoff(rows)
		if err != nil {
			return nil, fmt.Errorf("sess: scan handoff: %w", err)
		}
		out = append(out, *h)
	}
	return out, rows.Err()
}

// TransitionHandoff advances one handoff by exactly one legal step and
// stamps the corresponding *_at column. Illegal, skipped or terminal
// transitions are rejected with ErrInvalidHandoff and write nothing.
func (s *Store) TransitionHandoff(ctx context.Context, handoffID, next string) (*Handoff, error) {
	if _, ok := handoffTransitions[next]; !ok {
		return nil, fmt.Errorf("%w: unknown state %q", ErrInvalidHandoff, next)
	}
	now := s.now()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("sess: handoff transition begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	row := tx.QueryRowContext(ctx, "SELECT "+handoffColumns+" FROM session_handoffs WHERE handoff_id = ? FOR UPDATE", handoffID)
	cur, err := scanHandoff(row)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("sess: lock handoff: %w", err)
	}
	if !handoffTransitions[cur.State][next] {
		return nil, fmt.Errorf("%w: %s -> %s", ErrInvalidHandoff, cur.State, next)
	}
	// Stamp only the column for the target state; failed has no *_at column.
	var query string
	var args []any
	switch next {
	case HandoffCommitted:
		query, args = "UPDATE session_handoffs SET state = ?, committed_at = ? WHERE handoff_id = ?", []any{next, now, handoffID}
	case HandoffDelivered:
		query, args = "UPDATE session_handoffs SET state = ?, delivered_at = ? WHERE handoff_id = ?", []any{next, now, handoffID}
	case HandoffAcknowledged:
		query, args = "UPDATE session_handoffs SET state = ?, acknowledged_at = ? WHERE handoff_id = ?", []any{next, now, handoffID}
	case HandoffFailed:
		query, args = "UPDATE session_handoffs SET state = ? WHERE handoff_id = ?", []any{next, handoffID}
	}
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return nil, fmt.Errorf("sess: update handoff state: %w", err)
	}
	if next == HandoffAcknowledged {
		// The target runtime has verified the manifest and adopted the
		// session: transfer the single-writer fence to the handoff target
		// in the same transaction, so only the target's fence can append
		// next (and a failed/delivered handoff never moves ownership).
		// The target's instance/process/generation are what it declared
		// on the handoff; it appends with exactly that identity.
		if _, err := tx.ExecContext(ctx,
			"UPDATE sessions SET updated_at = ?, current_runtime = ?, current_instance_id = ?, current_process_id = ?, current_generation = ? WHERE session_id = ?",
			now, nullIfEmpty(cur.Target.Runtime), nullIfEmpty(cur.Target.InstanceID), nullIfEmpty(cur.Target.ProcessID),
			nullableInt64(cur.Target.Generation), cur.SessionID); err != nil {
			return nil, fmt.Errorf("sess: adopt handoff target fence: %w", err)
		}
	}
	if err := insertOutbox(ctx, tx, "session.handoff_"+next, &Session{SessionID: cur.SessionID}, map[string]any{
		"session_id": cur.SessionID, "handoff_id": handoffID, "from_state": cur.State, "to_state": next,
	}, now); err != nil {
		return nil, fmt.Errorf("sess: insert handoff outbox: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("sess: handoff transition commit: %w", err)
	}
	got, err := s.GetHandoff(ctx, handoffID)
	if err != nil {
		return nil, err
	}
	return got, nil
}

func (s *Store) handoffByKey(ctx context.Context, q queryer, sessionID string, boundarySeq int64, targetRuntime string) (*Handoff, error) {
	row := q.QueryRowContext(ctx, "SELECT "+handoffColumns+" FROM session_handoffs WHERE session_id = ? AND boundary_seq = ? AND target_runtime = ?", sessionID, boundarySeq, targetRuntime)
	h, err := scanHandoff(row)
	if err == sql.ErrNoRows {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("sess: get handoff by key: %w", err)
	}
	return h, nil
}

func scanHandoff(row scanner) (*Handoff, error) {
	var (
		h              Handoff
		sourceGen      sql.NullInt64
		targetInstance sql.NullString
		targetProcess  sql.NullString
		targetGen      sql.NullInt64
		manifestRaw    string
		pcRef          sql.NullString
		committedAt    sql.NullTime
		deliveredAt    sql.NullTime
		acknowledgedAt sql.NullTime
	)
	if err := row.Scan(&h.HandoffID, &h.SessionID, &h.BoundarySeq,
		&h.Source.Runtime, &h.Source.InstanceID, &h.Source.ProcessID, &sourceGen,
		&h.Target.Runtime, &targetInstance, &targetProcess, &targetGen, &h.State,
		&manifestRaw, &pcRef, &h.CreatedAt, &committedAt, &deliveredAt, &acknowledgedAt); err != nil {
		return nil, err
	}
	// Source generation is NOT NULL in the DDL; 0 means "unset" on read.
	if sourceGen.Valid && sourceGen.Int64 != 0 {
		gen := sourceGen.Int64
		h.Source.Generation = &gen
	}
	h.Target.InstanceID = nullString(targetInstance)
	h.Target.ProcessID = nullString(targetProcess)
	if targetGen.Valid {
		v := targetGen.Int64
		h.Target.Generation = &v
	}
	h.PCHandoffRef = nullString(pcRef)
	h.ManifestJSON = []byte(manifestRaw)
	parsed, err := ParseResumeManifest(h.ManifestJSON)
	if err != nil {
		return nil, fmt.Errorf("%w: stored resume_manifest is invalid: %v", ErrInvalidHandoff, err)
	}
	h.Manifest = parsed
	if committedAt.Valid {
		t := committedAt.Time
		h.CommittedAt = &t
	}
	if deliveredAt.Valid {
		t := deliveredAt.Time
		h.DeliveredAt = &t
	}
	if acknowledgedAt.Valid {
		t := acknowledgedAt.Time
		h.AcknowledgedAt = &t
	}
	return &h, nil
}
