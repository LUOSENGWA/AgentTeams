package innetwork

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func syncServer(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

func TestMatrixTimelineSourceParsesSyncAndPreservesNextBatch(t *testing.T) {
	var gotAuth, gotSince string
	srv := syncServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/_matrix/client/v3/sync" {
			t.Errorf("path = %s, want /_matrix/client/v3/sync", r.URL.Path)
		}
		gotAuth = r.Header.Get("Authorization")
		gotSince = r.URL.Query().Get("since")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"next_batch": "s42",
			"rooms": {"join": {
				"!task:hs": {"timeline": {"events": [
					{"type": "m.room.message", "event_id": "$e1", "sender": "@leader:hs",
					 "content": {"msgtype": "m.text", "body": "please start @bot",
					             "m.mentions": {"user_ids": ["@bot:hs"]}}},
					{"type": "m.room.message", "event_id": "$e2", "sender": "@bot:hs",
					 "content": {"msgtype": "m.text", "body": "ack"}},
					{"type": "m.room.member", "event_id": "$e3", "sender": "@leader:hs", "content": {}},
					{"type": "m.room.message", "event_id": "$e4", "sender": "@leader:hs",
					 "content": {"msgtype": "m.notice", "body": "notice @bot"}}
				]}},
				"!other:hs": {"timeline": {"events": [
					{"type": "m.room.message", "event_id": "$e5", "sender": "@leader:hs",
					 "content": {"msgtype": "m.text", "body": "@bot other room"}}
				]}}
			}}
		}`))
	})
	src := NewMatrixTimelineSource(srv.URL, "agent-token", nil)
	events, next, err := src.Fetch(context.Background(), "s1")
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}
	if gotAuth != "Bearer agent-token" {
		t.Fatalf("Authorization = %q, want Bearer agent-token (agent's own token)", gotAuth)
	}
	if gotSince != "s1" {
		t.Fatalf("since = %q, want s1", gotSince)
	}
	if next != "s42" {
		t.Fatalf("next = %q, want s42", next)
	}
	if len(events) != 3 {
		t.Fatalf("events = %+v, want 3 (message events only, notice/member skipped)", events)
	}
	var first *Event
	for i := range events {
		if events[i].ID == "$e1" {
			first = &events[i]
		}
	}
	if first == nil {
		t.Fatalf("events = %+v, want $e1 present", events)
	}
	if first.RoomID != "!task:hs" || first.Sender != "@leader:hs" {
		t.Fatalf("first event = %+v", *first)
	}
	if len(first.MentionedUserIDs) != 1 || first.MentionedUserIDs[0] != "@bot:hs" {
		t.Fatalf("mentions = %v, want [@bot:hs]", first.MentionedUserIDs)
	}
}

func TestMatrixTimelineSourceErrors(t *testing.T) {
	bad := syncServer(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) })
	src := NewMatrixTimelineSource(bad.URL, "tok", nil)
	if _, _, err := src.Fetch(context.Background(), ""); err == nil {
		t.Fatal("expected error on non-200 sync")
	}
	if _, _, err := NewMatrixTimelineSource("", "tok", nil).Fetch(context.Background(), ""); err == nil {
		t.Fatal("expected error on empty base URL")
	}
	if _, _, err := NewMatrixTimelineSource(bad.URL, "", nil).Fetch(context.Background(), ""); err == nil {
		t.Fatal("expected error on empty access token")
	}
}

func TestMatrixSourceDrivesConsumerTurn(t *testing.T) {
	// End to end: /sync -> MatrixTimelineSource -> Consumer dispatch.
	srv := syncServer(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		enc := json.NewEncoder(w)
		_ = enc.Encode(map[string]any{
			"next_batch": "s9",
			"rooms": map[string]any{"join": map[string]any{
				"!task:hs": map[string]any{"timeline": map[string]any{"events": []map[string]any{
					{"type": "m.room.message", "event_id": "$t1", "sender": "@lead:hs",
						"content": map[string]any{"msgtype": "m.text", "body": "do it @bot"}},
				}}},
			}},
		})
	})
	var got []Turn
	c := NewConsumer("@bot:hs", []string{"!task:hs"}, func(_ context.Context, turn Turn) error {
		got = append(got, turn)
		return nil
	})
	src := NewMatrixTimelineSource(srv.URL, "tok", nil)
	next, err := c.PollOnce(context.Background(), src, "")
	if err != nil {
		t.Fatalf("PollOnce: %v", err)
	}
	if next != "s9" || len(got) != 1 || got[0].EventID != "$t1" || got[0].Body != "do it @bot" {
		t.Fatalf("next=%q got=%+v, want s9 and one $t1 turn", next, got)
	}
}
