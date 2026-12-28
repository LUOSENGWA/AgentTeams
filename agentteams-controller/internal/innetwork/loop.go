package innetwork

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// Phase 4 (T-06): the host agent loop. Phase 3 assembled the host
// process (RunHost) but left the turn handler as an injection point:
// the default JournalHandler only recorded selected turns. This file is
// the loop itself: for each selected turn, run the host's local agent
// and post its reply back to the task room, outbound, as the agent's
// own identity (never a controller/admin token).
//
// The loop is deliberately split from the agent brain. TurnExecutor is
// the host-specific half (an LLM loop, a CLI agent, ...); LoopHandler
// owns the dispatch contract: execute, then reply, and surface any
// failure so Consumer retries the event instead of marking it seen.
// A send failure after a successful execution re-runs the executor on
// retry; executors must therefore be safe to re-run for the same
// Turn.EventID (the Consumer's seen-set only suppresses dispatches
// whose handler returned nil).

// TurnExecutor runs the local agent for one selected turn and returns
// the reply text to post to the task room. An empty reply means the
// turn is consumed without a room message (e.g. the agent decided no
// reply is needed). A non-nil error aborts dispatch and is retried by
// the Consumer on the next poll cycle.
type TurnExecutor interface {
	RunTurn(ctx context.Context, turn Turn) (string, error)
}

// MatrixSender posts messages to task rooms outbound with the agent's
// own access token (PUT /_matrix/client/v3/rooms/{room}/send/...),
// mirroring MatrixTimelineSource. It never uses a controller/admin
// token.
type MatrixSender struct {
	BaseURL string
	// AccessToken is the agent's own Matrix access token.
	AccessToken string
	// Client is the HTTP client; nil means a default client.
	Client *http.Client
	// counter generates unique transaction IDs for send requests.
	counter uint64
}

func NewMatrixSender(baseURL, accessToken string, client *http.Client) *MatrixSender {
	return &MatrixSender{BaseURL: baseURL, AccessToken: accessToken, Client: client}
}

