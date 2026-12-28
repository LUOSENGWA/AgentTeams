package innetwork

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// recordingSenderServer captures Matrix send requests and replies with
// the given status code.
type recordingSenderServer struct {
	mu     sync.Mutex
	status int
	paths  []string
	bodies []map[string]string
	auths  []string
}

func (s *recordingSenderServer) handler(w http.ResponseWriter, r *http.Request) {
	var body map[string]string
	_ = json.NewDecoder(r.Body).Decode(&body)
	s.mu.Lock()
	s.paths = append(s.paths, r.URL.Path)
	s.bodies = append(s.bodies, body)
	s.auths = append(s.auths, r.Header.Get("Authorization"))
	s.mu.Unlock()
	if s.status == 0 {
		s.status = http.StatusOK
	}
	w.WriteHeader(s.status)
	_, _ = w.Write([]byte(`{"event_id":"$sent:hs"}`))
}

func (s *recordingSenderServer) sends() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.paths)
}

type fakeExecutor struct {
	reply string
	err   error
	calls int
}

func (f *fakeExecutor) RunTurn(_ context.Context, _ Turn) (string, error) {
	f.calls++
	if f.err != nil {
		return "", f.err
	}
	return f.reply, nil
}

func TestLoopHandlerPostsReplyWithOwnToken(t *testing.T) {
	rec := &recordingSenderServer{}
	srv := httptest.NewServer(http.HandlerFunc(rec.handler))
	defer srv.Close()
	exec := &fakeExecutor{reply: "done: implemented"}
	h := LoopHandler(exec, NewMatrixSender(srv.URL, "agent-token", nil))
	if err := h(context.Background(), Turn{EventID: "$1:hs", RoomID: "!room:hs", Sender: "@lead:hs", Body: "do it"}); err != nil {
		t.Fatalf("handler: %v", err)
	}
	if exec.calls != 1 || rec.sends() != 1 {
		t.Fatalf("calls=%d sends=%d", exec.calls, rec.sends())
	}
	if got, want := rec.paths[0], "/_matrix/client/v3/rooms/!room:hs/send/m.room.message/innetwork-1"; got != want {
		t.Fatalf("path = %s, want %s", got, want)
	}
	if rec.bodies[0]["body"] != "done: implemented" || rec.bodies[0]["msgtype"] != "m.text" {
		t.Fatalf("body = %v", rec.bodies[0])
	}
	if rec.auths[0] != "Bearer agent-token" {
		t.Fatalf("auth = %q, want agent's own token", rec.auths[0])
	}
}

func TestLoopHandlerExecutorErrorSendsNothing(t *testing.T) {
	rec := &recordingSenderServer{}
	srv := httptest.NewServer(http.HandlerFunc(rec.handler))
	defer srv.Close()
	exec := &fakeExecutor{err: errors.New("llm unavailable")}
	h := LoopHandler(exec, NewMatrixSender(srv.URL, "agent-token", nil))
	err := h(context.Background(), Turn{EventID: "$1:hs", RoomID: "!room:hs", Body: "x"})
	if err == nil || !strings.Contains(err.Error(), "llm unavailable") {
		t.Fatalf("err = %v, want executor error", err)
	}
	if rec.sends() != 0 {
		t.Fatalf("sends = %d, want 0", rec.sends())
	}
}

func TestLoopHandlerEmptyReplyConsumesWithoutSend(t *testing.T) {
	rec := &recordingSenderServer{}
	srv := httptest.NewServer(http.HandlerFunc(rec.handler))
	defer srv.Close()
	h := LoopHandler(&fakeExecutor{reply: "  "}, NewMatrixSender(srv.URL, "agent-token", nil))
	if err := h(context.Background(), Turn{EventID: "$1:hs", RoomID: "!room:hs", Body: "x"}); err != nil {
		t.Fatalf("handler: %v", err)
	}
	if rec.sends() != 0 {
		t.Fatalf("sends = %d, want 0", rec.sends())
	}
}

func TestLoopHandlerSendFailureIsError(t *testing.T) {
	rec := &recordingSenderServer{status: http.StatusInternalServerError}
	srv := httptest.NewServer(http.HandlerFunc(rec.handler))
	defer srv.Close()
	h := LoopHandler(&fakeExecutor{reply: "answer"}, NewMatrixSender(srv.URL, "agent-token", nil))
	err := h(context.Background(), Turn{EventID: "$1:hs", RoomID: "!room:hs", Body: "x"})
	if err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("err = %v, want HTTP 500 send error", err)
	}
}

