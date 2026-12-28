package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

type fakeHandoffClient struct {
	transitions []string
	failOn      map[string]error
}

func (f *fakeHandoffClient) CreateHandoff(_ context.Context, sessionID string, body any) (json.RawMessage, error) {
	req, _ := body.(HandoffRequest)
	return json.Marshal(Handoff{HandoffID: "ho_1", SessionID: sessionID, BoundarySeq: req.ToSeq, State: "prepared", Manifest: json.RawMessage(`{"kind":"cross_runtime_resume"}`)})
}

func (f *fakeHandoffClient) GetHandoff(_ context.Context, sessionID, handoffID string) (json.RawMessage, error) {
	return json.Marshal(Handoff{HandoffID: handoffID, SessionID: sessionID, State: "prepared"})
}

func (f *fakeHandoffClient) TransitionHandoff(_ context.Context, sessionID, handoffID string, body any) (json.RawMessage, error) {
	next, _ := body.(map[string]string)["state"]
	f.transitions = append(f.transitions, next)
	if err := f.failOn[next]; err != nil {
		return nil, err
	}
	return json.Marshal(Handoff{HandoffID: handoffID, SessionID: sessionID, State: next})
}

func TestHandoffOrchestratorHappyPath(t *testing.T) {
	fc := &fakeHandoffClient{}
	o := NewHandoffOrchestrator(fc)
	h, err := o.Prepare(context.Background(), "ses_1", HandoffRequest{FromSeq: 1, ToSeq: 2, Target: HandoffTarget{Runtime: "pi"}})
	if err != nil || h.State != "prepared" || h.BoundarySeq != 2 {
		t.Fatalf("prepare = %+v err=%v", h, err)
	}
	if _, err := o.Commit(context.Background(), "ses_1", "ho_1"); err != nil {
		t.Fatal(err)
	}
	if _, err := o.Deliver(context.Background(), "ses_1", "ho_1", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	got, err := o.Acknowledge(context.Background(), "ses_1", "ho_1", func() error { return nil })
	if err != nil || got.State != "acknowledged" {
		t.Fatalf("acknowledge = %+v err=%v", got, err)
	}
	want := []string{"committed", "delivered", "acknowledged"}
	if fmt.Sprint(fc.transitions) != fmt.Sprint(want) {
		t.Fatalf("transitions = %v, want %v", fc.transitions, want)
	}
}

func TestHandoffOrchestratorDeliveryFailureMarksFailed(t *testing.T) {
	fc := &fakeHandoffClient{}
	o := NewHandoffOrchestrator(fc)
	boom := errors.New("target unreachable")
	if _, err := o.Deliver(context.Background(), "ses_1", "ho_1", func() error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want delivery error", err)
	}
	if len(fc.transitions) != 1 || fc.transitions[0] != "failed" {
		t.Fatalf("transitions = %v, want [failed]", fc.transitions)
	}
}

func TestHandoffOrchestratorVerifyFailureMarksFailed(t *testing.T) {
	fc := &fakeHandoffClient{}
	o := NewHandoffOrchestrator(fc)
	boom := errors.New("tail hash mismatch")
	if _, err := o.Acknowledge(context.Background(), "ses_1", "ho_1", func() error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want verify error", err)
	}
	if len(fc.transitions) != 1 || fc.transitions[0] != "failed" {
		t.Fatalf("transitions = %v, want [failed]", fc.transitions)
	}
}

func TestHandoffOrchestratorRejectsEmptyTarget(t *testing.T) {
	o := NewHandoffOrchestrator(&fakeHandoffClient{})
	if _, err := o.Prepare(context.Background(), "ses_1", HandoffRequest{Target: HandoffTarget{}}); err == nil {
		t.Fatal("empty target accepted")
	}
}

func TestSessClientHandoffPaths(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"handoff_id":"ho_1","session_id":"ses_1","state":"prepared"}`))
	}))
	defer srv.Close()
	c := NewSessClient(srv.URL, "internal-token")
	if _, err := c.CreateHandoff(context.Background(), "ses_1", map[string]any{"target": map[string]string{"runtime": "pi"}}); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/internal/v1/sessions/ses_1/handoffs" {
		t.Fatalf("path = %s", gotPath)
	}
	if _, err := c.TransitionHandoff(context.Background(), "ses_1", "ho_1", map[string]string{"state": "committed"}); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/internal/v1/sessions/ses_1/handoffs/ho_1/transition" {
		t.Fatalf("path = %s", gotPath)
	}
}
