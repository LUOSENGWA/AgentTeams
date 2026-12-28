package sess

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/httputil"
)

// API is the service-layer boundary the HTTP face delegates to. *Store
// satisfies it; tests substitute a fake.
type API interface {
	CreateSession(ctx context.Context, in CreateSessionInput) (*Session, bool, error)
	GetSession(ctx context.Context, sessionID string) (*Session, error)
	AppendEvents(ctx context.Context, sessionID string, fence Fence, events []IngestEvent) (AppendResult, error)
	EndSession(ctx context.Context, sessionID string, fence Fence) error
	ListEvents(ctx context.Context, sessionID string, opts ListEventsOptions) ([]Event, error)
	ListGaps(ctx context.Context, sessionID string) ([]Gap, error)
	RecordGap(ctx context.Context, sessionID string, startSeq, endSeq int64, reason, detectedBy string, detail json.RawMessage) error
	Export(ctx context.Context, sessionID string, fromSeq, toSeq int64) (ExportResult, error)
	CreateHandoff(ctx context.Context, sessionID string, fromSeq, toSeq int64, target ResumeEndpoint, pcHandoffRef string) (*Handoff, bool, error)
	GetHandoff(ctx context.Context, handoffID string) (*Handoff, error)
	ListHandoffs(ctx context.Context, sessionID string) ([]Handoff, error)
	TransitionHandoff(ctx context.Context, handoffID, next string) (*Handoff, error)
	GrantSession(ctx context.Context, sessionID string, in GrantInput) (*Grant, bool, error)
	ListGrants(ctx context.Context, sessionID string) ([]Grant, error)
	RevokeGrant(ctx context.Context, grantID string) (*Grant, bool, error)
	SoftDeleteSession(ctx context.Context, sessionID, requestedBy, reason string) error
}

// Handler serves the sess HTTP face. The internal face
// (/internal/v1/sessions, behind httpapi.InternalAuth) carries every
// operation; the public face (public.go, read-only, behind
// identity.Middleware) enforces the caller ACL through Authorizer. A nil
// Store answers 503 instead of pretending the ledger exists.
type Handler struct {
	Store      API
	Authorizer Authorizer
	Log        *slog.Logger
}

// RoutePrefix is the internal mount prefix for the sess face.
const RoutePrefix = "/internal/v1/sessions"

const maxSessRequestBody = 1 << 20 // 1 MiB: one append batch cap + envelope

// Register mounts every sess route on mux under RoutePrefix.
func (h *Handler) Register(mux *http.ServeMux) {
	mux.Handle("POST "+RoutePrefix, http.HandlerFunc(h.create))
	mux.Handle("GET "+RoutePrefix+"/{id}", http.HandlerFunc(h.get))
	mux.Handle("POST "+RoutePrefix+"/{id}/events", http.HandlerFunc(h.appendEvents))
	mux.Handle("POST "+RoutePrefix+"/{id}/end", http.HandlerFunc(h.end))
	mux.Handle("GET "+RoutePrefix+"/{id}/events", http.HandlerFunc(h.listEvents))
	mux.Handle("GET "+RoutePrefix+"/{id}/gaps", http.HandlerFunc(h.listGaps))
	mux.Handle("POST "+RoutePrefix+"/{id}/gaps", http.HandlerFunc(h.recordGap))
	mux.Handle("GET "+RoutePrefix+"/{id}/export", http.HandlerFunc(h.export))
	mux.Handle("POST "+RoutePrefix+"/{id}/handoffs", http.HandlerFunc(h.createHandoff))
	mux.Handle("GET "+RoutePrefix+"/{id}/handoffs", http.HandlerFunc(h.listHandoffs))
	mux.Handle("GET "+RoutePrefix+"/{id}/handoffs/{handoff_id}", http.HandlerFunc(h.getHandoff))
	mux.Handle("POST "+RoutePrefix+"/{id}/handoffs/{handoff_id}/transition", http.HandlerFunc(h.transitionHandoff))
	mux.Handle("POST "+RoutePrefix+"/{id}/grants", http.HandlerFunc(h.grantSession))
	mux.Handle("GET "+RoutePrefix+"/{id}/grants", http.HandlerFunc(h.listGrants))
	mux.Handle("DELETE "+RoutePrefix+"/{id}/grants/{grant_id}", http.HandlerFunc(h.revokeGrant))
	mux.Handle("DELETE "+RoutePrefix+"/{id}", http.HandlerFunc(h.softDelete))
}

