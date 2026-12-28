package sess

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestAdapterRejectsUnknownRuntime(t *testing.T) {
	if _, err := NewAdapter("openclaw"); !errors.Is(err, ErrInvalidEvent) {
		t.Fatalf("err=%v", err)
	}
}

func TestQwenPawAdapterStampsOriginAndNativeRef(t *testing.T) {
	gen := int64(3)
	ev, err := MapQwenPaw(NativeRecord{
		NativeRef: "qwenpaw:chat-1:42", Kind: KindUser, Role: "user",
		ActorType: "human", ActorID: "@admin:local", Content: json.RawMessage(`[]`),
	}, Fence{Runtime: RuntimeQwenPaw, InstanceID: "inst-1", ProcessID: "p1", Generation: &gen})
	if err != nil {
		t.Fatal(err)
	}
	if ev.Origin.Runtime != RuntimeQwenPaw || ev.Origin.InstanceID != "inst-1" || ev.NativeRef != "qwenpaw:chat-1:42" {
		t.Fatalf("event=%+v", ev)
	}
	if ev.SchemaVersion != SchemaVersion || ev.Seq != nil || ev.RecordedAt != "" {
		t.Fatalf("service-owned fields must stay unset: %+v", ev)
	}
}

func TestDSHAdapterFenceMismatchRejected(t *testing.T) {
	_, err := MapDSH(NativeRecord{Kind: KindAssistant, ActorType: "agent"},
		Fence{Runtime: RuntimeQwenPaw})
	if !errors.Is(err, ErrInvalidEvent) {
		t.Fatalf("err=%v", err)
	}
}

func TestAdapterRequiresKindAndActor(t *testing.T) {
	if _, err := MapDSH(NativeRecord{ActorType: "agent"}, Fence{Runtime: RuntimeDSH}); !errors.Is(err, ErrInvalidEvent) {
		t.Fatalf("kind err=%v", err)
	}
	if _, err := MapDSH(NativeRecord{Kind: KindUser}, Fence{Runtime: RuntimeDSH}); !errors.Is(err, ErrInvalidEvent) {
		t.Fatalf("actor err=%v", err)
	}
}
