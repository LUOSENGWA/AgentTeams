package sess

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeAPI struct {
	createErr   error
	getErr      error
	appendErr   error
	endErr      error
	lastCreate  CreateSessionInput
	lastAppend  []IngestEvent
	lastFence   Fence
	lastSession *Session
	getSession  *Session
}

func (f *fakeAPI) CreateSession(_ context.Context, in CreateSessionInput) (*Session, bool, error) {
	f.lastCreate = in
	if f.createErr != nil {
		return nil, false, f.createErr
	}
	s := &Session{SessionID: "ses_test", SchemaVersion: 1, WorkKey: in.WorkKey, WorkKind: in.WorkKind,
		WorkerIdentity: in.WorkerIdentity, Status: StatusActive, ContentMode: ContentModePlaintext,
		RetentionClass: RetentionDefault}
	if f.lastSession != nil {
		s = f.lastSession
	}
	return s, true, nil
}
func (f *fakeAPI) GetSession(_ context.Context, id string) (*Session, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	if f.getSession != nil {
		return f.getSession, nil
	}
	return &Session{SessionID: id, Status: StatusActive, ContentMode: ContentModePlaintext}, nil
}
func (f *fakeAPI) AppendEvents(_ context.Context, _ string, fence Fence, events []IngestEvent) (AppendResult, error) {
	f.lastFence, f.lastAppend = fence, events
	if f.appendErr != nil {
		return AppendResult{}, f.appendErr
	}
	return AppendResult{Accepted: []AcceptedEvent{{EventID: "e1", Seq: 1}}, Duplicates: []string{}, LastSeq: 1}, nil
}
func (f *fakeAPI) EndSession(_ context.Context, _ string, _ Fence) error { return f.endErr }
func (f *fakeAPI) ListEvents(_ context.Context, _ string, _ ListEventsOptions) ([]Event, error) {
	return []Event{{SessionID: "ses_1", Seq: 1, EventID: "e1", Kind: KindUser}}, nil
}
func (f *fakeAPI) ListGaps(_ context.Context, _ string) ([]Gap, error) { return []Gap{}, nil }
func (f *fakeAPI) RecordGap(_ context.Context, _ string, _, _ int64, _, _ string, _ json.RawMessage) error {
	return nil
}
func (f *fakeAPI) Export(_ context.Context, _ string, _, _ int64) (ExportResult, error) {
	return ExportResult{EventsJSONL: []byte("{}\n"), ManifestJSON: []byte(`{"schema_version":1}`)}, nil
}
func (f *fakeAPI) GrantSession(_ context.Context, sessionID string, in GrantInput) (*Grant, bool, error) {
	role := in.Role
	if role == "" {
		role = GrantRoleReader
	}
	return &Grant{GrantID: "gr_1", SessionID: sessionID, SubjectType: in.SubjectType, SubjectID: in.SubjectID, Role: role, GrantedBy: in.GrantedBy, ExpiresAt: in.ExpiresAt, CreatedAt: testNow}, true, nil
}
func (f *fakeAPI) ListGrants(_ context.Context, sessionID string) ([]Grant, error) {
	return []Grant{{GrantID: "gr_1", SessionID: sessionID, SubjectType: GrantSubjectHuman, SubjectID: "@alice:local", Role: GrantRoleReader, GrantedBy: "admin", CreatedAt: testNow}}, nil
}
func (f *fakeAPI) RevokeGrant(_ context.Context, id string) (*Grant, bool, error) {
	return &Grant{GrantID: id, SessionID: "ses_1", SubjectType: GrantSubjectHuman, SubjectID: "@alice:local", Role: GrantRoleReader, GrantedBy: "admin", CreatedAt: testNow, RevokedAt: &testNow}, true, nil
}
func (f *fakeAPI) SoftDeleteSession(_ context.Context, _, _, _ string) error { return nil }
func (f *fakeAPI) CreateHandoff(_ context.Context, sessionID string, fromSeq, toSeq int64, target ResumeEndpoint, _ string) (*Handoff, bool, error) {
	return &Handoff{HandoffID: "ho_1", SessionID: sessionID, BoundarySeq: toSeq, Source: ResumeEndpoint{Runtime: "dsh"}, Target: target, State: HandoffPrepared, ManifestJSON: []byte(`{"kind":"cross_runtime_resume"}`), CreatedAt: testNow}, true, nil
}
func (f *fakeAPI) GetHandoff(_ context.Context, id string) (*Handoff, error) {
	return &Handoff{HandoffID: id, SessionID: "ses_1", BoundarySeq: 2, State: HandoffPrepared, ManifestJSON: []byte(`{"kind":"cross_runtime_resume"}`), CreatedAt: testNow}, nil
}
func (f *fakeAPI) ListHandoffs(_ context.Context, _ string) ([]Handoff, error) {
	return []Handoff{{HandoffID: "ho_1", SessionID: "ses_1", BoundarySeq: 2, State: HandoffPrepared, ManifestJSON: []byte(`{"kind":"cross_runtime_resume"}`), CreatedAt: testNow}}, nil
}
func (f *fakeAPI) TransitionHandoff(_ context.Context, id, next string) (*Handoff, error) {
	return &Handoff{HandoffID: id, SessionID: "ses_1", BoundarySeq: 2, State: next, ManifestJSON: []byte(`{"kind":"cross_runtime_resume"}`), CreatedAt: testNow}, nil
}

func muxFor(t *testing.T, api API) *http.ServeMux {
	t.Helper()
	mux := http.NewServeMux()
	(&Handler{Store: api}).Register(mux)
	return mux
}