// --- request/response DTOs (snake_case wire names, like canonical v1) ---

type createSessionRequest struct {
	WorkKey         string `json:"work_key"`
	WorkKind        string `json:"work_kind"`
	WorkerIdentity  string `json:"worker_identity"`
	ParentSessionID string `json:"parent_session_id,omitempty"`
	AgentUID        string `json:"agent_uid,omitempty"`
	HumanUID        string `json:"human_uid,omitempty"`
	TeamID          string `json:"team_id,omitempty"`
	ProjectUID      string `json:"project_uid,omitempty"`
	TaskID          string `json:"task_id,omitempty"`
	RoomID          string `json:"room_id,omitempty"`
	Title           string `json:"title,omitempty"`
	RetentionClass  string `json:"retention_class,omitempty"`
	E2EERoom        bool   `json:"e2ee_room,omitempty"`
	LegalHold       bool   `json:"legal_hold,omitempty"`
	ContentMode     string `json:"content_mode,omitempty"`
	Fence           *Fence `json:"fence,omitempty"`
}

type createSessionResponse struct {
	Session SessionView `json:"session"`
	Created bool        `json:"created"`
}

type SessionView struct {
	SessionID         string `json:"session_id"`
	SchemaVersion     int    `json:"schema_version"`
	WorkKey           string `json:"work_key"`
	WorkKind          string `json:"work_kind"`
	WorkerIdentity    string `json:"worker_identity"`
	ParentSessionID   string `json:"parent_session_id,omitempty"`
	AgentUID          string `json:"agent_uid,omitempty"`
	HumanUID          string `json:"human_uid,omitempty"`
	TeamID            string `json:"team_id,omitempty"`
	ProjectUID        string `json:"project_uid,omitempty"`
	TaskID            string `json:"task_id,omitempty"`
	RoomID            string `json:"room_id,omitempty"`
	Title             string `json:"title,omitempty"`
	Status            string `json:"status"`
	LastSeq           int64  `json:"last_seq"`
	EventCount        int64  `json:"event_count"`
	ContentBytes      int64  `json:"content_bytes"`
	CurrentRuntime    string `json:"current_runtime,omitempty"`
	CurrentInstanceID string `json:"current_instance_id,omitempty"`
	CurrentProcessID  string `json:"current_process_id,omitempty"`
	CurrentGeneration *int64 `json:"current_generation,omitempty"`
	E2EERoom          bool   `json:"e2ee_room"`
	ContentMode       string `json:"content_mode"`
	RetentionClass    string `json:"retention_class"`
	LegalHold         bool   `json:"legal_hold"`
	ExpiresAt         string `json:"expires_at,omitempty"`
	ArchivedAt        string `json:"archived_at,omitempty"`
	DeletedAt         string `json:"deleted_at,omitempty"`
	RedactionState    string `json:"redaction_state"`
	CreatedAt         string `json:"created_at"`
	UpdatedAt         string `json:"updated_at"`
	LastEventAt       string `json:"last_event_at,omitempty"`
}

