package gateway

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/httputil"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/modules/memory"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/modules/memory/meta"
)

// fakeIdemStore is an in-memory memory_idempotency record store for the
// PCProxyBackend idempotency seam tests. The non-idempotency meta.Store
// methods are present to satisfy the interface and are unreachable from
// the backend under test.
type fakeIdemStore struct {
	mu          sync.Mutex
	recs        map[string]meta.IdempotencyRecord
	hideLookups int // LookupIdempotency calls answered "miss" even when a
	// record exists: simulates a concurrent writer not yet visible to our
	// pre-create SELECT (the race window).
}

func (s *fakeIdemStore) LookupIdempotency(_ context.Context, scopedKey string) (meta.IdempotencyRecord, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hideLookups > 0 {
		s.hideLookups--
		return meta.IdempotencyRecord{}, false, nil
	}
	rec, ok := s.recs[scopedKey]
	return rec, ok, nil
}

// RecordIdempotency reports the existing row whenever one exists: on the
// seam-test path the store is only reached after a missed lookup, so any
// existing row is the concurrent-create race.
func (s *fakeIdemStore) RecordIdempotency(_ context.Context, scopedKey string, _ memory.Anchor, entryID, payloadHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.recs[scopedKey]; ok {
		return meta.ErrIdempotencyExists
	}
	s.recs[scopedKey] = meta.IdempotencyRecord{EntryID: entryID, PayloadHash: payloadHash}
	return nil
}

func (s *fakeIdemStore) DeleteIdempotency(_ context.Context, _ memory.Anchor, entryID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, rec := range s.recs {
		if rec.EntryID == entryID {
			delete(s.recs, k)
		}
	}
	return nil
}

func (s *fakeIdemStore) record(scopedKey string) (meta.IdempotencyRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.recs[scopedKey]
	return rec, ok
}

// Unreachable-from-the-backend meta.Store methods (interface satisfaction).

func (s *fakeIdemStore) Tx(context.Context, func(meta.TxHandle) error) error      { return nil }
func (s *fakeIdemStore) EnqueueEvent(context.Context, meta.Event) (int64, error)  { return 0, nil }
func (s *fakeIdemStore) PendingEvents(context.Context, int) ([]meta.Event, error) { return nil, nil }
func (s *fakeIdemStore) UpsertStorageRef(context.Context, meta.StorageRef) error  { return nil }
func (s *fakeIdemStore) GetStorageRef(context.Context, string, string, string) (meta.StorageRef, error) {
	return meta.StorageRef{}, nil
}
func (s *fakeIdemStore) DeleteStorageRef(context.Context, string, string, string) error { return nil }
func (s *fakeIdemStore) RefCountForObjectKey(context.Context, string) (int, error) {
	return 0, nil
}
func (s *fakeIdemStore) UpsertKnowledgeNode(context.Context, meta.KnowledgeNode) error { return nil }
func (s *fakeIdemStore) UpsertKnowledgeEdge(context.Context, meta.KnowledgeEdge) error { return nil }
func (s *fakeIdemStore) RecordPromotion(context.Context, meta.Promotion) (int64, error) {
	return 0, nil
}
func (s *fakeIdemStore) PromotionBySource(context.Context, memory.Anchor, string) (meta.Promotion, bool, error) {
	return meta.Promotion{}, false, nil
}
func (s *fakeIdemStore) ListPromotions(context.Context, memory.Anchor, int) ([]meta.Promotion, error) {
	return nil, nil
}
func (s *fakeIdemStore) EventsSince(context.Context, int64, int, []memory.Anchor) ([]meta.Event, error) {
	return nil, nil
}

func (s *fakeIdemStore) MaxSeq(context.Context) (int64, error) { return 0, nil }

func (s *fakeIdemStore) EventsRetentionBoundary(context.Context, int64, []memory.Anchor) (int64, error) {
	return 0, nil
}

func (s *fakeIdemStore) MarkPublished(context.Context, int64, time.Time) error {
	return nil
}

