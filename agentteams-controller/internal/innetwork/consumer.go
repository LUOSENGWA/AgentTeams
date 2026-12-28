// Package innetwork implements the host-side consumption half of the
// in-network (same-network managed) external-agent deployment mode
// (ATHP Phase 2/3, T-06).
//
// Phase 1 (external-managed join) already gives an external agent a
// Matrix identity and a bt-… binding token; the agent then polls the
// task API itself. For in-network agents the same identity is used, but
// the host service also consumes task-room messages: it polls its own
// Matrix room timelines outbound (no controller inbound call is
// required), selects only messages addressed to this agent, and
// dispatches each selected message to a local turn handler.
//
// The package is deliberately transport-agnostic: TimelineSource is an
// interface, so tests drive it with fakes and a real host can adapt
// Matrix /sync (or any equivalent outbound fetch) without changing the
// selection, de-duplication, or dispatch semantics here.
package innetwork

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Event is one room-timeline message as seen by the host.
type Event struct {
	// ID is the Matrix event id; it is the de-duplication key.
	ID string
	// RoomID is the room the event was seen in.
	RoomID string
	// Sender is the Matrix user ID of the sender.
	Sender string
	// Body is the plain-text message body.
	Body string
	// MentionedUserIDs carries structured mentions when the transport
	// provides them (e.g. Matrix m.mentions); Body text is also scanned
	// for "@localpart" / full MXID mentions as a fallback.
	MentionedUserIDs []string
}

// Turn is a message selected for a local turn.
type Turn struct {
	EventID string
	RoomID  string
	Sender  string
	Body    string
}

// TurnHandler starts a local turn for a selected message. It must be
// idempotent on Turn.EventID: the consumer marks an event seen only
// after the handler succeeds, so a failed dispatch is retried on the
// next poll and a successful dispatch is never repeated by this
// process. A handler error aborts the current poll cycle and is
// returned to the caller.
type TurnHandler func(ctx context.Context, turn Turn) error

// TimelineSource fetches room timeline events outbound. The token is an
// opaque resume cursor owned by the source; the consumer passes back
// the token returned by the previous call.
type TimelineSource interface {
	Fetch(ctx context.Context, since string) (events []Event, next string, err error)
}

// Consumer polls a TimelineSource and dispatches addressed messages.
type Consumer struct {
	SelfUserID string
	// Rooms is the set of subscribed room IDs (e.g. the task rooms from
	// the join exchange response). Events from other rooms are ignored.
	Rooms map[string]bool
	// Handler is invoked for each selected event.
	Handler TurnHandler
	// PollInterval is the delay between fetch cycles (default 1s).
	PollInterval time.Duration

	seen map[string]bool
}

// NewConsumer builds a consumer. Rooms may be nil (nothing is
// selected); Handler must be non-nil for Run.
func NewConsumer(selfUserID string, rooms []string, handler TurnHandler) *Consumer {
	set := make(map[string]bool, len(rooms))
	for _, r := range rooms {
		if r != "" {
			set[r] = true
		}
	}
	return &Consumer{SelfUserID: selfUserID, Rooms: set, Handler: handler, PollInterval: time.Second, seen: map[string]bool{}}
}

// ShouldConsume reports whether ev is addressed to this host's agent:
// in a subscribed room, not sent by the agent itself, and mentioning
// the agent (structured mention or "@localpart" / full-MXID text).
func (c *Consumer) ShouldConsume(ev Event) bool {
	if ev.ID == "" || ev.RoomID == "" || !c.Rooms[ev.RoomID] {
		return false
	}
	if ev.Sender == c.SelfUserID {
		return false
	}
	if c.seen[ev.ID] {
		return false
	}
	for _, m := range ev.MentionedUserIDs {
		if m == c.SelfUserID {
			return true
		}
	}
	local := strings.TrimPrefix(c.SelfUserID, "@")
	if idx := strings.Index(local, ":"); idx >= 0 {
		local = local[:idx]
	}
	return strings.Contains(ev.Body, "@"+local) || strings.Contains(ev.Body, c.SelfUserID)
}

// PollOnce performs one fetch cycle and dispatches newly selected
// events in order. The resume token is returned so the caller can keep
// polling; a source error or handler error is returned and no event
// dispatched in that cycle is marked seen unless its handler succeeded.
func (c *Consumer) PollOnce(ctx context.Context, src TimelineSource, since string) (string, error) {
	if c.Handler == nil {
		return since, fmt.Errorf("innetwork: nil TurnHandler")
	}
	if c.seen == nil {
		c.seen = map[string]bool{}
	}
	events, next, err := src.Fetch(ctx, since)
	if err != nil {
		return since, fmt.Errorf("innetwork: fetch timeline: %w", err)
	}
	for _, ev := range events {
		if !c.ShouldConsume(ev) {
			continue
		}
		if err := c.Handler(ctx, Turn{EventID: ev.ID, RoomID: ev.RoomID, Sender: ev.Sender, Body: ev.Body}); err != nil {
			return next, fmt.Errorf("innetwork: dispatch event %s: %w", ev.ID, err)
		}
		c.seen[ev.ID] = true
	}
	return next, nil
}

// Run polls until ctx is done. A fetch/dispatch error ends the run and
// is returned; the caller decides whether to restart.
func (c *Consumer) Run(ctx context.Context, src TimelineSource) error {
	if c.PollInterval <= 0 {
		c.PollInterval = time.Second
	}
	since := ""
	for {
		var err error
		since, err = c.PollOnce(ctx, src, since)
		if err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(c.PollInterval):
		}
	}
}
