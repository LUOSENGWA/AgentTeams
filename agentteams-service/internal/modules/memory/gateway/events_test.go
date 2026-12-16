package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/modules/memory"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/modules/memory/meta"
)

// seedOutboxEvents returns three rows covering all three common anchor
// kinds: seq 1 = worker's own agent anchor, seq 2 = team anchor named by
// alice's claims, seq 3 = alice's own human anchor.
func seedOutboxEvents() []meta.Event {
	now := testNow
	return []meta.Event{
		{Seq: 1, AggregateType: "entry", AggregateID: "e1",
			Anchor:    memory.Anchor{Kind: memory.KindAgent, ID: "worker-1"},
			EventType: EventEntryCreated, Payload: `{"event_type":"memory.entry.created","entry_id":"e1"}`,
			CreatedAt: now},
		{Seq: 2, AggregateType: "entry", AggregateID: "e2",
			Anchor:    memory.Anchor{Kind: memory.KindTeam, ID: "t-1"},
			EventType: EventEntryUpdated, Payload: `{"event_type":"memory.entry.updated","entry_id":"e2"}`,
			CreatedAt: now},
		{Seq: 3, AggregateType: "entry", AggregateID: "e3",
			Anchor:    memory.Anchor{Kind: memory.KindHuman, ID: "alice"},
			EventType: EventEntryDeleted, Payload: `{"event_type":"memory.entry.deleted","entry_id":"e3"}`,
			CreatedAt: now},
	}
}

func newEventsTestServer(t *testing.T, out *fakeOutbox, window int64) *Server {
	t.Helper()
	cfg := Config{
		Backend: &stubBackend{}, Registry: allowedRegistry(), Meta: out,
		BearerToken: testBearer, ClaimsSecret: testSecret,
		Now: func() time.Time { return testNow },
	}
	if window > 0 {
		cfg.EventsRetentionWindow = window
	}
	gw, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return gw
}

// serveEvents issues GET {Prefix}/events?query under actor's claims.
func serveEvents(t *testing.T, gw *Server, actor Actor, query string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	gw.Mount(testMounter{mux})
	path := Prefix + "/events"
	if query != "" {
		path += "?" + query
	}
	req := httptest.NewRequest(http.MethodGet, path, strings.NewReader(""))
	req.Header.Set("Authorization", "Bearer "+testBearer)
	setActorHeaders(req, actor)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// TestEventsFaceL1GlobalCursor: an L1 caller reads every row in seq order
// with the cursor advancing to the last seq served (design §4.4 cursor).
func TestEventsFaceL1GlobalCursor(t *testing.T) {
	out := &fakeOutbox{events: seedOutboxEvents()}
	gw := newEventsTestServer(t, out, 0)
	rec := serveEvents(t, gw, managerActor(), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (%s)", rec.Code, rec.Body.String())
	}
	var body EventsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v (%s)", err, rec.Body.String())
	}
	if len(body.Events) != 3 {
		t.Fatalf("events = %d, want 3", len(body.Events))
	}
	for i, wantSeq := range []int64{1, 2, 3} {
		if body.Events[i].Seq != wantSeq {
			t.Fatalf("events[%d].seq = %d, want %d", i, body.Events[i].Seq, wantSeq)
		}
	}
	if body.NextAfterSeq != 3 {
		t.Fatalf("next_after_seq = %d, want 3", body.NextAfterSeq)
	}
	if body.Events[0].AnchorType != "agent" || body.Events[0].AnchorID != "worker-1" {
		t.Fatalf("event[0] anchor = %s:%s", body.Events[0].AnchorType, body.Events[0].AnchorID)
	}
}

// TestEventsFaceWorkerSeesOnlyOwnAnchor: a worker actor sees only events on
// its own agent anchor (W1 isolation over the cursor).
func TestEventsFaceWorkerSeesOnlyOwnAnchor(t *testing.T) {
	out := &fakeOutbox{events: seedOutboxEvents()}
	gw := newEventsTestServer(t, out, 0)
	rec := serveEvents(t, gw, workerActor(), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (%s)", rec.Code, rec.Body.String())
	}
	var body EventsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Events) != 1 || body.Events[0].Seq != 1 {
		t.Fatalf("worker saw %+v, want only seq 1", body.Events)
	}
}

