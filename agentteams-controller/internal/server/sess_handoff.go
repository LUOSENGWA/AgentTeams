package server

import (
	"context"
	"encoding/json"
	"fmt"
)

// Handoff orchestration over the service's session_handoffs state machine.
// The controller owns the sequence; the service owns the persisted state
// and the resume manifest. The orchestrator never claims a step it did
// not perform: delivery/acknowledgement only advance after the caller's
// delivery/verification callback succeeds, and a failed callback moves
// the handoff to failed instead of leaving it in a half-advanced state.
type HandoffClient interface {
	CreateHandoff(ctx context.Context, sessionID string, body any) (json.RawMessage, error)
	GetHandoff(ctx context.Context, sessionID, handoffID string) (json.RawMessage, error)
	TransitionHandoff(ctx context.Context, sessionID, handoffID string, body any) (json.RawMessage, error)
}

type HandoffTarget struct {
	Runtime    string `json:"runtime"`
	InstanceID string `json:"instance_id,omitempty"`
	ProcessID  string `json:"process_id,omitempty"`
	Generation *int64 `json:"generation,omitempty"`
}

type HandoffRequest struct {
	FromSeq      int64         `json:"from_seq"`
	ToSeq        int64         `json:"to_seq"`
	Target       HandoffTarget `json:"target"`
	PCHandoffRef string        `json:"pc_handoff_ref,omitempty"`
}

// Handoff is the controller-side view of a session_handoffs row. Manifest
// is kept opaque: verification belongs to the receiving runtime.
type Handoff struct {
	HandoffID      string          `json:"handoff_id"`
	SessionID      string          `json:"session_id"`
	BoundarySeq    int64           `json:"boundary_seq"`
	State          string          `json:"state"`
	Manifest       json.RawMessage `json:"manifest"`
	PCHandoffRef   string          `json:"pc_handoff_ref,omitempty"`
	CreatedAt      string          `json:"created_at"`
	CommittedAt    string          `json:"committed_at,omitempty"`
	DeliveredAt    string          `json:"delivered_at,omitempty"`
	AcknowledgedAt string          `json:"acknowledged_at,omitempty"`
}

type HandoffOrchestrator struct {
	client HandoffClient
}

func NewHandoffOrchestrator(client HandoffClient) *HandoffOrchestrator {
	return &HandoffOrchestrator{client: client}
}

// Prepare creates (idempotently) a prepared handoff and returns the stored
// row. A retry on the same (session, boundary, target) returns the
// existing row in whatever state it has reached, unchanged.
func (o *HandoffOrchestrator) Prepare(ctx context.Context, sessionID string, req HandoffRequest) (*Handoff, error) {
	if req.Target.Runtime == "" {
		return nil, fmt.Errorf("handoff target runtime is required")
	}
	raw, err := o.client.CreateHandoff(ctx, sessionID, req)
	if err != nil {
		return nil, err
	}
	return decodeHandoff(raw, sessionID, "")
}

// Commit advances prepared -> committed (the source runtime has sealed
// the boundary; the manifest may now be delivered).
func (o *HandoffOrchestrator) Commit(ctx context.Context, sessionID, handoffID string) (*Handoff, error) {
	return o.transition(ctx, sessionID, handoffID, "committed")
}

// Deliver runs deliver (handing the manifest/tail to the target runtime)
// and only on success advances committed -> delivered. On delivery error
// the handoff is marked failed and the delivery error is returned.
func (o *HandoffOrchestrator) Deliver(ctx context.Context, sessionID, handoffID string, deliver func() error) (*Handoff, error) {
	if err := deliver(); err != nil {
		if _, ferr := o.transition(ctx, sessionID, handoffID, "failed"); ferr != nil {
			return nil, fmt.Errorf("deliver handoff: %w (also failed to mark failed: %v)", err, ferr)
		}
		return nil, fmt.Errorf("deliver handoff: %w", err)
	}
	return o.transition(ctx, sessionID, handoffID, "delivered")
}

// Acknowledge runs verify (the target runtime checks the manifest/tail)
// and only on success advances delivered -> acknowledged. A failed
// verification marks the handoff failed.
func (o *HandoffOrchestrator) Acknowledge(ctx context.Context, sessionID, handoffID string, verify func() error) (*Handoff, error) {
	if verify != nil {
		if err := verify(); err != nil {
			if _, ferr := o.transition(ctx, sessionID, handoffID, "failed"); ferr != nil {
				return nil, fmt.Errorf("verify handoff: %w (also failed to mark failed: %v)", err, ferr)
			}
			return nil, fmt.Errorf("verify handoff: %w", err)
		}
	}
	return o.transition(ctx, sessionID, handoffID, "acknowledged")
}

// Fail marks a non-terminal handoff failed from the caller's decision.
func (o *HandoffOrchestrator) Fail(ctx context.Context, sessionID, handoffID string) (*Handoff, error) {
	return o.transition(ctx, sessionID, handoffID, "failed")
}

func (o *HandoffOrchestrator) transition(ctx context.Context, sessionID, handoffID, next string) (*Handoff, error) {
	raw, err := o.client.TransitionHandoff(ctx, sessionID, handoffID, map[string]string{"state": next})
	if err != nil {
		return nil, err
	}
	return decodeHandoff(raw, sessionID, next)
}

func decodeHandoff(raw json.RawMessage, sessionID, wantState string) (*Handoff, error) {
	var h Handoff
	if err := json.Unmarshal(raw, &h); err != nil {
		return nil, fmt.Errorf("decode handoff response: %w", err)
	}
	if h.HandoffID == "" || h.SessionID != sessionID {
		return nil, fmt.Errorf("handoff response does not echo session %q: %s", sessionID, string(raw))
	}
	if wantState != "" && h.State != wantState {
		return nil, fmt.Errorf("handoff %s state = %q, want %q", h.HandoffID, h.State, wantState)
	}
	return &h, nil
}
