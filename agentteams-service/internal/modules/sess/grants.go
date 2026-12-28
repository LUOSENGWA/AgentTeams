package sess

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Explicit session grants (session_grants, D12=A): the only grantable
// subjects are human and team, and the only grantable role is reader.
// A grant is a read-only authorization: it lets the public face read the
// session (metadata, events, gaps, export) and nothing else — it never
// opens internal writes. Grants are incremental authorization on top of
// the direct and relationship ACLs in Policy; they do not replace them.
//
// A grant row is unique on (session_id, subject_type, subject_id, role).
// Re-granting an active row is a no-op; re-granting a revoked row revives
// it with the new granted_by/expires_at. Revocation stamps revoked_at
// (the row is kept, never deleted, until session purge) and is idempotent.
const (
	GrantSubjectHuman = "human"
	GrantSubjectTeam  = "team"
	GrantRoleReader   = "reader"
)

type Grant struct {
	GrantID     string
	SessionID   string
	SubjectType string
	SubjectID   string
	Role        string
	GrantedBy   string
	ExpiresAt   *time.Time
	CreatedAt   time.Time
	RevokedAt   *time.Time
}

type GrantInput struct {
	SubjectType string
	SubjectID   string
	Role        string
	GrantedBy   string
	ExpiresAt   *time.Time
}

const grantColumns = "grant_id, session_id, subject_type, subject_id, role, granted_by, expires_at, created_at, revoked_at"