func toSessionView(s *Session) SessionView {
	if s == nil {
		return SessionView{}
	}
	v := SessionView{
		SessionID: s.SessionID, SchemaVersion: s.SchemaVersion, WorkKey: s.WorkKey,
		WorkKind: s.WorkKind, WorkerIdentity: s.WorkerIdentity, ParentSessionID: s.ParentSessionID,
		AgentUID: s.AgentUID, HumanUID: s.HumanUID, TeamID: s.TeamID, ProjectUID: s.ProjectUID,
		TaskID: s.TaskID, RoomID: s.RoomID, Title: s.Title, Status: s.Status,
		LastSeq: s.LastSeq, EventCount: s.EventCount, ContentBytes: s.ContentBytes,
		CurrentRuntime: s.CurrentRuntime, CurrentInstanceID: s.CurrentInstanceID,
		CurrentProcessID: s.CurrentProcessID, CurrentGeneration: s.CurrentGeneration,
		E2EERoom: s.E2EERoom, ContentMode: s.ContentMode, RetentionClass: s.RetentionClass,
		LegalHold: s.LegalHold, RedactionState: s.RedactionState,
		CreatedAt: formatTime(s.CreatedAt), UpdatedAt: formatTime(s.UpdatedAt),
	}
	if s.ExpiresAt != nil {
		v.ExpiresAt = formatTime(*s.ExpiresAt)
	}
	if s.ArchivedAt != nil {
		v.ArchivedAt = formatTime(*s.ArchivedAt)
	}
	if s.DeletedAt != nil {
		v.DeletedAt = formatTime(*s.DeletedAt)
	}
	if s.LastEventAt != nil {
		v.LastEventAt = formatTime(*s.LastEventAt)
	}
	return v
}

type appendEventsRequest struct {
	Fence  Fence         `json:"fence"`
	Events []IngestEvent `json:"events"`
}

type endRequest struct {
	Fence Fence `json:"fence"`
}

type recordGapRequest struct {
	StartSeq   int64           `json:"start_seq"`
	EndSeq     int64           `json:"end_seq"`
	Reason     string          `json:"reason"`
	DetectedBy string          `json:"detected_by"`
	Detail     json.RawMessage `json:"detail,omitempty"`
}

type softDeleteRequest struct {
	RequestedBy string `json:"requested_by"`
	Reason      string `json:"reason,omitempty"`
}

type exportResponse struct {
	Manifest    json.RawMessage `json:"manifest"`
	EventsJSONL string          `json:"events_jsonl"`
}

type createHandoffRequest struct {
	FromSeq      int64          `json:"from_seq"`
	ToSeq        int64          `json:"to_seq"`
	Target       ResumeEndpoint `json:"target"`
	PCHandoffRef string         `json:"pc_handoff_ref,omitempty"`
}

type transitionHandoffRequest struct {
	State string `json:"state"`
}

type HandoffView struct {
	HandoffID      string          `json:"handoff_id"`
	SessionID      string          `json:"session_id"`
	BoundarySeq    int64           `json:"boundary_seq"`
	Source         ResumeEndpoint  `json:"source"`
	Target         ResumeEndpoint  `json:"target"`
	State          string          `json:"state"`
	Manifest       json.RawMessage `json:"manifest"`
	PCHandoffRef   string          `json:"pc_handoff_ref,omitempty"`
	CreatedAt      string          `json:"created_at"`
	CommittedAt    string          `json:"committed_at,omitempty"`
	DeliveredAt    string          `json:"delivered_at,omitempty"`
	AcknowledgedAt string          `json:"acknowledged_at,omitempty"`
}

func toHandoffView(h *Handoff) HandoffView {
	if h == nil {
		return HandoffView{}
	}
	v := HandoffView{
		HandoffID: h.HandoffID, SessionID: h.SessionID, BoundarySeq: h.BoundarySeq,
		Source: h.Source, Target: h.Target, State: h.State,
		Manifest: h.ManifestJSON, PCHandoffRef: h.PCHandoffRef, CreatedAt: formatTime(h.CreatedAt),
	}
	if h.CommittedAt != nil {
		v.CommittedAt = formatTime(*h.CommittedAt)
	}
	if h.DeliveredAt != nil {
		v.DeliveredAt = formatTime(*h.DeliveredAt)
	}
	if h.AcknowledgedAt != nil {
		v.AcknowledgedAt = formatTime(*h.AcknowledgedAt)
	}
	return v
}