func (s *fakeIdemStore) RecordDeliveryFailure(context.Context, int64, string) error {
	return nil
}

func (s *fakeIdemStore) ListKnowledgeNodes(context.Context, memory.Anchor) ([]meta.KnowledgeNode, error) {
	return nil, nil
}
func (s *fakeIdemStore) ListKnowledgeEdges(context.Context, memory.Anchor) ([]meta.KnowledgeEdge, error) {
	return nil, nil
}

func (s *fakeIdemStore) CreateExportJob(context.Context, memory.Anchor, string, time.Time) (int64, error) {
	return 0, nil
}

func (s *fakeIdemStore) GetExportJob(context.Context, int64) (meta.ExportJob, error) {
	return meta.ExportJob{}, nil
}

func (s *fakeIdemStore) PendingExportJobs(context.Context, int) ([]meta.ExportJob, error) {
	return nil, nil
}

func (s *fakeIdemStore) LatestDoneExportJob(context.Context, memory.Anchor) (meta.ExportJob, error) {
	return meta.ExportJob{}, sql.ErrNoRows
}

func (s *fakeIdemStore) ClaimExportJob(context.Context, int64, time.Time) (bool, error) {
	return false, nil
}

func (s *fakeIdemStore) RecordExport(context.Context, meta.Export) (int64, error) {
	return 0, nil
}

func newIdemSeamBackend(t *testing.T) (*PCProxyBackend, *fakePC, *fakeIdemStore) {
	t.Helper()
	pc := newFakePC()
	srv := httptest.NewServer(pc)
	t.Cleanup(srv.Close)
	st := &fakeIdemStore{recs: map[string]meta.IdempotencyRecord{}}
	b := NewPCProxyBackend(PCProxyConfig{
		BaseURL: srv.URL + "/internal/v1/mem",
		Token:   testBearer,
		Scopes:  fakeScopes{scopes: map[string]string{agentAnchor: "scp_agent_worker_1", humanAnchor: "scp_human_alice"}},
		Now:     func() time.Time { return testNow },
		Idem:    st,
	})
	return b, pc, st
}

// TestPCProxyBackendIdempotencySemantics is the W1 Store-contract gate for
// the live PC path: same key + same payload replays the first entry, same
// key + different payload is a conflict, the same header under another
// anchor is independent, and a forgotten entry's key is unknown again.
func TestPCProxyBackendIdempotencySemantics(t *testing.T) {
	b, pc, st := newIdemSeamBackend(t)
	ctx := context.Background()
	anchor := memory.Anchor{Kind: memory.KindAgent, ID: "worker-1"}
	key, err := memory.ParseIdempotencyKey("w1-smoke-key")
	if err != nil {
		t.Fatalf("parse key: %v", err)
	}
	in := memory.NewEntry{Anchor: anchor, ContentType: "fact", Text: "payload A", IdempotencyKey: key}

	// Fresh create: one artifact + one record.
	e1, err := b.Create(ctx, in)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	pc.mu.Lock()
	n := len(pc.artifacts)
	pc.mu.Unlock()
	if n != 1 {
		t.Fatalf("artifacts = %d after fresh create, want 1", n)
	}
	rec, ok := st.record(in.ScopedKey())
	if !ok || rec.EntryID != e1.ID || rec.PayloadHash != memory.PayloadHash(in) {
		t.Fatalf("record = %+v ok=%v, want entry %s", rec, ok, e1.ID)
	}

	// Replay same key + same payload: the first entry, no new artifact.
	e2, err := b.Create(ctx, in)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if e2.ID != e1.ID || e2.Text != e1.Text || e2.Revision != e1.Revision {
		t.Fatalf("replay entry = %+v, want %+v", e2, e1)
	}
	pc.mu.Lock()
	n = len(pc.artifacts)
	pc.mu.Unlock()
	if n != 1 {
		t.Fatalf("artifacts = %d after replay, want 1", n)
	}

	// Same key + different payload: idempotency conflict carrying the
	// first entry.
	inB := in
	inB.Text = "payload B"
	_, err = b.Create(ctx, inB)
	if !memory.IsIdempotencyConflict(err) {
		t.Fatalf("err = %v, want idempotency conflict", err)
	}
	c := memory.IdempotencyConflictOf(err)
	if c == nil || c.Existing.ID != e1.ID {
		t.Fatalf("conflict existing = %+v, want entry %s", c, e1.ID)
	}

	// Same header value under another anchor: independent create.
	inH := memory.NewEntry{
		Anchor:      memory.Anchor{Kind: memory.KindHuman, ID: "alice"},
		ContentType: "fact", Text: "payload A", IdempotencyKey: key,
	}
	eH, err := b.Create(ctx, inH)
	if err != nil {
		t.Fatalf("cross-anchor create: %v", err)
	}
	if eH.ID == e1.ID {
		t.Fatalf("cross-anchor create reused entry %s", e1.ID)
	}
	if _, ok := st.record(inH.ScopedKey()); !ok {
		t.Fatalf("cross-anchor record missing for %q", inH.ScopedKey())
	}

	// Forgotten entry's key is unknown again: the same key + payload
	// creates a new entry.
	if err := b.Forget(ctx, anchor, e1.ID, e1.Revision); err != nil {
		t.Fatalf("forget: %v", err)
	}
	if _, ok := st.record(in.ScopedKey()); ok {
		t.Fatalf("record survived forget; the key must be unknown again")
	}
	e3, err := b.Create(ctx, in)
	if err != nil {
		t.Fatalf("recreate after forget: %v", err)
	}
	if e3.ID == e1.ID {
		t.Fatalf("recreate after forget reused entry %s", e1.ID)
	}
	rec3, ok := st.record(in.ScopedKey())
	if !ok || rec3.EntryID != e3.ID {
		t.Fatalf("re-record = %+v ok=%v, want entry %s", rec3, ok, e3.ID)
	}
}

