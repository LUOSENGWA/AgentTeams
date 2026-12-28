package resourcereader

import (
	"encoding/json"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	v1beta1 "github.com/agentscope-ai/AgentTeams/agentteams-controller/api/v1beta1"
)

func TestTypedGetAndList(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/internal/v1/resources/teams/t1", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"apiVersion":"agentteams.io/v1beta1","kind":"Team","metadata":{"name":"t1"},"spec":{"admin":{"name":"alice"}}}`))
	})
	mux.HandleFunc("/internal/v1/resources/teams", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"items":[{"apiVersion":"agentteams.io/v1beta1","kind":"Team","metadata":{"name":"t1"},"spec":{"admin":{"name":"alice"}}}]}`))
	})
	mux.HandleFunc("/internal/v1/resources/workers/missing", func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	r := New(srv.URL, "tok")
	if !r.Configured() {
		t.Fatal("expected configured")
	}
	var team v1beta1.Team
	found, err := r.GetTeam(context.Background(), "t1", &team)
	if err != nil || !found || team.Name != "t1" || team.Spec.Admin.Name != "alice" {
		t.Fatalf("GetTeam = %+v found=%v err=%v", team, found, err)
	}
	var list v1beta1.TeamList
	if err := r.ListTeams(context.Background(), &list); err != nil || len(list.Items) != 1 {
		t.Fatalf("ListTeams err=%v items=%v", err, list.Items)
	}
	var w v1beta1.Worker
	found, err = r.GetWorker(context.Background(), "missing", &w)
	if err != nil || found {
		t.Fatalf("GetWorker missing found=%v err=%v", found, err)
	}
	if New("", "").Configured() || New("http://x", "").Configured() {
		t.Fatal("empty URL/token must be unconfigured")
	}
}

func TestObservabilityConfigRoundTrip(t *testing.T) {
	var stored json.RawMessage
	mux := http.NewServeMux()
	mux.HandleFunc("/internal/v1/config/observability", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			if stored == nil {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"config": json.RawMessage(stored), "version": 1})
		case http.MethodPut:
			var body map[string]json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			stored = body["config"]
			_ = json.NewEncoder(w).Encode(map[string]any{"version": 1})
		default:
			http.Error(w, "method", http.StatusMethodNotAllowed)
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	r := New(srv.URL, "tok")
	if _, found, err := r.GetObservabilityConfig(context.Background()); err != nil || found {
		t.Fatalf("empty GET: found=%v err=%v", found, err)
	}
	if err := r.PutObservabilityConfig(context.Background(), json.RawMessage(`{"backend":"langfuse","enabled":true}`)); err != nil {
		t.Fatal(err)
	}
	raw, found, err := r.GetObservabilityConfig(context.Background())
	if err != nil || !found || string(raw) != `{"backend":"langfuse","enabled":true}` {
		t.Fatalf("GET after PUT: found=%v raw=%s err=%v", found, raw, err)
	}
	if New("", "").PutObservabilityConfig(context.Background(), json.RawMessage(`{}`)) == nil {
		t.Fatal("unconfigured reader PutObservabilityConfig must fail")
	}
}