// --- handlers ---

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.Store == nil {
		httputil.WriteError(w, http.StatusServiceUnavailable, httputil.CodeInternal, "session plane is disabled")
		return
	}
	var req createSessionRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	sess, created, err := h.Store.CreateSession(r.Context(), CreateSessionInput{
		WorkKey: req.WorkKey, WorkKind: req.WorkKind, WorkerIdentity: req.WorkerIdentity,
		ParentSessionID: req.ParentSessionID, AgentUID: req.AgentUID, HumanUID: req.HumanUID,
		TeamID: req.TeamID, ProjectUID: req.ProjectUID, TaskID: req.TaskID, RoomID: req.RoomID,
		Title: req.Title, RetentionClass: req.RetentionClass, E2EERoom: req.E2EERoom,
		LegalHold: req.LegalHold, ContentMode: req.ContentMode, Fence: req.Fence,
	})
	if err != nil {
		writeStoreError(w, err, "create session")
		return
	}
	status := http.StatusCreated
	if !created {
		status = http.StatusOK
	}
	httputil.WriteJSON(w, status, createSessionResponse{Session: toSessionView(sess), Created: created})
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.Store == nil {
		httputil.WriteError(w, http.StatusServiceUnavailable, httputil.CodeInternal, "session plane is disabled")
		return
	}
	sess, err := h.Store.GetSession(r.Context(), r.PathValue("id"))
	if err != nil {
		writeStoreError(w, err, "get session")
		return
	}
	httputil.WriteJSON(w, http.StatusOK, toSessionView(sess))
}

func (h *Handler) appendEvents(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.Store == nil {
		httputil.WriteError(w, http.StatusServiceUnavailable, httputil.CodeInternal, "session plane is disabled")
		return
	}
	var req appendEventsRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	if req.Fence.Runtime == "" {
		httputil.WriteError(w, http.StatusBadRequest, httputil.CodeInvalidRequest, "fence.runtime is required")
		return
	}
	result, err := h.Store.AppendEvents(r.Context(), r.PathValue("id"), req.Fence, req.Events)
	if err != nil {
		writeStoreError(w, err, "append events")
		return
	}
	httputil.WriteJSON(w, http.StatusOK, result)
}

func (h *Handler) end(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.Store == nil {
		httputil.WriteError(w, http.StatusServiceUnavailable, httputil.CodeInternal, "session plane is disabled")
		return
	}
	var req endRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	if err := h.Store.EndSession(r.Context(), r.PathValue("id"), req.Fence); err != nil {
		writeStoreError(w, err, "end session")
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"session_id": r.PathValue("id"), "status": StatusEnded})
}

func (h *Handler) listEvents(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.Store == nil {
		httputil.WriteError(w, http.StatusServiceUnavailable, httputil.CodeInternal, "session plane is disabled")
		return
	}
	opts := ListEventsOptions{}
	if v := r.URL.Query().Get("after_seq"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			httputil.WriteError(w, http.StatusBadRequest, httputil.CodeInvalidRequest, "after_seq must be a non-negative integer")
			return
		}
		opts.AfterSeq = n
	}
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			httputil.WriteError(w, http.StatusBadRequest, httputil.CodeInvalidRequest, "limit must be a positive integer")
			return
		}
		opts.Limit = n
	}
	events, err := h.Store.ListEvents(r.Context(), r.PathValue("id"), opts)
	if err != nil {
		writeStoreError(w, err, "list events")
		return
	}
	if events == nil {
		events = []Event{}
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"events": events})
}