// TestCreateIdempotencyReplayThroughGateway is the W1 HTTP gate for the PC
// memory path: the gateway must forward Idempotency-Key to PCProxyBackend so
// a retried create replays the first entry (no second artifact) and a
// different payload under the same key is a 409 idempotency_conflict. Before
// the gateway wiring fix this returned 400 invalid_request on the first call.
func TestCreateIdempotencyReplayThroughGateway(t *testing.T) {
	b, pc, st := newIdemSeamBackend(t)
	out := &fakeOutbox{}
	gw := newTestServerWithOutbox(t, b, allowedRegistry(), out)
	headers := map[string]string{"Idempotency-Key": "w1-gateway-replay"}
	path := Prefix + "/anchors/" + agentAnchor + "/entries"
	body := `{"content_type":"fact","text":"payload A"}`

	rec := serveRejectWithHeaders(t, gw, http.MethodPost, path, body, managerActor(), headers)
	if rec.Code != http.StatusCreated {
		t.Fatalf("first create status = %d, want 201 (%s)", rec.Code, rec.Body.String())
	}
	var e1 memory.Entry
	if err := json.Unmarshal(rec.Body.Bytes(), &e1); err != nil {
		t.Fatalf("decode first entry %q: %v", rec.Body.String(), err)
	}
	if e1.ID == "" {
		t.Fatalf("first create returned an empty entry id: %s", rec.Body.String())
	}

	rec = serveRejectWithHeaders(t, gw, http.MethodPost, path, body, managerActor(), headers)
	if rec.Code != http.StatusCreated {
		t.Fatalf("replay status = %d, want 201 (%s)", rec.Code, rec.Body.String())
	}
	var e2 memory.Entry
	if err := json.Unmarshal(rec.Body.Bytes(), &e2); err != nil {
		t.Fatalf("decode replay entry %q: %v", rec.Body.String(), err)
	}
	if e2.ID != e1.ID {
		t.Fatalf("replay entry = %s, want the first entry %s", e2.ID, e1.ID)
	}
	pc.mu.Lock()
	artifacts := len(pc.artifacts)
	pc.mu.Unlock()
	if artifacts != 1 {
		t.Fatalf("artifacts = %d after replay, want 1", artifacts)
	}
	key, err := memory.ParseIdempotencyKey("w1-gateway-replay")
	if err != nil {
		t.Fatalf("parse key: %v", err)
	}
	scopedKey := memory.NewEntry{
		Anchor: memory.Anchor{Kind: memory.KindAgent, ID: "worker-1"}, IdempotencyKey: key,
	}.ScopedKey()
	if rec, ok := st.record(scopedKey); !ok || rec.EntryID != e1.ID {
		t.Fatalf("idempotency record = %+v ok=%v, want entry %s", rec, ok, e1.ID)
	}

	rec = serveRejectWithHeaders(t, gw, http.MethodPost, path,
		`{"content_type":"fact","text":"payload B"}`, managerActor(), headers)
	if rec.Code != http.StatusConflict {
		t.Fatalf("conflict status = %d, want 409 (%s)", rec.Code, rec.Body.String())
	}
	env := decodeEnvelope(t, rec)
	if env["code"] != httputil.CodeIdempotencyConflict {
		t.Fatalf("conflict code = %v, want %s", env["code"], httputil.CodeIdempotencyConflict)
	}
	pc.mu.Lock()
	artifacts = len(pc.artifacts)
	pc.mu.Unlock()
	if artifacts != 1 {
		t.Fatalf("artifacts = %d after conflict, want 1", artifacts)
	}
}

