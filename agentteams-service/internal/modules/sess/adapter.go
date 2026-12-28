package sess

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Runtime adapters map native runtime records onto the canonical v1 ingest
// subset. They are pure translators: they never read a native store, never
// decide authorization, and never invent seq/recorded_at/redaction (the
// service owns those). Native per-runtime stores stay untouched; an adapter
// only carries a reference (NativeRef) back to the native record.
//
// M1 scope: the mapping functions below cover the record shapes QwenPaw and
// DeepSeek Harness (DSH) adapters report (one native record per canonical
// event). Parsing a runtime's on-disk history format into a NativeRecord
// stays with the runtime adapter; this package does not guess at those
// formats.

// Runtime identifiers accepted by the adapters. Anything else is rejected
// instead of being silently relabelled.
const (
	RuntimeQwenPaw = "qwenpaw"
	RuntimeDSH     = "dsh"
)

// NativeRecord is one runtime-reported record, already parsed by the
// runtime adapter into neutral fields. Content is the canonical content
// array (json.RawMessage), not a runtime-specific encoding.
type NativeRecord struct {
	NativeRef    string
	Kind         string
	Role         string
	ActorType    string
	ActorID      string
	Content      json.RawMessage
	OccurredAt   string
	Turn         *Turn
	Step         *Step
	Tool         *Tool
	Refs         *Refs
	Tokens       *int
	Visibility   *Visibility
	ContentRef   *BlobRef
	ContentSHA   string
	ReplacementOf string
}

// Adapter translates one runtime's NativeRecords into IngestEvents and
// builds the execution Fence the runtime carries.
type Adapter struct {
	Runtime string
}

func NewAdapter(runtime string) (Adapter, error) {
	switch runtime {
	case RuntimeQwenPaw, RuntimeDSH:
		return Adapter{Runtime: runtime}, nil
	default:
		return Adapter{}, fmt.Errorf("%w: unknown runtime %q", ErrInvalidEvent, runtime)
	}
}

// Fence builds the execution fence for a runtime instance. Generation is
// opaque to the adapter: it forwards the runtime-reported value unchanged.
func (a Adapter) Fence(instanceID, processID string, generation *int64) Fence {
	return Fence{Runtime: a.Runtime, InstanceID: instanceID, ProcessID: processID, Generation: generation}
}

// Map converts one native record into a canonical ingest event. It stamps
// Origin from the fence (the runtime reports its own identity; the service
// re-checks it), preserves NativeRef, and rejects empty kinds/actor types
// before the service validation layer sees them.
func (a Adapter) Map(rec NativeRecord, fence Fence) (IngestEvent, error) {
	if a.Runtime == "" {
		return IngestEvent{}, fmt.Errorf("%w: adapter runtime is not set", ErrInvalidEvent)
	}
	if fence.Runtime != "" && fence.Runtime != a.Runtime {
		return IngestEvent{}, fmt.Errorf("%w: fence runtime %q does not match adapter %q", ErrInvalidEvent, fence.Runtime, a.Runtime)
	}
	if strings.TrimSpace(rec.Kind) == "" {
		return IngestEvent{}, fmt.Errorf("%w: native record kind is required", ErrInvalidEvent)
	}
	if strings.TrimSpace(rec.ActorType) == "" {
		return IngestEvent{}, fmt.Errorf("%w: native record actor.type is required", ErrInvalidEvent)
	}
	ev := IngestEvent{
		SchemaVersion: SchemaVersion,
		Kind:          rec.Kind,
		Role:          rec.Role,
		Actor:         Actor{Type: rec.ActorType, ID: rec.ActorID},
		Origin: Origin{
			Runtime:    a.Runtime,
			InstanceID: fence.InstanceID,
			ProcessID:  fence.ProcessID,
			Generation: fence.Generation,
		},
		Turn: rec.Turn, Step: rec.Step, Tool: rec.Tool, Refs: rec.Refs,
		Tokens: rec.Tokens, Visibility: rec.Visibility, ContentRef: rec.ContentRef,
		ContentSHA256: rec.ContentSHA, NativeRef: rec.NativeRef,
		OccurredAt: rec.OccurredAt, ReplacementOf: rec.ReplacementOf,
	}
	if len(rec.Content) > 0 {
		ev.Content = rec.Content
	}
	return ev, nil
}

// MapQwenPaw / MapDSH are the named entry points for the two M1 adapters.
func MapQwenPaw(rec NativeRecord, fence Fence) (IngestEvent, error) {
	a, err := NewAdapter(RuntimeQwenPaw)
	if err != nil {
		return IngestEvent{}, err
	}
	return a.Map(rec, fence)
}

func MapDSH(rec NativeRecord, fence Fence) (IngestEvent, error) {
	a, err := NewAdapter(RuntimeDSH)
	if err != nil {
		return IngestEvent{}, err
	}
	return a.Map(rec, fence)
}