// GrantSession grants reader access on a non-deleted session. It returns
// created=false when the unique grant already existed (active, or revived
// from revoked) and the stored row is returned unchanged in that case.
func (s *Store) GrantSession(ctx context.Context, sessionID string, in GrantInput) (*Grant, bool, error) {
	if strings.TrimSpace(sessionID) == "" {
		return nil, false, fmt.Errorf("%w: session_id is required", ErrInvalidGrant)
	}
	now := s.now()
	subjectType, subjectID, err := normalizeGrantSubject(in.SubjectType, in.SubjectID)
	if err != nil {
		return nil, false, err
	}
	role := in.Role
	if role == "" {
		role = GrantRoleReader
	}
	if role != GrantRoleReader {
		return nil, false, fmt.Errorf("%w: role %q is not grantable (reader only)", ErrInvalidGrant, role)
	}
	grantedBy := strings.TrimSpace(in.GrantedBy)
	if grantedBy == "" {
		return nil, false, fmt.Errorf("%w: granted_by is required", ErrInvalidGrant)
	}
	if utf8.RuneCountInString(grantedBy) > 191 {
		return nil, false, fmt.Errorf("%w: granted_by exceeds 191 characters", ErrInvalidGrant)
	}
	if in.ExpiresAt != nil && !in.ExpiresAt.After(now) {
		return nil, false, fmt.Errorf("%w: expires_at must be in the future", ErrInvalidGrant)
	}
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, fmt.Errorf("sess: grant begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	sess, err := s.selectSessionForUpdate(ctx, tx, sessionID)
	if err != nil {
		return nil, false, err
	}
	if sess.Status == StatusDeleted {
		return nil, false, ErrNotFound
	}
	existing, err := s.grantByKey(ctx, tx, sessionID, subjectType, subjectID, role)
	if err != nil && !isNoRows(err) {
		return nil, false, err
	}
	if existing != nil {
		if existing.RevokedAt == nil {
			if err := tx.Commit(); err != nil {
				return nil, false, fmt.Errorf("sess: grant commit: %w", err)
			}
			return existing, false, nil
		}
		if _, err := tx.ExecContext(ctx, "UPDATE session_grants SET granted_by = ?, expires_at = ?, revoked_at = NULL WHERE grant_id = ?",
			grantedBy, nullableTime(in.ExpiresAt), existing.GrantID); err != nil {
			return nil, false, fmt.Errorf("sess: revive grant: %w", err)
		}
		if err := insertOutbox(ctx, tx, "session.grant_granted", sess, map[string]any{
			"session_id": sessionID, "grant_id": existing.GrantID,
			"subject_type": subjectType, "subject_id": subjectID, "role": role,
		}, now); err != nil {
			return nil, false, err
		}
		if err := tx.Commit(); err != nil {
			return nil, false, fmt.Errorf("sess: grant commit: %w", err)
		}
		existing.GrantedBy = grantedBy
		existing.ExpiresAt = in.ExpiresAt
		existing.RevokedAt = nil
		return existing, false, nil
	}
	grant := &Grant{
		GrantID: s.newID("gr_"), SessionID: sessionID, SubjectType: subjectType,
		SubjectID: subjectID, Role: role, GrantedBy: grantedBy,
		ExpiresAt: in.ExpiresAt, CreatedAt: now,
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO session_grants ("+grantColumns+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULL)",
		grant.GrantID, grant.SessionID, grant.SubjectType, grant.SubjectID, grant.Role,
		grant.GrantedBy, nullableTime(grant.ExpiresAt), grant.CreatedAt); err != nil {
		return nil, false, fmt.Errorf("sess: insert grant: %w", err)
	}
	if err := insertOutbox(ctx, tx, "session.grant_granted", sess, map[string]any{
		"session_id": sessionID, "grant_id": grant.GrantID,
		"subject_type": subjectType, "subject_id": subjectID, "role": role,
	}, now); err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, fmt.Errorf("sess: grant commit: %w", err)
	}
	return grant, true, nil
}

// ListGrants returns a session's grants in creation order, including
// revoked rows (revoked_at marks them inactive).
func (s *Store) ListGrants(ctx context.Context, sessionID string) ([]Grant, error) {
	if _, err := s.GetSession(ctx, sessionID); err != nil {
		return nil, err
	}
	rows, err := s.DB.QueryContext(ctx, "SELECT "+grantColumns+" FROM session_grants WHERE session_id = ? ORDER BY created_at ASC, grant_id ASC", sessionID)
	if err != nil {
		return nil, fmt.Errorf("sess: list grants: %w", err)
	}
	defer rows.Close()
	out := make([]Grant, 0)
	for rows.Next() {
		g, err := scanGrant(rows)
		if err != nil {
			return nil, fmt.Errorf("sess: scan grant: %w", err)
		}
		out = append(out, *g)
	}
	return out, rows.Err()
}

// RevokeGrant stamps revoked_at on one grant by grant_id. It is
// idempotent: an already-revoked grant returns revoked=false.
func (s *Store) RevokeGrant(ctx context.Context, grantID string) (*Grant, bool, error) {
	if strings.TrimSpace(grantID) == "" {
		return nil, false, fmt.Errorf("%w: grant_id is required", ErrInvalidGrant)
	}
	now := s.now()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, fmt.Errorf("sess: revoke grant begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	row := tx.QueryRowContext(ctx, "SELECT "+grantColumns+" FROM session_grants WHERE grant_id = ? FOR UPDATE", grantID)
	grant, err := scanGrant(row)
	if err == sql.ErrNoRows {
		return nil, false, ErrNotFound
	}
	if err != nil {
		return nil, false, fmt.Errorf("sess: lock grant: %w", err)
	}
	if grant.RevokedAt != nil {
		if err := tx.Commit(); err != nil {
			return nil, false, fmt.Errorf("sess: revoke grant commit: %w", err)
		}
		return grant, false, nil
	}
	if _, err := tx.ExecContext(ctx, "UPDATE session_grants SET revoked_at = ? WHERE grant_id = ?", now, grantID); err != nil {
		return nil, false, fmt.Errorf("sess: revoke grant: %w", err)
	}
	if err := insertOutbox(ctx, tx, "session.grant_revoked", &Session{SessionID: grant.SessionID}, map[string]any{
		"session_id": grant.SessionID, "grant_id": grantID,
		"subject_type": grant.SubjectType, "subject_id": grant.SubjectID, "role": grant.Role,
	}, now); err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, fmt.Errorf("sess: revoke grant commit: %w", err)
	}
	grant.RevokedAt = &now
	return grant, true, nil
}

// HasGrant reports whether the caller holds an active (unrevoked,
// unexpired) reader grant on the session. It satisfies GrantChecker:
// Policy consults it with the same fail-closed error semantics as the
// relationship checker. The active set for one session is small, so the
// alias matching runs in Go over the session's active reader grants.
func (s *Store) HasGrant(ctx context.Context, caller Caller, sessionID string) (bool, error) {
	if sessionID == "" {
		return false, nil
	}
	now := s.now()
	rows, err := s.DB.QueryContext(ctx,
		"SELECT "+grantColumns+" FROM session_grants WHERE session_id = ? AND role = ? AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > ?)",
		sessionID, GrantRoleReader, now)
	if err != nil {
		return false, fmt.Errorf("sess: check grant: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		g, err := scanGrant(rows)
		if err != nil {
			return false, fmt.Errorf("sess: scan grant: %w", err)
		}
		switch g.SubjectType {
		case GrantSubjectHuman:
			if aliasMatch(caller.Username, g.SubjectID) || aliasMatch(caller.MatrixUserID, g.SubjectID) {
				return true, nil
			}
		case GrantSubjectTeam:
			for _, team := range caller.Teams {
				if aliasMatch(team, g.SubjectID) {
					return true, nil
				}
			}
		}
	}
	return false, rows.Err()
}

func (s *Store) grantByKey(ctx context.Context, q queryer, sessionID, subjectType, subjectID, role string) (*Grant, error) {
	row := q.QueryRowContext(ctx, "SELECT "+grantColumns+" FROM session_grants WHERE session_id = ? AND subject_type = ? AND subject_id = ? AND role = ?",
		sessionID, subjectType, subjectID, role)
	g, err := scanGrant(row)
	if err == sql.ErrNoRows {
		return nil, err
	}
	if err != nil {
		return nil, fmt.Errorf("sess: get grant by key: %w", err)
	}
	return g, nil
}

func isNoRows(err error) bool { return err == sql.ErrNoRows }

func normalizeGrantSubject(subjectType, subjectID string) (string, string, error) {
	subjectType = strings.TrimSpace(subjectType)
	subjectID = strings.TrimSpace(subjectID)
	var prefix string
	switch subjectType {
	case GrantSubjectHuman:
		prefix = "human:"
	case GrantSubjectTeam:
		prefix = "team:"
	default:
		return "", "", fmt.Errorf("%w: subject_type %q is not grantable (human/team only)", ErrInvalidGrant, subjectType)
	}
	if subjectID == "" {
		return "", "", fmt.Errorf("%w: subject_id is required", ErrInvalidGrant)
	}
	for _, p := range []string{"human:", "agent:", "team:", "worker:"} {
		if strings.HasPrefix(subjectID, p) && p != prefix {
			return "", "", fmt.Errorf("%w: subject_id prefix %q does not match subject_type %q", ErrInvalidGrant, p, subjectType)
		}
	}
	subjectID = strings.TrimPrefix(subjectID, prefix)
	if subjectID == "" || utf8.RuneCountInString(subjectID) > 191 {
		return "", "", fmt.Errorf("%w: subject_id is invalid", ErrInvalidGrant)
	}
	return subjectType, subjectID, nil
}

func scanGrant(row scanner) (*Grant, error) {
	var g Grant
	var expires, revoked sql.NullTime
	if err := row.Scan(&g.GrantID, &g.SessionID, &g.SubjectType, &g.SubjectID, &g.Role,
		&g.GrantedBy, &expires, &g.CreatedAt, &revoked); err != nil {
		return nil, err
	}
	g.ExpiresAt = nullTimePtr(expires)
	g.RevokedAt = nullTimePtr(revoked)
	return &g, nil
}
