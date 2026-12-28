package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

// TestLiveHandoffABA drives the real HandoffRuntime (NewSessClient over HTTP)
// against a real agentteams-service with the sess plane enabled, through a
// full cross-runtime loop:
//
//	runtime A appends -> handoff A->B (acknowledged) -> B appends
//	-> handoff B->A (acknowledged) -> A appends (complete)
//
// and a second session where a deliver callback failure and a verify
// callback failure each move the handoff to failed. It is skipped unless:
//
//	AGENTTEAMS_T22_LIVE_BASE    e.g. http://127.0.0.1:18099
//	AGENTTEAMS_T22_LIVE_TOKEN   the service internal token
func TestLiveHandoffABA(t *testing.T) {
	base := os.Getenv("AGENTTEAMS_T22_LIVE_BASE")
	token := os.Getenv("AGENTTEAMS_T22_LIVE_TOKEN")
	if base == "" || token == "" {
		t.Skip("set AGENTTEAMS_T22_LIVE_BASE and AGENTTEAMS_T22_LIVE_TOKEN to run the A->B->A live handoff")
	}
	ctx := context.Background()
	client := NewSessClient(base, token)

	aGen, bGen := int64(1), int64(2)
	fenceA := map[string]any{"runtime": "qwenpaw", "instance_id": "a-inst", "process_id": "a-proc", "generation": aGen}
	fenceB := map[string]any{"runtime": "pi", "instance_id": "b-inst", "process_id": "b-proc", "generation": bGen}

	event := func(id, kind, role, actorType, actorID, text string, fence map[string]any) map[string]any {
		return map[string]any{
			"schema_version": 1, "event_id": id, "kind": kind, "role": role,
			"actor":  map[string]any{"type": actorType, "id": actorID},
			"origin": map[string]any{"runtime": fence["runtime"], "instance_id": fence["instance_id"], "process_id": fence["process_id"], "generation": fence["generation"]},
			"content": []any{map[string]any{"type": "text", "text": text}},
		}
	}
	appendEvents := func(t *testing.T, sessionID string, fence map[string]any, events ...map[string]any) int64 {
		t.Helper()
		raw, err := client.AppendEvents(ctx, sessionID, map[string]any{"fence": fence, "events": events})
		if err != nil {
			t.Fatalf("append %s: %v", sessionID, err)
		}
		var res struct {
			LastSeq int64 `json:"last_seq"`
		}
		if err := json.Unmarshal(raw, &res); err != nil || res.LastSeq == 0 {
			t.Fatalf("append %s: bad result %s err=%v", sessionID, raw, err)
		}
		return res.LastSeq
	}
	createSession := func(t *testing.T, marker string, fence map[string]any) string {
		t.Helper()
		raw, err := client.CreateSession(ctx, map[string]any{
			"work_key": "t22-aba-" + marker, "work_kind": "task",
			"worker_identity": "t22-aba-worker", "task_id": "task-" + marker, "fence": fence,
		})
		if err != nil {
			t.Fatalf("create session: %v", err)
		}
		var out struct {
			Session struct {
				SessionID string `json:"session_id"`
			} `json:"session"`
		}
		if err := json.Unmarshal(raw, &out); err != nil || out.Session.SessionID == "" {
			t.Fatalf("create session: bad response %s err=%v", raw, err)
		}
		return out.Session.SessionID
	}
	currentRuntime := func(t *testing.T, sessionID string) string {
		t.Helper()
		raw, err := client.GetSession(ctx, sessionID)
		if err != nil {
			t.Fatalf("get session: %v", err)
		}
		var s struct {
			CurrentRuntime string `json:"current_runtime"`
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatalf("get session: %s err=%v", raw, err)
		}
		return s.CurrentRuntime
	}
	// verifyTail checks a handoff's stored resume manifest against the
	// service Export of the same range: tail_sha256 and event_count.
	verifyTail := func(t *testing.T, sessionID string, h *Handoff, from, to int64) error {
		t.Helper()
		var m struct {
			TailSHA256 string `json:"tail_sha256"`
			EventCount int    `json:"event_count"`
		}
		if err := json.Unmarshal(h.Manifest, &m); err != nil {
			return fmt.Errorf("decode stored manifest: %w", err)
		}
		raw, err := client.Export(ctx, sessionID, from, to)
		if err != nil {
			return fmt.Errorf("export: %w", err)
		}
		var exp struct {
			Manifest    json.RawMessage `json:"manifest"`
			EventsJSONL string          `json:"events_jsonl"`
		}
		if err := json.Unmarshal(raw, &exp); err != nil {
			return fmt.Errorf("decode export: %w", err)
		}
		var em struct {
			EventsSHA256 string `json:"events_sha256"`
			EventCount   int    `json:"event_count"`
		}
		if err := json.Unmarshal(exp.Manifest, &em); err != nil {
			return fmt.Errorf("decode export manifest: %w", err)
		}
		sum := sha256.Sum256([]byte(exp.EventsJSONL))
		if hex.EncodeToString(sum[:]) != m.TailSHA256 || em.EventsSHA256 != m.TailSHA256 || em.EventCount != m.EventCount {
			return fmt.Errorf("tail hash/count mismatch: manifest tail=%s count=%d, export hash=%s count=%d",
				m.TailSHA256, m.EventCount, em.EventsSHA256, em.EventCount)
		}
		return nil
	}
	handoffState := func(t *testing.T, sessionID, handoffID string) string {
		t.Helper()
		raw, err := client.GetHandoff(ctx, sessionID, handoffID)
		if err != nil {
			t.Fatalf("get handoff %s: %v", handoffID, err)
		}
		var h struct {
			State string `json:"state"`
		}
		if err := json.Unmarshal(raw, &h); err != nil {
			t.Fatalf("get handoff %s: %s err=%v", handoffID, raw, err)
		}
		return h.State
	}
	lastHandoff := func(t *testing.T, sessionID string) string {
		t.Helper()
		raw, err := client.ListHandoffs(ctx, sessionID)
		if err != nil {
			t.Fatalf("list handoffs: %v", err)
		}
		var out struct {
			Handoffs []struct {
				HandoffID string `json:"handoff_id"`
			} `json:"handoffs"`
		}
		if err := json.Unmarshal(raw, &out); err != nil || len(out.Handoffs) == 0 {
			t.Fatalf("list handoffs: %s err=%v", raw, err)
		}
		return out.Handoffs[len(out.Handoffs)-1].HandoffID
	}

	unique := fmt.Sprintf("%d", time.Now().UnixNano())
	// --- A writes, then hands off to B through the orchestrator ---
	ses := createSession(t, "main-"+unique, fenceA)
	if got := appendEvents(t, ses, fenceA,
		event("t22-a1", "user", "user", "human", "h1", "A starts the task", fenceA),
		event("t22-a2", "assistant", "assistant", "agent", "w1", "A records progress", fenceA)); got != 2 {
		t.Fatalf("A append last_seq = %d, want 2", got)
	}
	rtAB := NewHandoffRuntime(client,
		WithTaskSessionBinding(func(string) (string, HandoffRequest, bool) {
			return ses, HandoffRequest{FromSeq: 1, ToSeq: 2, Target: HandoffTarget{Runtime: "pi", InstanceID: "b-inst", ProcessID: "b-proc", Generation: &bGen}}, true
		}),
		WithHandoffCallbacks(func(*Handoff) error { return nil }, func(h *Handoff) error { return verifyTail(t, ses, h, 1, 2) }))
	if err := rtAB.OnTaskComplete(ctx, "task-main-"+unique); err != nil {
		t.Fatalf("A->B handoff: %v", err)
	}
	if state := handoffState(t, ses, lastHandoff(t, ses)); state != "acknowledged" {
		t.Fatalf("A->B handoff state = %q, want acknowledged", state)
	}
	if got := currentRuntime(t, ses); got != "pi" {
		t.Fatalf("after A->B ack current_runtime = %q, want pi", got)
	}

	// --- B resumes on its own fence, then hands back to A ---
	if got := appendEvents(t, ses, fenceB,
		event("t22-b1", "assistant", "assistant", "agent", "w2", "B resumes and continues", fenceB)); got != 3 {
		t.Fatalf("B append last_seq = %d, want 3", got)
	}
	rtBA := NewHandoffRuntime(client,
		WithTaskSessionBinding(func(string) (string, HandoffRequest, bool) {
			return ses, HandoffRequest{FromSeq: 1, ToSeq: 3, Target: HandoffTarget{Runtime: "qwenpaw", InstanceID: "a-inst", ProcessID: "a-proc", Generation: &aGen}}, true
		}),
		WithHandoffCallbacks(func(*Handoff) error { return nil }, func(h *Handoff) error { return verifyTail(t, ses, h, 1, 3) }))
	if err := rtBA.OnTaskComplete(ctx, "task-main-"+unique); err != nil {
		t.Fatalf("B->A handoff: %v", err)
	}
	if state := handoffState(t, ses, lastHandoff(t, ses)); state != "acknowledged" {
		t.Fatalf("B->A handoff state = %q, want acknowledged", state)
	}
	if got := currentRuntime(t, ses); got != "qwenpaw" {
		t.Fatalf("after B->A ack current_runtime = %q, want qwenpaw", got)
	}
	// --- A completes on its restored fence ---
	if got := appendEvents(t, ses, fenceA,
		event("t22-a3", "assistant", "assistant", "agent", "w1", "A finishes after round trip", fenceA)); got != 4 {
		t.Fatalf("A final append last_seq = %d, want 4", got)
	}

	// --- Callback failures move the handoff to failed ---
	failSes := createSession(t, "fail-"+unique, fenceA)
	appendEvents(t, failSes, fenceA, event("t22-f1", "user", "user", "human", "h1", "failure probe", fenceA))
	boom := errors.New("target runtime unreachable")
	rtFail := NewHandoffRuntime(client,
		WithTaskSessionBinding(func(string) (string, HandoffRequest, bool) {
			return failSes, HandoffRequest{FromSeq: 1, ToSeq: 1, Target: HandoffTarget{Runtime: "pi"}}, true
		}),
		WithHandoffCallbacks(func(*Handoff) error { return boom }, nil))
	if err := rtFail.OnTaskComplete(ctx, "task-fail-"+unique); !errors.Is(err, boom) {
		t.Fatalf("deliver-failure err = %v, want %v", err, boom)
	}
	if state := handoffState(t, failSes, lastHandoff(t, failSes)); state != "failed" {
		t.Fatalf("deliver-failure handoff state = %q, want failed", state)
	}

	verifySes := createSession(t, "verify-"+unique, fenceA)
	appendEvents(t, verifySes, fenceA, event("t22-v1", "user", "user", "human", "h1", "verify probe", fenceA))
	rtVerify := NewHandoffRuntime(client,
		WithTaskSessionBinding(func(string) (string, HandoffRequest, bool) {
			return verifySes, HandoffRequest{FromSeq: 1, ToSeq: 1, Target: HandoffTarget{Runtime: "pi"}}, true
		}),
		WithHandoffCallbacks(func(*Handoff) error { return nil }, func(*Handoff) error { return errors.New("manifest hash mismatch") }))
	if err := rtVerify.OnTaskComplete(ctx, "task-verify-"+unique); err == nil {
		t.Fatal("verify-failure: expected error")
	}
	if state := handoffState(t, verifySes, lastHandoff(t, verifySes)); state != "failed" {
		t.Fatalf("verify-failure handoff state = %q, want failed", state)
	}
}