// TestEventsFaceHumanSeesClaimedAnchors: a human actor sees its own human
// anchor plus the team anchor named by its claims — never others' anchors.
func TestEventsFaceHumanSeesClaimedAnchors(t *testing.T) {
	out := &fakeOutbox{events: seedOutboxEvents()}
	gw := newEventsTestServer(t, out, 0)
	rec := serveEvents(t, gw, humanActor(), "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (%s)", rec.Code, rec.Body.String())
	}
	var body EventsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Events) != 2 || body.Events[0].Seq != 2 || body.Events[1].Seq != 3 {
		t.Fatalf("human saw %+v, want seqs 2 and 3", body.Events)
	}
}

// TestEventsFaceSinceAndLimit: resume semantics — since=2 returns the rows
// after seq 2, limited to two.
func TestEventsFaceSinceAndLimit(t *testing.T) {
	events := append(seedOutboxEvents(), meta.Event{
		Seq: 4, AggregateType: "promotion", AggregateID: "e4",
		Anchor:    memory.Anchor{Kind: memory.KindProject, ID: "p-1"},
		EventType: EventPromotionCreated, Payload: `{"event_type":"memory.promotion.created","entry_id":"e4"}`,
		CreatedAt: testNow,
	})
	out := &fakeOutbox{events: events}
	gw := newEventsTestServer(t, out, 0)
	rec := serveEvents(t, gw, managerActor(), "since=2&limit=2")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (%s)", rec.Code, rec.Body.String())
	}
	var body EventsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Events) != 2 || body.Events[0].Seq != 3 || body.Events[1].Seq != 4 {
		t.Fatalf("saw %+v, want seqs 3 and 4", body.Events)
	}
	if body.NextAfterSeq != 4 {
		t.Fatalf("next_after_seq = %d, want 4", body.NextAfterSeq)
	}
}

