package taskforge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHTTPPublisher(t *testing.T) {
	var gotAuth, gotType string
	var gotPayload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		gotAuth = r.Header.Get("Authorization")
		var body struct {
			EventType string          `json:"event_type"`
			Payload   json.RawMessage `json:"payload"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gotType = body.EventType
		_ = json.Unmarshal(body.Payload, &gotPayload)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	publisher := &HTTPPublisher{URL: srv.URL, Token: "secret"}
	err := publisher.Publish(context.Background(), OutboxEvent{
		EventID: "obx-1", Scope: "task", TaskID: "t1", EventType: "submitted",
		Destination: "matrix_room", Payload: json.RawMessage(`{"x":1}`),
	})
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	if gotAuth != "Bearer secret" || gotType != "submitted" || gotPayload["x"] != float64(1) {
		t.Fatalf("received auth=%q type=%q payload=%v", gotAuth, gotType, gotPayload)
	}

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer bad.Close()
	err = (&HTTPPublisher{URL: bad.URL}).Publish(context.Background(), OutboxEvent{EventID: "x"})
	if err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("bad status err = %v", err)
	}
	if err := (&HTTPPublisher{}).Publish(context.Background(), OutboxEvent{}); err == nil {
		t.Fatal("empty URL must fail")
	}
}