func (h *Handler) listGaps(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.Store == nil {
		httputil.WriteError(w, http.StatusServiceUnavailable, httputil.CodeInternal, "session plane is disabled")
		return
	}
	gaps, err := h.Store.ListGaps(r.Context(), r.PathValue("id"))
	if err != nil {
		writeStoreError(w, err, "list gaps")
		return
	}
	if gaps == nil {
		gaps = []Gap{}
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"gaps": gaps})
}

func (h *Handler) recordGap(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.Store == nil {
		httputil.WriteError(w, http.StatusServiceUnavailable, httputil.CodeInternal, "session plane is disabled")
		return
	}
	var req recordGapRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	if err := h.Store.RecordGap(r.Context(), r.PathValue("id"), req.StartSeq, req.EndSeq, req.Reason, req.DetectedBy, req.Detail); err != nil {
		writeStoreError(w, err, "record gap")
		return
	}
	httputil.WriteJSON(w, http.StatusCreated, map[string]any{
		"session_id": r.PathValue("id"), "start_seq": req.StartSeq, "end_seq": req.EndSeq,
	})
}

func (h *Handler) export(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.Store == nil {
		httputil.WriteError(w, http.StatusServiceUnavailable, httputil.CodeInternal, "session plane is disabled")
		return
	}
	var fromSeq, toSeq int64
	for _, q := range []struct {
		name string
		dst  *int64
	}{{"from_seq", &fromSeq}, {"to_seq", &toSeq}} {
		if v := r.URL.Query().Get(q.name); v != "" {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil {
				httputil.WriteError(w, http.StatusBadRequest, httputil.CodeInvalidRequest, q.name+" must be an integer")
				return
			}
			*q.dst = n
		}
	}
	result, err := h.Store.Export(r.Context(), r.PathValue("id"), fromSeq, toSeq)
	if err != nil {
		writeStoreError(w, err, "export session")
		return
	}
	httputil.WriteJSON(w, http.StatusOK, exportResponse{Manifest: result.ManifestJSON, EventsJSONL: string(result.EventsJSONL)})
}

func (h *Handler) softDelete(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.Store == nil {
		httputil.WriteError(w, http.StatusServiceUnavailable, httputil.CodeInternal, "session plane is disabled")
		return
	}
	var req softDeleteRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	if req.RequestedBy == "" {
		httputil.WriteError(w, http.StatusBadRequest, httputil.CodeInvalidRequest, "requested_by is required")
		return
	}
	if err := h.Store.SoftDeleteSession(r.Context(), r.PathValue("id"), req.RequestedBy, req.Reason); err != nil {
		writeStoreError(w, err, "soft delete session")
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"session_id": r.PathValue("id"), "status": StatusDeleted})
}

func (h *Handler) createHandoff(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.Store == nil {
		httputil.WriteError(w, http.StatusServiceUnavailable, httputil.CodeInternal, "session plane is disabled")
		return
	}
	var req createHandoffRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	if req.Target.Runtime == "" {
		httputil.WriteError(w, http.StatusBadRequest, httputil.CodeInvalidRequest, "target.runtime is required")
		return
	}
	got, created, err := h.Store.CreateHandoff(r.Context(), r.PathValue("id"), req.FromSeq, req.ToSeq, req.Target, req.PCHandoffRef)
	if err != nil {
		writeStoreError(w, err, "create handoff")
		return
	}
	status := http.StatusCreated
	if !created {
		status = http.StatusOK
	}
	httputil.WriteJSON(w, status, toHandoffView(got))
}

func (h *Handler) listHandoffs(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.Store == nil {
		httputil.WriteError(w, http.StatusServiceUnavailable, httputil.CodeInternal, "session plane is disabled")
		return
	}
	hs, err := h.Store.ListHandoffs(r.Context(), r.PathValue("id"))
	if err != nil {
		writeStoreError(w, err, "list handoffs")
		return
	}
	views := make([]HandoffView, 0, len(hs))
	for i := range hs {
		views = append(views, toHandoffView(&hs[i]))
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"handoffs": views})
}

