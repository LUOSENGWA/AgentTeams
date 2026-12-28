package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
)

// Runtime caller for the session handoff orchestrator.
//
// HandoffOrchestrator (sess_handoff.go) owns the Prepare/Commit/Deliver/
// Acknowledge sequence against the service's session_handoffs state
// machine; this layer decides *when* a runtime event starts a handoff and
// supplies the delivery/verification callbacks. Two triggers exist:
//
//   - task complete: a durable main-task completion (CompleteTask fresh
//     commit) hands the session to the next runtime.
//   - session end: the source session is ended, then the same sequence
//     hands its manifest to the target runtime.
//
// The runtime is inert until fully configured: a session binding resolver
// (task -> session + boundary request) and deliver/verify callbacks are
// required. With any of them unset the trigger is a no-op, so wiring this
// into the completion path cannot change behavior before the session
// plane has a live binding. Callback failures are reported by the
// orchestrator after marking the handoff failed; Prepare/Commit failures
// leave the handoff in its last durable state (Prepare is idempotent, so
// a retry re-enters safely).
type HandoffRuntime struct {
	orchestrator *HandoffOrchestrator
	// resolve maps a completed task to the session and boundary request
	// to hand off. ok=false means the task has no session binding.
	resolve func(taskID string) (sessionID string, req HandoffRequest, ok bool)
	// deliver hands the committed manifest to the target runtime.
	deliver func(h *Handoff) error
	// verify checks the manifest/tail on the target runtime.
	verify func(h *Handoff) error
	// ender ends a session on the service before handing it off.
	ender SessionEnder
}

// SessionEnder ends a session on the service (SessClient satisfies it).
type SessionEnder interface {
	EndSession(ctx context.Context, sessionID string, body any) (json.RawMessage, error)
}

// HandoffRuntimeOption configures a HandoffRuntime.
type HandoffRuntimeOption func(*HandoffRuntime)

// WithTaskSessionBinding installs the task -> session boundary resolver.
func WithTaskSessionBinding(resolve func(taskID string) (string, HandoffRequest, bool)) HandoffRuntimeOption {
	return func(rt *HandoffRuntime) { rt.resolve = resolve }
}

// WithHandoffCallbacks installs the delivery and verification callbacks
// run between Commit and Acknowledge. Either may be nil; a nil deliver
// disables the trigger entirely.
func WithHandoffCallbacks(deliver, verify func(h *Handoff) error) HandoffRuntimeOption {
	return func(rt *HandoffRuntime) { rt.deliver, rt.verify = deliver, verify }
}

// WithSessionEnder installs the session-end backend used by OnSessionEnd.
func WithSessionEnder(ender SessionEnder) HandoffRuntimeOption {
	return func(rt *HandoffRuntime) { rt.ender = ender }
}

// NewHandoffRuntime builds a runtime caller over client. Passing a
// *SessClient (or any HandoffClient) satisfies the orchestrator.
func NewHandoffRuntime(client HandoffClient, opts ...HandoffRuntimeOption) *HandoffRuntime {
	rt := &HandoffRuntime{orchestrator: NewHandoffOrchestrator(client)}
	for _, opt := range opts {
		opt(rt)
	}
	return rt
}

// Enabled reports whether a trigger can do real work.
func (rt *HandoffRuntime) Enabled() bool {
	return rt != nil && rt.deliver != nil
}

// OnTaskComplete runs the handoff sequence for a durably completed task.
// It is a no-op when the runtime is unconfigured or the task has no
// session binding; a nil return does not imply a handoff was created.
func (rt *HandoffRuntime) OnTaskComplete(ctx context.Context, taskID string) error {
	if !rt.Enabled() || rt.resolve == nil {
		return nil
	}
	sessionID, req, ok := rt.resolve(taskID)
	if !ok || sessionID == "" {
		return nil
	}
	_, err := rt.run(ctx, sessionID, req)
	return err
}

// OnSessionEnd ends the session on the service (when an ender is
// configured) and then runs the handoff sequence. An end failure aborts
// before any handoff is prepared.
func (rt *HandoffRuntime) OnSessionEnd(ctx context.Context, sessionID string, req HandoffRequest) (*Handoff, error) {
	if rt.ender != nil {
		if _, err := rt.ender.EndSession(ctx, sessionID, nil); err != nil {
			return nil, fmt.Errorf("end session %q: %w", sessionID, err)
		}
	}
	if !rt.Enabled() {
		return nil, nil
	}
	return rt.run(ctx, sessionID, req)
}

// run executes Prepare -> Commit -> Deliver -> Acknowledge. The
// deliver/verify callbacks run inside the orchestrator, which marks the
// handoff failed when either returns an error.
func (rt *HandoffRuntime) run(ctx context.Context, sessionID string, req HandoffRequest) (*Handoff, error) {
	h, err := rt.orchestrator.Prepare(ctx, sessionID, req)
	if err != nil {
		return nil, fmt.Errorf("prepare handoff for session %q: %w", sessionID, err)
	}
	if _, err := rt.orchestrator.Commit(ctx, sessionID, h.HandoffID); err != nil {
		return nil, fmt.Errorf("commit handoff %q: %w", h.HandoffID, err)
	}
	if _, err := rt.orchestrator.Deliver(ctx, sessionID, h.HandoffID, func() error {
		return rt.deliver(h)
	}); err != nil {
		return nil, err
	}
	return rt.orchestrator.Acknowledge(ctx, sessionID, h.HandoffID, func() error {
		if rt.verify == nil {
			return nil
		}
		return rt.verify(h)
	})
}

// SetHandoffRuntime installs the session handoff runtime caller. A nil
// runtime disables the task-complete trigger.
func (h *ProjectHandler) SetHandoffRuntime(rt *HandoffRuntime) {
	h.handoffRuntime = rt
}

// onTaskHandoffComplete fires the task-complete trigger after a durable
// main-task completion commit. Failures are logged only: the completion
// is already committed and must not be rolled back by a handoff error.
func (h *ProjectHandler) onTaskHandoffComplete(ctx context.Context, taskID string) {
	if h.handoffRuntime == nil {
		return
	}
	if err := h.handoffRuntime.OnTaskComplete(ctx, taskID); err != nil {
		log.Printf("session handoff after task %s complete: %v", taskID, err)
	}
}