// SendMessage posts body as an m.text message to roomID.
func (s *MatrixSender) SendMessage(ctx context.Context, roomID, body string) error {
	if strings.TrimSpace(s.BaseURL) == "" {
		return fmt.Errorf("innetwork: matrix sender: empty homeserver base URL")
	}
	if s.AccessToken == "" {
		return fmt.Errorf("innetwork: matrix sender: empty access token")
	}
	if roomID == "" {
		return fmt.Errorf("innetwork: matrix sender: empty room ID")
	}
	s.counter++
	txnID := fmt.Sprintf("innetwork-%d", s.counter)
	endpoint := strings.TrimRight(strings.TrimSpace(s.BaseURL), "/") +
		"/_matrix/client/v3/rooms/" + url.PathEscape(roomID) +
		"/send/m.room.message/" + url.PathEscape(txnID)
	payload, err := json.Marshal(map[string]string{"msgtype": "m.text", "body": body})
	if err != nil {
		return fmt.Errorf("innetwork: matrix sender: encode message: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("innetwork: matrix sender: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+s.AccessToken)
	req.Header.Set("Content-Type", "application/json")
	client := s.Client
	if client == nil {
		client = &http.Client{}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("innetwork: matrix sender: send to %s: %w", roomID, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		preview, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("innetwork: matrix sender: send to %s: HTTP %d: %s", roomID, resp.StatusCode, strings.TrimSpace(string(preview)))
	}
	return nil
}

// LoopHandler returns a TurnHandler that runs executor for the turn
// and posts the returned reply to turn.RoomID via sender. An empty
// reply consumes the turn without sending. Executor or send errors
// are returned so the Consumer retries the event.
func LoopHandler(executor TurnExecutor, sender *MatrixSender) TurnHandler {
	return func(ctx context.Context, turn Turn) error {
		if executor == nil {
			return fmt.Errorf("innetwork: loop handler: nil executor")
		}
		if sender == nil {
			return fmt.Errorf("innetwork: loop handler: nil sender")
		}
		reply, err := executor.RunTurn(ctx, turn)
		if err != nil {
			return fmt.Errorf("innetwork: loop handler: execute turn %s: %w", turn.EventID, err)
		}
		if strings.TrimSpace(reply) == "" {
			return nil
		}
		if err := sender.SendMessage(ctx, turn.RoomID, reply); err != nil {
			return fmt.Errorf("innetwork: loop handler: reply to turn %s: %w", turn.EventID, err)
		}
		return nil
	}
}

// CommandExecutor is a TurnExecutor that delegates each turn to a host
// command (e.g. a local agent CLI): the turn is written as one JSON
// object on the command's stdin, and the command's stdout (trimmed)
// is the reply. The command's stderr is captured and included in the
// error on a non-zero exit. This is the generic pluggable brain for
// hosts without an in-process agent loop; hosts with one inject
// their own TurnExecutor instead.
type CommandExecutor struct {
	// Command is the command line, split on whitespace (no shell).
	// e.g. []string{"python3", "/opt/agent/agent.py"}.
	Command []string
	// Timeout bounds one execution; <= 0 means no extra bound beyond ctx.
	Timeout time.Duration
}

// turnRequest is the JSON object written to the executor command's stdin.
type turnRequest struct {
	EventID string `json:"event_id"`
	RoomID  string `json:"room_id"`
	Sender  string `json:"sender"`
	Body    string `json:"body"`
}

func (e CommandExecutor) RunTurn(ctx context.Context, turn Turn) (string, error) {
	if len(e.Command) == 0 || strings.TrimSpace(e.Command[0]) == "" {
		return "", fmt.Errorf("innetwork: command executor: empty command")
	}
	runCtx := ctx
	if e.Timeout > 0 {
		var cancel context.CancelFunc
		runCtx, cancel = context.WithTimeout(ctx, e.Timeout)
		defer cancel()
	}
	payload, err := json.Marshal(turnRequest{turn.EventID, turn.RoomID, turn.Sender, turn.Body})
	if err != nil {
		return "", fmt.Errorf("innetwork: command executor: encode turn: %w", err)
	}
	cmd := exec.CommandContext(runCtx, e.Command[0], e.Command[1:]...)
	// Kill the whole process group on timeout/cancel: a shell wrapper's
	// children (e.g. `sleep`) would otherwise keep the stdout/stderr
	// pipes open and block cmd.Run past the deadline.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.Stdin = bytes.NewReader(payload)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return "", fmt.Errorf("innetwork: command executor: %w", ctx.Err())
		}
		detail := strings.TrimSpace(stderr.String())
		if detail != "" {
			return "", fmt.Errorf("innetwork: command executor %v: %w (stderr: %s)", e.Command, err, detail)
		}
		return "", fmt.Errorf("innetwork: command executor %v: %w", e.Command, err)
	}
	return strings.TrimSpace(stdout.String()), nil
}

// Ensure CommandExecutor satisfies TurnExecutor at compile time.
var _ TurnExecutor = CommandExecutor{}

// SplitCommand splits a command line on whitespace for CommandExecutor.
func SplitCommand(s string) []string {
	return strings.Fields(s)
}

// ParseExecutorCmd splits a command string and applies a default timeout.
func ParseExecutorCmd(cmd string, timeout time.Duration) (CommandExecutor, error) {
	parts := SplitCommand(cmd)
	if len(parts) == 0 {
		return CommandExecutor{}, fmt.Errorf("innetwork: executor command is empty")
	}
	return CommandExecutor{Command: parts, Timeout: timeout}, nil
}

// HandlerFromConfig selects the turn handler for a host process: when
// cfg.ExecutorCmd is set, the agent loop (LoopHandler over a
// CommandExecutor, replies via MatrixSender with the agent's own
// token); otherwise nil, meaning RunHost uses the journal-only
// default. A zero ExecutorTimeout with a command set defaults to 5m.
func HandlerFromConfig(cfg Config) (TurnHandler, error) {
	if strings.TrimSpace(cfg.ExecutorCmd) == "" {
		return nil, nil
	}
	timeout := cfg.ExecutorTimeout
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	executor, err := ParseExecutorCmd(cfg.ExecutorCmd, timeout)
	if err != nil {
		return nil, fmt.Errorf("innetwork host: executor: %w", err)
	}
	return LoopHandler(executor, NewMatrixSender(cfg.HomeserverURL, cfg.AccessToken, nil)), nil
}