func call(t *testing.T, mux http.Handler, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestHandlerCreateMapsFields(t *testing.T) {
	api := &fakeAPI{}
	rec := call(t, muxFor(t, api), "POST", "/internal/v1/sessions",
		`{"work_key":"wk1","work_kind":"task","worker_identity":"@w:local","title":"T","fence":{"runtime":"qwenpaw","instance_id":"i1"}}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if api.lastCreate.WorkKey != "wk1" || api.lastCreate.Fence == nil || api.lastCreate.Fence.Runtime != "qwenpaw" {
		t.Fatalf("create input not mapped: %+v", api.lastCreate)
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["created"] != true || out["session"].(map[string]any)["session_id"] != "ses_test" {
		t.Fatalf("bad response: %s", rec.Body.String())
	}
}

func TestHandlerAppendRequiresFenceRuntime(t *testing.T) {
	rec := call(t, muxFor(t, &fakeAPI{}), "POST", "/internal/v1/sessions/ses_1/events",
		`{"fence":{},"events":[]}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestHandlerAppendPassesFenceAndEvents(t *testing.T) {
	api := &fakeAPI{}
	rec := call(t, muxFor(t, api), "POST", "/internal/v1/sessions/ses_1/events",
		`{"fence":{"runtime":"dsh","instance_id":"i9"},"events":[{"schema_version":1,"event_id":"e1","kind":"user","role":"user","actor":{"type":"human"},"origin":{"runtime":"dsh"},"content":[]}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if api.lastFence.Runtime != "dsh" || len(api.lastAppend) != 1 || api.lastAppend[0].EventID != "e1" {
		t.Fatalf("append not forwarded: fence=%+v events=%+v", api.lastFence, api.lastAppend)
	}
}

func TestHandlerErrorMapping(t *testing.T) {
	cases := []struct {
		name string
		api  *fakeAPI
		want int
	}{
		{"not found", &fakeAPI{getErr: ErrNotFound}, http.StatusNotFound},
		{"stale", &fakeAPI{appendErr: ErrStaleExecution}, http.StatusConflict},
		{"ended", &fakeAPI{appendErr: ErrSessionEnded}, http.StatusConflict},
		{"invalid", &fakeAPI{appendErr: fmt.Errorf("%w: bad kind", ErrInvalidEvent)}, http.StatusBadRequest},
		{"batch too large", &fakeAPI{appendErr: ErrBatchTooLarge}, http.StatusRequestEntityTooLarge},
		{"internal", &fakeAPI{getErr: errors.New("db exploded")}, http.StatusInternalServerError},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			method, path, body := "GET", "/internal/v1/sessions/ses_x", ""
			if tc.api.appendErr != nil {
				method, path = "POST", "/internal/v1/sessions/ses_x/events"
				body = `{"fence":{"runtime":"dsh"},"events":[]}`
			}
			rec := call(t, muxFor(t, tc.api), method, path, body)
			if rec.Code != tc.want {
				t.Fatalf("status=%d want %d body=%s", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}

func TestHandlerNilStore503(t *testing.T) {
	mux := http.NewServeMux()
	(&Handler{}).Register(mux)
	rec := call(t, mux, "GET", "/internal/v1/sessions/ses_1", "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestHandlerHandoffCreateListGetTransition(t *testing.T) {
	mux := muxFor(t, &fakeAPI{})
	rec := call(t, mux, "POST", "/internal/v1/sessions/ses_1/handoffs", `{"from_seq":1,"to_seq":2,"target":{"runtime":"pi"}}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out["handoff_id"] != "ho_1" || out["state"] != "prepared" || out["boundary_seq"] != float64(2) {
		t.Fatalf("create body = %s", rec.Body.String())
	}
	rec = call(t, mux, "GET", "/internal/v1/sessions/ses_1/handoffs", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"handoff_id":"ho_1"`) {
		t.Fatalf("list status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = call(t, mux, "GET", "/internal/v1/sessions/ses_1/handoffs/ho_1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("get status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = call(t, mux, "GET", "/internal/v1/sessions/ses_other/handoffs/ho_1", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-session get status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = call(t, mux, "POST", "/internal/v1/sessions/ses_1/handoffs/ho_1/transition", `{"state":"committed"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"state":"committed"`) {
		t.Fatalf("transition status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = call(t, mux, "POST", "/internal/v1/sessions/ses_1/handoffs", `{"from_seq":1,"to_seq":2,"target":{}}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty target status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestHandlerGrantListRevoke(t *testing.T) {
	mux := muxFor(t, &fakeAPI{})
	rec := call(t, mux, "POST", "/internal/v1/sessions/ses_1/grants", `{"subject_type":"human","subject_id":"@alice:local","granted_by":"admin"}`)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"grant_id":"gr_1"`) || !strings.Contains(rec.Body.String(), `"role":"reader"`) {
		t.Fatalf("grant status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = call(t, mux, "GET", "/internal/v1/sessions/ses_1/grants", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"grant_id":"gr_1"`) {
		t.Fatalf("list status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = call(t, mux, "DELETE", "/internal/v1/sessions/ses_1/grants/gr_1", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"revoked_at"`) {
		t.Fatalf("revoke status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = call(t, mux, "DELETE", "/internal/v1/sessions/ses_other/grants/gr_1", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-session revoke status=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestHandlerListEventsBadQuery(t *testing.T) {
	rec := call(t, muxFor(t, &fakeAPI{}), "GET", "/internal/v1/sessions/ses_1/events?after_seq=abc", "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
}