func (h *Handler) getHandoff(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.Store == nil {
		httputil.WriteError(w, http.StatusServiceUnavailable, httputil.CodeInternal, "session plane is disabled")
		return
	}
	got, err := h.Store.GetHandoff(r.Context(), r.PathValue("handoff_id"))
	if err != nil {
		writeStoreError(w, err, "get handoff")
		return
	}
	if got.SessionID != r.PathValue("id") {
		httputil.WriteError(w, http.StatusNotFound, httputil.CodeNotFound, "handoff not found")
		return
	}
	httputil.WriteJSON(w, http.StatusOK, toHandoffView(got))
}

func (h *Handler) transitionHandoff(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.Store == nil {
		httputil.WriteError(w, http.StatusServiceUnavailable, httputil.CodeInternal, "session plane is disabled")
		return
	}
	var req transitionHandoffRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	if req.State == "" {
		httputil.WriteError(w, http.StatusBadRequest, httputil.CodeInvalidRequest, "state is required")
		return
	}
	// Verify ownership before mutating: a handoff id addressed under the
	// wrong session must not transition.
	cur, err := h.Store.GetHandoff(r.Context(), r.PathValue("handoff_id"))
	if err != nil {
		writeStoreError(w, err, "get handoff")
		return
	}
	if cur.SessionID != r.PathValue("id") {
		httputil.WriteError(w, http.StatusNotFound, httputil.CodeNotFound, "handoff not found")
		return
	}
	got, err := h.Store.TransitionHandoff(r.Context(), r.PathValue("handoff_id"), req.State)
	if err != nil {
		writeStoreError(w, err, "transition handoff")
		return
	}
	httputil.WriteJSON(w, http.StatusOK, toHandoffView(got))
}

type grantRequest struct {
	SubjectType string `json:"subject_type"`
	SubjectID   string `json:"subject_id"`
	Role        string `json:"role,omitempty"`
	GrantedBy   string `json:"granted_by"`
	ExpiresAt   string `json:"expires_at,omitempty"`
}

type GrantView struct {
	GrantID     string `json:"grant_id"`
	SessionID   string `json:"session_id"`
	SubjectType string `json:"subject_type"`
	SubjectID   string `json:"subject_id"`
	Role        string `json:"role"`
	GrantedBy   string `json:"granted_by"`
	ExpiresAt   string `json:"expires_at,omitempty"`
	CreatedAt   string `json:"created_at"`
	RevokedAt   string `json:"revoked_at,omitempty"`
}

func toGrantView(g *Grant) GrantView {
	if g == nil {
		return GrantView{}
	}
	v := GrantView{
		GrantID: g.GrantID, SessionID: g.SessionID, SubjectType: g.SubjectType,
		SubjectID: g.SubjectID, Role: g.Role, GrantedBy: g.GrantedBy,
		CreatedAt: formatTime(g.CreatedAt),
	}
	if g.ExpiresAt != nil {
		v.ExpiresAt = formatTime(*g.ExpiresAt)
	}
	if g.RevokedAt != nil {
		v.RevokedAt = formatTime(*g.RevokedAt)
	}
	return v
}

// grantSession grants a reader-only human/team grant (internal face
// only; the public face never mutates grants).
func (h *Handler) grantSession(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.Store == nil {
		httputil.WriteError(w, http.StatusServiceUnavailable, httputil.CodeInternal, "session plane is disabled")
		return
	}
	var req grantRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeDecodeError(w, err)
		return
	}
	in := GrantInput{SubjectType: req.SubjectType, SubjectID: req.SubjectID, Role: req.Role, GrantedBy: req.GrantedBy}
	if req.ExpiresAt != "" {
		t, err := time.Parse(time.RFC3339Nano, req.ExpiresAt)
		if err != nil {
			httputil.WriteError(w, http.StatusBadRequest, httputil.CodeInvalidRequest, "expires_at must be RFC3339")
			return
		}
		in.ExpiresAt = &t
	}
	got, created, err := h.Store.GrantSession(r.Context(), r.PathValue("id"), in)
	if err != nil {
		writeStoreError(w, err, "grant session")
		return
	}
	status := http.StatusCreated
	if !created {
		status = http.StatusOK
	}
	httputil.WriteJSON(w, status, toGrantView(got))
}