// TestCreateIdempotencyReplayEmitsOneEvent pins the outbox side of the
// create-idempotency contract: a genuine first create emits exactly one
// memory.entry.created, an idempotent replay and an idempotency conflict emit
// none, and a later real create/replace still emits its own event.
func TestCreateIdempotencyReplayEmitsOneEvent(t *testing.T) {
	b, _, _ := newIdemSeamBackend(t)
	out := &fakeOutbox{}
	gw := newTestServerWithOutbox(t, b, allowedRegistry(), out)
	headers := map[string]string{"Idempotency-Key": "w1-gateway-event-once"}
	path := Prefix + "/anchors/" + agentAnchor + "/entries"
	body := `{"content_type":"fact","text":"payload A"}`

	rec := serveRejectWithHeaders(t, gw, http.MethodPost, path, body, managerActor(), headers)
	if rec.Code != http.StatusCreated {
		t.Fatalf("first create status = %d, want 201 (%s)", rec.Code, rec.Body.String())
	}
	var e1 memory.Entry
	if err := json.Unmarshal(rec.Body.Bytes(), &e1); err != nil {
		t.Fatalf("decode first entry: %v", err)
	}
	if len(out.events) != 1 || out.events[0].EventType != EventEntryCreated || out.events[0].AggregateID != e1.ID {
		t.Fatalf("events after first create = %+v, want exactly one create for %s", out.events, e1.ID)
	}

	rec = serveRejectWithHeaders(t, gw, http.MethodPost, path, body, managerActor(), headers)
	if rec.Code != http.StatusCreated {
		t.Fatalf("replay status = %d, want 201 (%s)", rec.Code, rec.Body.String())
	}
	var e2 memory.Entry
	if err := json.Unmarshal(rec.Body.Bytes(), &e2); err != nil {
		t.Fatalf("decode replay entry: %v", err)
	}
	if e2.ID != e1.ID {
		t.Fatalf("replay entry = %s, want %s", e2.ID, e1.ID)
	}
	if len(out.events) != 1 {
		t.Fatalf("events after replay = %d, want still 1: %+v", len(out.events), out.events)
	}

	rec = serveRejectWithHeaders(t, gw, http.MethodPost, path,
		`{"content_type":"fact","text":"payload B"}`, managerActor(), headers)
	if rec.Code != http.StatusConflict {
		t.Fatalf("conflict status = %d, want 409 (%s)", rec.Code, rec.Body.String())
	}
	if len(out.events) != 1 {
		t.Fatalf("events after conflict = %d, want still 1: %+v", len(out.events), out.events)
	}

	// A genuine create under a new key still emits exactly one event.
	headers2 := map[string]string{"Idempotency-Key": "w1-gateway-event-once-2"}
	rec = serveRejectWithHeaders(t, gw, http.MethodPost, path,
		`{"content_type":"fact","text":"payload C"}`, managerActor(), headers2)
	if rec.Code != http.StatusCreated {
		t.Fatalf("second create status = %d, want 201 (%s)", rec.Code, rec.Body.String())
	}
	var e3 memory.Entry
	if err := json.Unmarshal(rec.Body.Bytes(), &e3); err != nil {
		t.Fatalf("decode second entry: %v", err)
	}
	if len(out.events) != 2 || out.events[1].EventType != EventEntryCreated || out.events[1].AggregateID != e3.ID {
		t.Fatalf("events after second create = %+v, want a second create for %s", out.events, e3.ID)
	}

	// Replace remains one memory.entry.updated event.
	rec = serveRejectWithHeaders(t, gw, http.MethodPut, path+"/"+e1.ID, `{"text":"payload A v2"}`, managerActor(),
		map[string]string{"If-Match": memory.ETagForRevision(1)})
	if rec.Code != http.StatusOK {
		t.Fatalf("replace status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	if len(out.events) != 3 || out.events[2].EventType != EventEntryUpdated || out.events[2].AggregateID != e1.ID {
		t.Fatalf("events after replace = %+v, want one update for %s", out.events, e1.ID)
	}
}

// TestPCProxyBackendCreateWithResultReplaySignal is the backend-level gate
// for the replay signal: a first create reports Replayed=false, an
// idempotent replay reports true (and returns the first entry), an
// idempotency conflict is an error, and a recreate after the key was
// forgotten (or the entry forgotten) is a fresh, non-replayed create.
func TestPCProxyBackendCreateWithResultReplaySignal(t *testing.T) {
	b, _, st := newIdemSeamBackend(t)
	ctx := context.Background()
	anchor := memory.Anchor{Kind: memory.KindAgent, ID: "worker-1"}
	key, err := memory.ParseIdempotencyKey("w1-replay-signal")
	if err != nil {
		t.Fatalf("parse key: %v", err)
	}
	in := memory.NewEntry{Anchor: anchor, ContentType: "fact", Text: "payload A", IdempotencyKey: key}

	first, err := b.CreateWithResult(ctx, in)
	if err != nil {
		t.Fatalf("first create: %v", err)
	}
	if first.Replayed {
		t.Fatalf("first create reported Replayed=true (entry %s)", first.Entry.ID)
	}
	replay, err := b.CreateWithResult(ctx, in)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if !replay.Replayed {
		t.Fatalf("replay reported Replayed=false (entry %s)", replay.Entry.ID)
	}
	if replay.Entry.ID != first.Entry.ID {
		t.Fatalf("replay entry = %s, want %s", replay.Entry.ID, first.Entry.ID)
	}

	inB := in
	inB.Text = "payload B"
	if _, err := b.CreateWithResult(ctx, inB); !memory.IsIdempotencyConflict(err) {
		t.Fatalf("conflict err = %v, want idempotency conflict", err)
	}

	if err := b.Forget(ctx, anchor, first.Entry.ID, first.Entry.Revision); err != nil {
		t.Fatalf("forget: %v", err)
	}
	if _, ok := st.record(in.ScopedKey()); ok {
		t.Fatalf("idempotency record survived forget; the key must be unknown again")
	}
	recreated, err := b.CreateWithResult(ctx, in)
	if err != nil {
		t.Fatalf("recreate after forget: %v", err)
	}
	if recreated.Replayed {
		t.Fatalf("recreate after forget reported Replayed=true (entry %s)", recreated.Entry.ID)
	}
	if recreated.Entry.ID == first.Entry.ID {
		t.Fatalf("recreate after forget reused entry %s", first.Entry.ID)
	}
}

// TestCreateWithResultReplaySkipsEventAndHook isolates the gateway's use of
// the replay signal: a backend create that reports Replayed=true still
// answers 201 with the existing entry, but appends no outbox event and does
// not fire the on-write (KB dirty) hook.
func TestCreateWithResultReplaySkipsEventAndHook(t *testing.T) {
	out := &fakeOutbox{}
	var writes int
	gw, err := New(Config{
		Backend: &stubBackend{createReplay: true}, Registry: allowedRegistry(), Meta: out,
		BearerToken: testBearer, ClaimsSecret: testSecret,
		Now:     func() time.Time { return testNow },
		OnWrite: func(memory.Anchor) { writes++ },
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	rec := serveRejectWithHeaders(t, gw, http.MethodPost,
		Prefix+"/anchors/"+agentAnchor+"/entries",
		`{"content_type":"fact","text":"hello"}`, managerActor(),
		map[string]string{"Idempotency-Key": "stub-replay"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("replay status = %d, want 201 (%s)", rec.Code, rec.Body.String())
	}
	if len(out.events) != 0 {
		t.Fatalf("replay emitted events: %+v", out.events)
	}
	if writes != 0 {
		t.Fatalf("replay fired OnWrite %d times", writes)
	}
}

// TestPCProxyBackendIdempotencyRaceLoser covers the concurrent-create race:
// our pre-create lookup misses (the winner's row is not visible yet), our
// artifact create lands in PC, and the record insert then loses. Same
// payload -> discard ours, return the winner's entry; different payload ->
// discard ours, report the conflict.
func TestPCProxyBackendIdempotencyRaceLoser(t *testing.T) {
	b, pc, st := newIdemSeamBackend(t)
	ctx := context.Background()
	anchor := memory.Anchor{Kind: memory.KindAgent, ID: "worker-1"}
	key, err := memory.ParseIdempotencyKey("w1-race-key")
	if err != nil {
		t.Fatalf("parse key: %v", err)
	}
	in := memory.NewEntry{Anchor: anchor, ContentType: "fact", Text: "payload A", IdempotencyKey: key}

	// Winner record + winner artifact already present.
	pc.mu.Lock()
	pc.artifacts["art_winner"] = &fakeArtifact{
		ScopeID: "scp_agent_worker_1", ID: "art_winner", Kind: "fact",
		Text: "payload A", Revision: 1, State: "active", CreatedAt: testNow,
	}
	pc.mu.Unlock()
	st.mu.Lock()
	st.recs[in.ScopedKey()] = meta.IdempotencyRecord{EntryID: "art_winner", PayloadHash: memory.PayloadHash(in)}
	st.hideLookups = 1 // pre-create lookup misses; the recovery lookup sees the winner
	st.mu.Unlock()

	res, err := b.CreateWithResult(ctx, in)
	if err != nil {
		t.Fatalf("race-lose same payload: %v", err)
	}
	e := res.Entry
	if !res.Replayed {
		t.Fatalf("race-lose same payload reported Replayed=false (entry %s)", e.ID)
	}
	if e.ID != "art_winner" {
		t.Fatalf("race-lose returned entry %s, want the winner", e.ID)
	}
	// Our extra artifact was forgotten (the winner's stays active).
	pc.mu.Lock()
	forgotten := 0
	for _, a := range pc.artifacts {
		if a.State == "forgotten" && a.ID != "art_winner" {
			forgotten++
		}
	}
	pc.mu.Unlock()
	if forgotten != 1 {
		t.Fatalf("forgotten extras = %d, want 1", forgotten)
	}

	// Same race with a different payload: ours discarded, conflict with
	// the winner's entry.
	inB := in
	inB.Text = "payload B"
	st.mu.Lock()
	st.hideLookups = 1
	st.mu.Unlock()
	_, err = b.Create(ctx, inB)
	if !memory.IsIdempotencyConflict(err) {
		t.Fatalf("race-lose different payload: err = %v, want idempotency conflict", err)
	}
	if c := memory.IdempotencyConflictOf(err); c == nil || c.Existing.ID != "art_winner" {
		t.Fatalf("conflict existing = %+v, want the winner", c)
	}
}
