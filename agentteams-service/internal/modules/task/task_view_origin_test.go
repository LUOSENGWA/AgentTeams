package task

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTaskViewCarriesOriginRoomID(t *testing.T) {
	v := toView(&Task{
		ID:           "task-origin-1",
		ProjectUID:   "proj-origin-1",
		Title:        "origin room test",
		Status:       State("planned"),
		OriginRoomID: "!origin-room:matrix-local.agentteams.io",
	})
	if v.OriginRoomID != "!origin-room:matrix-local.agentteams.io" {
		t.Fatalf("OriginRoomID = %q", v.OriginRoomID)
	}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "origin_room_id") {
		t.Fatalf("task view JSON missing origin_room_id: %s", raw)
	}
}