func (h *Handler) listGrants(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.Store == nil {
		httputil.WriteError(w, http.StatusServiceUnavailable, httputil.CodeInternal, "session plane is disabled")
		return
	}
	gs, err := h.Store.ListGrants(r.Context(), r.PathValue("id"))
	if err != nil {
		writeStoreError(w, err, "list grants")
		return
	}
	views := make([]GrantView, 0, len(gs))
	for i := range gs {
		views = append(views, toGrantView(&gs[i]))
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"grants": views})
}

func (h *Handler) revokeGrant(w http.ResponseWriter, r *http.Request) {
	if h == nil || h.Store == nil {
		httputil.WriteError(w, http.StatusServiceUnavailable, httputil.CodeInternal, "session plane is disabled")
		return
	}
	got, _, err := h.Store.RevokeGrant(r.Context(), r.PathValue("grant_id"))
	if err != nil {
		writeStoreError(w, err, "revoke grant")
		return
	}
	if got.SessionID != r.PathValue("id") {
		httputil.WriteError(w, http.StatusNotFound, httputil.CodeNotFound, "grant not found")
		return
	}
	httputil.WriteJSON(w, http.StatusOK, toGrantView(got))
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) error {
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, maxSessRequestBody)).Decode(v)
}

func writeDecodeError(w http.ResponseWriter, err error) {
	httputil.WriteError(w, http.StatusBadRequest, httputil.CodeInvalidRequest, "invalid JSON body")
}

// writeStoreError maps sentinel store errors to the frozen error codes and
// never echoes driver/SQL detail text.
func writeStoreError(w http.ResponseWriter, err error, op string) {
	switch {
	case errors.Is(err, ErrNotFound):
		httputil.WriteError(w, http.StatusNotFound, httputil.CodeNotFound, "session not found")
	case errors.Is(err, ErrStaleExecution):
		httputil.WriteError(w, http.StatusConflict, httputil.CodeIdempotencyConflict, "stale execution fence")
	case errors.Is(err, ErrEventConflict):
		httputil.WriteError(w, http.StatusConflict, httputil.CodeIdempotencyConflict, "event conflict")
	case errors.Is(err, ErrSessionEnded):
		httputil.WriteError(w, http.StatusConflict, httputil.CodeAlreadyExists, "session ended")
	case errors.Is(err, ErrLegalHold):
		httputil.WriteError(w, http.StatusConflict, httputil.CodeForbidden, "session under legal hold")
	case errors.Is(err, ErrBatchTooLarge):
		httputil.WriteError(w, http.StatusRequestEntityTooLarge, httputil.CodeInvalidRequest, "batch too large")
	case errors.Is(err, ErrUnsupportedSchemaVersion), errors.Is(err, ErrInvalidEvent),
		errors.Is(err, ErrInvalidSession), errors.Is(err, ErrInvalidRange),
		errors.Is(err, ErrInvalidHandoff), errors.Is(err, ErrInvalidResume),
		errors.Is(err, ErrInvalidGrant), errors.Is(err, ErrPlaintextNotAllowed), errors.Is(err, ErrContentTooLarge):
		httputil.WriteError(w, http.StatusBadRequest, httputil.CodeInvalidRequest, err.Error())
	default:
		httputil.WriteError(w, http.StatusInternalServerError, httputil.CodeInternal, "session operation failed")
	}
}
