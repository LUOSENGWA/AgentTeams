package innetwork

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestConfigFromEnvParsesAndValidateDefaults(t *testing.T) {
	cfg, err := ConfigFromEnv(envOf(map[string]string{
		"INNETWORK_HOMESERVER_URL": "http://hs:6167",
		"INNETWORK_ACCESS_TOKEN":   "tok",
		"INNETWORK_SELF_USER_ID":   "@bot:hs",
		"INNETWORK_ROOMS":          "!a:hs, !b:hs",
		"INNETWORK_POLL_INTERVAL":  "500ms",
		"INNETWORK_SYNC_TIMEOUT":   "10",
	}))
	if err != nil {
		t.Fatalf("ConfigFromEnv: %v", err)
	}
	if len(cfg.Rooms) != 2 || cfg.Rooms[0] != "!a:hs" || cfg.Rooms[1] != "!b:hs" {
		t.Fatalf("Rooms = %v", cfg.Rooms)
	}
	if cfg.PollInterval != 500*time.Millisecond || cfg.SyncTimeout != 10*time.Second {
		t.Fatalf("durations = %s/%s", cfg.PollInterval, cfg.SyncTimeout)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if cfg.RetryBackoff != time.Second || cfg.MaxRetryBackoff != 30*time.Second {
		t.Fatalf("backoff defaults = %s/%s", cfg.RetryBackoff, cfg.MaxRetryBackoff)
	}
}

func TestConfigValidateRejectsMissingRequired(t *testing.T) {
	base := Config{HomeserverURL: "http://hs", AccessToken: "tok", SelfUserID: "@bot:hs", Rooms: []string{"!a:hs"}}
	for _, mutate := range []func(*Config){
		func(c *Config) { c.HomeserverURL = "" },
		func(c *Config) { c.AccessToken = "" },
		func(c *Config) { c.SelfUserID = "" },
		func(c *Config) { c.Rooms = nil },
		func(c *Config) { c.RetryBackoff = 10 * time.Second; c.MaxRetryBackoff = time.Second },
	} {
		c := base
		mutate(&c)
		if err := c.Validate(); err == nil {
			t.Fatalf("Validate(%+v) = nil, want error", c)
		}
	}
}

func TestConfigFromEnvRejectsBadDuration(t *testing.T) {
	if _, err := ConfigFromEnv(envOf(map[string]string{"INNETWORK_POLL_INTERVAL": "soon"})); err == nil {
		t.Fatal("expected error for bad duration")
	}
}

func TestJournalHandlerWritesJSONLine(t *testing.T) {
	var buf bytes.Buffer
	h := JournalHandler(&buf)
	if err := h(context.Background(), Turn{EventID: "$1", RoomID: "!r:hs", Sender: "@lead:hs", Body: "hi @bot"}); err != nil {
		t.Fatalf("handler: %v", err)
	}
	var rec map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &rec); err != nil {
		t.Fatalf("journal line not JSON: %v (%q)", err, buf.String())
	}
	if rec["event_id"] != "$1" || rec["room_id"] != "!r:hs" || rec["body"] != "hi @bot" {
		t.Fatalf("journal record = %v", rec)
	}
}

func TestRunHostRetriesThenDispatchesAndStopsOnCancel(t *testing.T) {
	// First two /sync calls fail (HTTP 503); the third returns a
	// mention. RunHost must retry with backoff instead of exiting,
	// journal the turn, and return nil on cancellation.
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		if calls <= 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"next_batch":"s1","rooms":{"join":{"!task:hs":{"timeline":{"events":[
			{"type":"m.room.message","event_id":"$h1","sender":"@lead:hs",
			 "content":{"msgtype":"m.text","body":"go @bot","m.mentions":{"user_ids":["@bot:hs"]}}}
		]}}}}}`))
	}))
	t.Cleanup(srv.Close)

	var buf bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := Config{
		HomeserverURL: srv.URL, AccessToken: "tok", SelfUserID: "@bot:hs",
		Rooms: []string{"!task:hs"}, PollInterval: 10 * time.Millisecond,
		SyncTimeout: 100 * time.Millisecond, RetryBackoff: 10 * time.Millisecond,
		MaxRetryBackoff: 20 * time.Millisecond,
	}
	done := make(chan error, 1)
	go func() { done <- RunHost(ctx, cfg, JournalHandler(&buf)) }()
	// Wait for the turn to be journaled, then cancel.
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(buf.String(), "$h1") {
		if time.Now().After(deadline) {
			t.Fatalf("turn not journaled within deadline; buf=%q calls=%d", buf.String(), calls)
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RunHost = %v, want nil on cancel", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("RunHost did not return after cancel")
	}
	if calls < 3 {
		t.Fatalf("calls = %d, want >= 3 (two failures then success)", calls)
	}
}

func TestRunHostRejectsBadProfile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profile.json")
	if err := os.WriteFile(path, []byte(`{"harness":{"deploymentModes":["external-managed"]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		HomeserverURL: "http://hs", AccessToken: "tok", SelfUserID: "@bot:hs",
		Rooms: []string{"!a:hs"}, ProfilePath: path,
	}
	if err := RunHost(context.Background(), cfg, nil); err == nil {
		t.Fatal("expected profile validation error")
	}
}

func TestRunHostAcceptsGoodProfileAndMissingJournalFile(t *testing.T) {
	// Profile passes; homeserver unreachable -> RunHost retries until
	// cancelled rather than failing startup. Cancel promptly.
	path := filepath.Join(t.TempDir(), "profile.json")
	good := `{"harness":{"deploymentModes":["in-network"]},
		"capabilities":{"matrix":{"state":"verified","conditions":["outbound task-room consumption"]}}}`
	if err := os.WriteFile(path, []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	cfg := Config{
		HomeserverURL: "http://127.0.0.1:1", AccessToken: "tok", SelfUserID: "@bot:hs",
		Rooms: []string{"!a:hs"}, PollInterval: 10 * time.Millisecond,
		RetryBackoff: 10 * time.Millisecond, MaxRetryBackoff: 20 * time.Millisecond,
		ProfilePath: path,
	}
	if err := RunHost(ctx, cfg, JournalHandler(&bytes.Buffer{})); err != nil {
		t.Fatalf("RunHost = %v, want nil on timeout cancel", err)
	}
}
