// Package audit records the service's own authorization decisions in
// ops.audit_events (15 号 model; DDL 58 §4.3).
//
// Scope (frozen): the service audits only decisions IT makes — every
// public response with status >= 400 is recorded as decision=deny with
// deny_reason = the error code (or the proxied action for 409
// pass-throughs). Successful requests write no row. Recording is
// best-effort: a sink failure logs but never changes the response.
package audit

import (
	"context"
	"database/sql"
	"log/slog"
	"time"
)

// Decision values (DDL comment: allow|deny|pending_approval). The service
// only produces deny in R1.
const DecisionDeny = "deny"

// SourceService is the ops.audit_events.source value for service-side rows.
const SourceService = "service"

// ActorType values (DDL: VARCHAR(16)). human covers admin/manager/
// team-leader/human callers; worker covers L3 agent callers; unknown is
// used when no identity could be established (e.g. 401).
const (
	ActorHuman   = "human"
	ActorWorker  = "worker"
	ActorUnknown = "unknown"
)

// TeamUIDMaxLen is the ops.audit_events.team_uid column width. team_uid is
// a CHAR(26) uid in the T1 model; R1 has no uid registry, so a team slug
// is recorded verbatim only while it fits, otherwise NULL (frozen
// decision, 58 audit note).
const TeamUIDMaxLen = 26

// TeamUID maps a team slug to the audit team_uid value (slug if it fits
// CHAR(26), else "" → NULL).
func TeamUID(slug string) string {
	if len(slug) <= TeamUIDMaxLen {
		return slug
	}
	return ""
}

// Event is one audited decision.
type Event struct {
	RequestID  string
	TraceID    string
	ActorType  string // human | worker | unknown
	ActorID    string // canonical username; "unknown" when unauthenticated
	OnBehalfOf string // reserved (R1: always empty)
	TeamUID    string // "" → NULL
	Action     string // e.g. "create worker", "get worker", "proxied_update worker"
	Decision   string // deny in R1
	DenyReason string // the error code, e.g. "forbidden"
	TokenJTI   string
	Client     string
	Source     string // default "service"
	At         time.Time
}

// Sink persists audit events.
type Sink interface {
	Record(ctx context.Context, ev Event)
}

// MySQLSink writes to ops.audit_events.
type MySQLSink struct {
	db  *sql.DB
	log *slog.Logger
}

// NewMySQLSink builds the ops.audit_events sink.
func NewMySQLSink(db *sql.DB, log *slog.Logger) *MySQLSink {
	if log == nil {
		log = slog.Default()
	}
	return &MySQLSink{db: db, log: log}
}

// Record inserts one event, best-effort (errors are logged, not returned).
func (s *MySQLSink) Record(ctx context.Context, ev Event) {
	if ev.Source == "" {
		ev.Source = SourceService
	}
	if ev.ActorType == "" {
		ev.ActorType = ActorUnknown
	}
	if ev.ActorID == "" {
		ev.ActorID = "unknown"
	}
	if ev.At.IsZero() {
		ev.At = time.Now()
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO audit_events
			(request_id, trace_id, actor_type, actor_id, on_behalf_of_id, team_uid,
			 action, decision, deny_reason, source, token_jti, client, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ev.RequestID, ev.TraceID, ev.ActorType, ev.ActorID, nullStr(ev.OnBehalfOf),
		nullStr(ev.TeamUID), ev.Action, ev.Decision, nullStr(ev.DenyReason),
		ev.Source, nullStr(ev.TokenJTI), nullStr(ev.Client), ev.At)
	if err != nil {
		s.log.Warn("audit record failed", "action", ev.Action, "err", err)
	}
}

// Noop discards events (tests, disabled mode).
type Noop struct{}

func (Noop) Record(context.Context, Event) {}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}
