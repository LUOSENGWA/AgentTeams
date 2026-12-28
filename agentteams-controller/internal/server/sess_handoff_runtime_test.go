package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
)

func boundRuntime(fc *fakeHandoffClient, deliver, verify func(h *Handoff) error) *HandoffRuntime {
	return NewHandoffRuntime(fc,
		WithTaskSessionBinding(func(taskID string) (string, HandoffRequest, bool) {
			if taskID != "task_1" {
				return "", HandoffRequest{}, false
			}
			return "ses_1", HandoffRequest{FromSeq: 1, ToSeq: 2, Target: HandoffTarget{Runtime: "pi"}}, true
		}),
		WithHandoffCallbacks(deliver, verify))
}

func TestHandoffRuntimeTaskCompleteRunsFullSequence(t *testing.T) {
	fc := &fakeHandoffClient{}
	rt := boundRuntime(fc, func(*Handoff) error { return nil }, func(*Handoff) error { return nil })
	if err := rt.OnTaskComplete(context.Background(), "task_1"); err != nil {
		t.Fatal(err)
	}
	want := []string{"committed", "delivered", "acknowledged"}
	if fmt.Sprint(fc.transitions) != fmt.Sprint(want) {
		t.Fatalf("transitions = %v, want %v", fc.transitions, want)
	}
}

func TestHandoffRuntimeDeliverCallbackFailureMarksFailed(t *testing.T) {
	fc := &fakeHandoffClient{}
	boom := errors.New("target runtime unreachable")
	rt := boundRuntime(fc, func(*Handoff) error { return boom }, nil)
	if err := rt.OnTaskComplete(context.Background(), "task_1"); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want delivery error", err)
	}
	want := []string{"committed", "failed"}
	if fmt.Sprint(fc.transitions) != fmt.Sprint(want) {
		t.Fatalf("transitions = %v, want %v", fc.transitions, want)
	}
}

func TestHandoffRuntimeVerifyCallbackFailureMarksFailed(t *testing.T) {
	fc := &fakeHandoffClient{}
	boom := errors.New("manifest hash mismatch")
	rt := boundRuntime(fc, func(*Handoff) error { return nil }, func(*Handoff) error { return boom })
	if err := rt.OnTaskComplete(context.Background(), "task_1"); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want verify error", err)
	}
	want := []string{"committed", "delivered", "failed"}
	if fmt.Sprint(fc.transitions) != fmt.Sprint(want) {
		t.Fatalf("transitions = %v, want %v", fc.transitions, want)
	}
}

func TestHandoffRuntimeUnboundTaskIsNoop(t *testing.T) {
	fc := &fakeHandoffClient{}
	rt := boundRuntime(fc, func(*Handoff) error { return nil }, nil)
	if err := rt.OnTaskComplete(context.Background(), "task_other"); err != nil {
		t.Fatal(err)
	}
	if len(fc.transitions) != 0 {
		t.Fatalf("transitions = %v, want none", fc.transitions)
	}
}

func TestHandoffRuntimeUnconfiguredCallbacksIsNoop(t *testing.T) {
	fc := &fakeHandoffClient{}
	rt := NewHandoffRuntime(fc, WithTaskSessionBinding(func(string) (string, HandoffRequest, bool) {
		return "ses_1", HandoffRequest{Target: HandoffTarget{Runtime: "pi"}}, true
	}))
	if rt.Enabled() {
		t.Fatal("runtime without deliver callback must be disabled")
	}
	if err := rt.OnTaskComplete(context.Background(), "task_1"); err != nil {
		t.Fatal(err)
	}
	if len(fc.transitions) != 0 {
		t.Fatalf("transitions = %v, want none", fc.transitions)
	}
}

type fakeSessionEnder struct {
	ended []string
	err   error
}

func (f *fakeSessionEnder) EndSession(_ context.Context, sessionID string, _ any) (json.RawMessage, error) {
	f.ended = append(f.ended, sessionID)
	if f.err != nil {
		return nil, f.err
	}
	return json.RawMessage(`{"session_id":"` + sessionID + `"}`), nil
}

func TestHandoffRuntimeSessionEndEndsThenRunsSequence(t *testing.T) {
	fc := &fakeHandoffClient{}
	ender := &fakeSessionEnder{}
	rt := NewHandoffRuntime(fc,
		WithHandoffCallbacks(func(*Handoff) error { return nil }, nil),
		WithSessionEnder(ender))
	h, err := rt.OnSessionEnd(context.Background(), "ses_9", HandoffRequest{FromSeq: 3, ToSeq: 4, Target: HandoffTarget{Runtime: "qwenpaw"}})
	if err != nil || h == nil || h.State != "acknowledged" {
		t.Fatalf("session end = %+v err=%v", h, err)
	}
	if len(ender.ended) != 1 || ender.ended[0] != "ses_9" {
		t.Fatalf("ended = %v, want [ses_9]", ender.ended)
	}
	want := []string{"committed", "delivered", "acknowledged"}
	if fmt.Sprint(fc.transitions) != fmt.Sprint(want) {
		t.Fatalf("transitions = %v, want %v", fc.transitions, want)
	}
}

func TestHandoffRuntimeSessionEndFailureSkipsHandoff(t *testing.T) {
	fc := &fakeHandoffClient{}
	ender := &fakeSessionEnder{err: errors.New("session already ended elsewhere")}
	rt := NewHandoffRuntime(fc,
		WithHandoffCallbacks(func(*Handoff) error { return nil }, nil),
		WithSessionEnder(ender))
	if _, err := rt.OnSessionEnd(context.Background(), "ses_9", HandoffRequest{Target: HandoffTarget{Runtime: "pi"}}); err == nil {
		t.Fatal("expected end error")
	}
	if len(fc.transitions) != 0 {
		t.Fatalf("transitions = %v, want none after end failure", fc.transitions)
	}
}

func TestProjectHandlerNilHandoffRuntimeIsNoop(t *testing.T) {
	h := &ProjectHandler{}
	h.onTaskHandoffComplete(context.Background(), "task_1") // must not panic
}
