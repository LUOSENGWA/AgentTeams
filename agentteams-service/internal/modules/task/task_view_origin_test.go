package task

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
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

func TestStoreGetCarriesOriginRoomID(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const origin = "!origin-room:matrix-local.agentteams.io"
	mock.ExpectQuery(regexp.QuoteMeta("SELECT " + taskColumns + " FROM tasks WHERE id = ?")).
		WithArgs("task-1").
		WillReturnRows(taskRowWithOrigin("planned", 1, origin))

	got, err := NewStore(db).Get(context.Background(), "task-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.OriginRoomID != origin {
		t.Fatalf("Store.Get OriginRoomID = %q, want %q", got.OriginRoomID, origin)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