func TestLoopHandlerNilGuards(t *testing.T) {
	if err := LoopHandler(nil, NewMatrixSender("http://hs", "tok", nil))(context.Background(), Turn{}); err == nil {
		t.Fatal("nil executor: want error")
	}
	if err := LoopHandler(&fakeExecutor{}, nil)(context.Background(), Turn{}); err == nil {
		t.Fatal("nil sender: want error")
	}
}

// staticSource returns the same events on every fetch.
type staticSource struct {
	events []Event
}

func (s staticSource) Fetch(_ context.Context, since string) ([]Event, string, error) {
	return s.events, since + "1", nil
}

func TestConsumerLoopEndToEndReplyOnce(t *testing.T) {
	rec := &recordingSenderServer{}
	srv := httptest.NewServer(http.HandlerFunc(rec.handler))
	defer srv.Close()
	exec := &fakeExecutor{reply: "ack"}
	consumer := NewConsumer("@bot:hs", []string{"!room:hs"}, LoopHandler(exec, NewMatrixSender(srv.URL, "agent-token", nil)))
	src := staticSource{events: []Event{
		{ID: "$1:hs", RoomID: "!room:hs", Sender: "@lead:hs", Body: "@bot do it"},
	}}
	if _, err := consumer.PollOnce(context.Background(), src, ""); err != nil {
		t.Fatalf("PollOnce: %v", err)
	}
	// Re-polling the same event must not re-dispatch (seen-set).
	if _, err := consumer.PollOnce(context.Background(), src, "1"); err != nil {
		t.Fatalf("PollOnce 2: %v", err)
	}
	if exec.calls != 1 || rec.sends() != 1 {
		t.Fatalf("calls=%d sends=%d, want exactly one dispatch+reply", exec.calls, rec.sends())
	}
}

func TestCommandExecutorRunsTurnJSONAndReadsStdout(t *testing.T) {
	// A shell command that echoes the stdin body back as the reply.
	executor := CommandExecutor{Command: []string{"sh", "-c", "cat | python3 -c 'import sys,json; d=json.load(sys.stdin); print(\"reply to \" + d[\"body\"])'"}}
	reply, err := executor.RunTurn(context.Background(), Turn{EventID: "$1:hs", RoomID: "!room:hs", Sender: "@lead:hs", Body: "hello"})
	if err != nil {
		t.Fatalf("RunTurn: %v", err)
	}
	if reply != "reply to hello" {
		t.Fatalf("reply = %q", reply)
	}
}

func TestCommandExecutorFailureIncludesStderr(t *testing.T) {
	executor := CommandExecutor{Command: []string{"sh", "-c", "echo boom >&2; exit 3"}}
	if _, err := executor.RunTurn(context.Background(), Turn{EventID: "$1:hs", Body: "x"}); err == nil ||
		!strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v, want failure mentioning stderr", err)
	}
}

func TestCommandExecutorTimeout(t *testing.T) {
	executor := CommandExecutor{Command: []string{"sh", "-c", "sleep 5"}, Timeout: 50 * time.Millisecond}
	start := time.Now()
	if _, err := executor.RunTurn(context.Background(), Turn{EventID: "$1:hs", Body: "x"}); err == nil {
		t.Fatal("want timeout error")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("executor did not respect timeout: %s", time.Since(start))
	}
}

func TestCommandExecutorEmptyCommand(t *testing.T) {
	if _, err := (CommandExecutor{}).RunTurn(context.Background(), Turn{}); err == nil {
		t.Fatal("empty command: want error")
	}
}

func TestHandlerFromConfig(t *testing.T) {
	h, err := HandlerFromConfig(Config{HomeserverURL: "http://hs", AccessToken: "tok", Rooms: []string{"!r:hs"}})
	if err != nil || h != nil {
		t.Fatalf("no executor: handler=%v err=%v, want nil,nil", h, err)
	}
	h, err = HandlerFromConfig(Config{
		HomeserverURL: "http://hs", AccessToken: "tok", Rooms: []string{"!r:hs"},
		ExecutorCmd: "python3 agent.py", ExecutorTimeout: time.Minute,
	})
	if err != nil || h == nil {
		t.Fatalf("with executor: handler=%v err=%v", h, err)
	}
	// Whitespace-only command falls back to journal default.
	h, err = HandlerFromConfig(Config{ExecutorCmd: "  "})
	if err != nil || h != nil {
		t.Fatalf("blank executor: handler=%v err=%v, want nil,nil", h, err)
	}
}

func TestParseExecutorCmdAndSplit(t *testing.T) {
	e, err := ParseExecutorCmd("python3  agent.py", 0)
	if err != nil || len(e.Command) != 2 || e.Command[0] != "python3" {
		t.Fatalf("ParseExecutorCmd = %+v, %v", e, err)
	}
	if _, err := ParseExecutorCmd("   ", 0); err == nil {
		t.Fatal("blank: want error")
	}
}