// TestEventsFace410BeyondWindow: a cursor that has fallen out of the
// retention window answers 410 with a re-list hint (design §4.4).
func TestEventsFace410BeyondWindow(t *testing.T) {
	events := make([]meta.Event, 0, 6)
	for seq := int64(1); seq <= 6; seq++ {
		events = append(events, meta.Event{
			Seq: seq, AggregateType: "entry", AggregateID: "e",
			Anchor:    memory.Anchor{Kind: memory.KindAgent, ID: "worker-1"},
			EventType: EventEntryCreated, Payload: `{}`, CreatedAt: testNow,
		})
	}
	out := &fakeOutbox{events: events}
	gw := newEventsTestServer(t, out, 5)
	rec := serveEvents(t, gw, managerActor(), "since=0")
	if rec.Code != http.StatusGone {
		t.Fatalf("status = %d, want 410 (%s)", rec.Code, rec.Body.String())
	}
	var env struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if env.Code != "gone" {
		t.Fatalf("code = %q, want gone", env.Code)
	}
	// A cursor inside the window still reads: since=1 keeps 5 seqs.
	rec = serveEvents(t, gw, managerActor(), "since=1")
	if rec.Code != http.StatusOK {
		t.Fatalf("in-window status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var body EventsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Events) != 5 {
		t.Fatalf("events = %d, want 5", len(body.Events))
	}
}

// TestEventsFaceSparseSeqJumpKeepsRetainedCursor reproduces the live
// OceanBase auto_increment jump (all rows retained, seq 1..69 then
// 1000001/1000002): retention is a window of events, not a numeric seq span,
// so a cursor at 0 must still read every retained row instead of 410.
func TestEventsFaceSparseSeqJumpKeepsRetainedCursor(t *testing.T) {
	events := make([]meta.Event, 0, 71)
	add := func(seq int64) {
		events = append(events, meta.Event{
			Seq: seq, AggregateType: "entry", AggregateID: "e",
			Anchor:    memory.Anchor{Kind: memory.KindAgent, ID: "worker-1"},
			EventType: EventEntryCreated, Payload: `{}`, CreatedAt: testNow,
		})
	}
	for seq := int64(1); seq <= 69; seq++ {
		add(seq)
	}
	add(1000001)
	add(1000002)

	out := &fakeOutbox{events: events}
	gw := newEventsTestServer(t, out, 0)
	rec := serveEvents(t, gw, managerActor(), "since=0&limit=200")
	if rec.Code != http.StatusOK {
		t.Fatalf("since=0 status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var body EventsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Events) != len(events) {
		t.Fatalf("events = %d, want all %d retained rows", len(body.Events), len(events))
	}
	if body.Events[0].Seq != 1 || body.Events[len(body.Events)-1].Seq != 1000002 {
		t.Fatalf("seq range = %d..%d, want 1..1000002", body.Events[0].Seq, body.Events[len(body.Events)-1].Seq)
	}
	if body.NextAfterSeq != 1000002 {
		t.Fatalf("next_after_seq = %d, want 1000002", body.NextAfterSeq)
	}

	// Cursor semantics are unchanged across the jump: after_seq=69 resumes
	// at the two newer rows and the limit still pages.
	rec = serveEvents(t, gw, managerActor(), "since=69&limit=5")
	if rec.Code != http.StatusOK {
		t.Fatalf("since=69 status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var resume EventsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resume); err != nil {
		t.Fatalf("decode resume: %v", err)
	}
	if len(resume.Events) != 2 || resume.Events[0].Seq != 1000001 || resume.Events[1].Seq != 1000002 {
		t.Fatalf("resume events = %+v, want seqs 1000001,1000002", resume.Events)
	}
}

// TestEventsFaceRetentionCountIgnoresSeqGap pins the retained boundary as the
// (window+1)-th newest retained row: with window 5 and seqs containing a
// 1,000,000 jump, since=0 is still 410 and re-list points at seq 1, while
// since=1 (exactly five retained events remain) is 200.
func TestEventsFaceRetentionCountIgnoresSeqGap(t *testing.T) {
	seqs := []int64{1, 2, 3, 1000000, 1000001, 1000002}
	events := make([]meta.Event, 0, len(seqs))
	for _, seq := range seqs {
		events = append(events, meta.Event{
			Seq: seq, AggregateType: "entry", AggregateID: "e",
			Anchor:    memory.Anchor{Kind: memory.KindAgent, ID: "worker-1"},
			EventType: EventEntryCreated, Payload: `{}`, CreatedAt: testNow,
		})
	}
	out := &fakeOutbox{events: events}
	gw := newEventsTestServer(t, out, 5)

	rec := serveEvents(t, gw, managerActor(), "since=0")
	if rec.Code != http.StatusGone {
		t.Fatalf("status = %d, want 410 (%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "re-list from seq=1") {
		t.Fatalf("410 body must point at the retained boundary seq 1: %s", rec.Body.String())
	}

	rec = serveEvents(t, gw, managerActor(), "since=1&limit=200")
	if rec.Code != http.StatusOK {
		t.Fatalf("since=1 status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var body EventsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Events) != 5 || body.Events[0].Seq != 2 || body.Events[4].Seq != 1000002 {
		t.Fatalf("events = %+v, want seqs 2,3,1000000,1000001,1000002", body.Events)
	}
}

// TestEventsFacePrunedSparseHistoryStill410: when only the newest window+1
// rows remain (older events really are gone), a sparse-seq table must still
// answer 410 to a cursor that would skip them.
func TestEventsFacePrunedSparseHistoryStill410(t *testing.T) {
	events := []meta.Event{
		{Seq: 1000001, AggregateType: "entry", AggregateID: "e", Anchor: memory.Anchor{Kind: memory.KindAgent, ID: "worker-1"}, EventType: EventEntryCreated, Payload: `{}`, CreatedAt: testNow},
		{Seq: 1000002, AggregateType: "entry", AggregateID: "e", Anchor: memory.Anchor{Kind: memory.KindAgent, ID: "worker-1"}, EventType: EventEntryCreated, Payload: `{}`, CreatedAt: testNow},
		{Seq: 1000003, AggregateType: "entry", AggregateID: "e", Anchor: memory.Anchor{Kind: memory.KindAgent, ID: "worker-1"}, EventType: EventEntryCreated, Payload: `{}`, CreatedAt: testNow},
	}
	out := &fakeOutbox{events: events}
	gw := newEventsTestServer(t, out, 2)

	rec := serveEvents(t, gw, managerActor(), "since=0")
	if rec.Code != http.StatusGone {
		t.Fatalf("status = %d, want 410 (%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "re-list from seq=1000001") {
		t.Fatalf("410 body must point at the retained boundary seq 1000001: %s", rec.Body.String())
	}
	rec = serveEvents(t, gw, managerActor(), "since=1000001&limit=200")
	if rec.Code != http.StatusOK {
		t.Fatalf("since=1000001 status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var body EventsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Events) != 2 {
		t.Fatalf("events = %d, want 2", len(body.Events))
	}
}

// TestEventsFaceRetentionScopedToAuthorizedAnchors: the retention boundary of
// an L2 caller counts only its authorized rows. Another anchor's volume must
// not 410 a worker whose own visible stream fits the window; the privileged
// L1 view of the same rows still sees its own (global) boundary.
func TestEventsFaceRetentionScopedToAuthorizedAnchors(t *testing.T) {
	events := []meta.Event{
		{Seq: 1, AggregateType: "entry", AggregateID: "w1", Anchor: memory.Anchor{Kind: memory.KindAgent, ID: "worker-1"}, EventType: EventEntryCreated, Payload: `{}`, CreatedAt: testNow},
		{Seq: 2, AggregateType: "entry", AggregateID: "w2", Anchor: memory.Anchor{Kind: memory.KindAgent, ID: "worker-1"}, EventType: EventEntryCreated, Payload: `{}`, CreatedAt: testNow},
		{Seq: 3, AggregateType: "entry", AggregateID: "h1", Anchor: memory.Anchor{Kind: memory.KindHuman, ID: "alice"}, EventType: EventEntryCreated, Payload: `{}`, CreatedAt: testNow},
		{Seq: 4, AggregateType: "entry", AggregateID: "h2", Anchor: memory.Anchor{Kind: memory.KindHuman, ID: "alice"}, EventType: EventEntryCreated, Payload: `{}`, CreatedAt: testNow},
		{Seq: 5, AggregateType: "entry", AggregateID: "h3", Anchor: memory.Anchor{Kind: memory.KindHuman, ID: "alice"}, EventType: EventEntryCreated, Payload: `{}`, CreatedAt: testNow},
		{Seq: 6, AggregateType: "entry", AggregateID: "h4", Anchor: memory.Anchor{Kind: memory.KindHuman, ID: "alice"}, EventType: EventEntryCreated, Payload: `{}`, CreatedAt: testNow},
	}
	out := &fakeOutbox{events: events}
	gw := newEventsTestServer(t, out, 2)

	rec := serveEvents(t, gw, workerActor(), "since=0")
	if rec.Code != http.StatusOK {
		t.Fatalf("worker status = %d, want 200 (%s)", rec.Code, rec.Body.String())
	}
	var workerBody EventsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &workerBody); err != nil {
		t.Fatalf("decode worker: %v", err)
	}
	if len(workerBody.Events) != 2 || workerBody.Events[0].Seq != 1 {
		t.Fatalf("worker events = %+v, want only its two rows", workerBody.Events)
	}

	rec = serveEvents(t, gw, managerActor(), "since=0")
	if rec.Code != http.StatusGone {
		t.Fatalf("manager status = %d, want 410 (%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "re-list from seq=4") {
		t.Fatalf("manager 410 must point at global boundary seq 4: %s", rec.Body.String())
	}
}

// TestEventsFaceBadCursor: malformed since/limit values are rejected with
// 400 before any store access.
func TestEventsFaceBadCursor(t *testing.T) {
	out := &fakeOutbox{events: seedOutboxEvents()}
	gw := newEventsTestServer(t, out, 0)
	cases := []struct{ query string }{
		{"since=-1"},
		{"since=abc"},
		{"limit=0"},
		{"limit=-2"},
	}
	for _, tc := range cases {
		rec := serveEvents(t, gw, managerActor(), tc.query)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("query %q: status = %d, want 400 (%s)", tc.query, rec.Code, rec.Body.String())
		}
	}
}
