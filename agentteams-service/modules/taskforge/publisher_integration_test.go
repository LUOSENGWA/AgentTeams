//go:build integration

package taskforge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestHTTPPublisherDispatch(t *testing.T) {
	store, db := tempStore(t)
	ctx := context.Background()
	const project = "01PROJECTHTTPPUBLISH00001"
	seedProject(t, db, project, "active")
	store.Now = func() time.Time { return time.Date(2026, 11, 13, 11, 30, 0, 0, time.UTC) }
	if _, err := store.CreateTask(ctx, CreateTaskInput{ID: "http-1", ProjectUID: project, Title: "H", ActorType: "human", ActorID: "h1"}); err != nil {
		t.Fatalf("create: %v", err)
	}

	received := make(chan map[string]any, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		received <- body
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	dispatcher := &Dispatcher{DB: db, Publisher: &HTTPPublisher{URL: srv.URL}}
	result, err := dispatcher.RunOnce(ctx)
	if err != nil || result.Claimed != 1 || result.Published != 1 {
		t.Fatalf("dispatch = %+v err=%v", result, err)
	}
	select {
	case body := <-received:
		if body["event_type"] != "created" || body["task_id"] != "http-1" {
			t.Fatalf("received = %v", body)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("publisher did not receive event")
	}
	var status string
	if err := db.QueryRow("SELECT status FROM outbox WHERE task_id = 'http-1'").Scan(&status); err != nil {
		t.Fatalf("read status: %v", err)
	}
	if status != "published" {
		t.Fatalf("status = %s", status)
	}
}
