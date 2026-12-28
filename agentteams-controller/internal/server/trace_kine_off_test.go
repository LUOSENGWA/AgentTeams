package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	authpkg "github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/auth"
)

// TestTraceReadbackWithoutCRClient exercises the AGENTTEAMS_KINE=off shape:
// ProjectHandler.client and configReader are nil and every read/write goes
// through the service internal face (resource lists + cfg observability
// document). Before the fix, traceWorkers / observability.Read panicked on
// the nil client and the trace endpoints returned 500.
func TestTraceReadbackWithoutCRClient(t *testing.T) {
	var mu sync.Mutex
	var stored map[string]any
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/internal/v1/resources/workers":
			json.NewEncoder(w).Encode(map[string]any{"items": []map[string]any{
				{"metadata": map[string]any{"name": "worker-cr"}, "spec": map[string]any{"workerName": "worker"}},
				{"metadata": map[string]any{"name": "foreign"}, "spec": map[string]any{"workerName": "foreign"}},
			}})
		case "/internal/v1/resources/teams":
			json.NewEncoder(w).Encode(map[string]any{"items": []map[string]any{
				{"metadata": map[string]any{"name": "alpha"}, "spec": map[string]any{"workerMembers": []map[string]any{{"name": "worker-cr"}}}},
				{"metadata": map[string]any{"name": "other"}, "spec": map[string]any{"workerMembers": []map[string]any{{"name": "foreign"}}}},
			}})
		case "/internal/v1/resources/managers":
			json.NewEncoder(w).Encode(map[string]any{"items": []map[string]any{{"metadata": map[string]any{"name": "default"}}}})
		case "/internal/v1/config/observability":
			if r.Method == http.MethodGet {
				mu.Lock()
				defer mu.Unlock()
				if stored == nil {
					http.NotFound(w, r)
					return
				}
				json.NewEncoder(w).Encode(map[string]any{"config": stored, "version": 1})
				return
			}
			if r.Method == http.MethodPut {
				var body map[string]any
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				mu.Lock()
				stored = body["config"].(map[string]any)
				mu.Unlock()
				json.NewEncoder(w).Encode(map[string]any{"version": 1})
				return
			}
			http.Error(w, "method", http.StatusMethodNotAllowed)
		default:
			http.NotFound(w, r)
		}
	}))
	defer svc.Close()

	id := strings.Repeat("a", 32)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		row := map[string]any{"id": id, "name": "worker-turn", "userId": "worker", "sessionId": "session", "tags": []string{"agentteams", "worker-turn", "team:alpha"}, "metadata": map[string]any{"agentteams.team.id": "alpha", "agentteams.worker.name": "worker"}}
		switch {
		case r.URL.Path == "/api/public/traces":
			json.NewEncoder(w).Encode(map[string]any{"data": []any{row}, "meta": map[string]any{"totalPages": 1}})
		case r.URL.Path == "/api/public/traces/"+id:
			json.NewEncoder(w).Encode(row)
		case r.URL.Path == "/api/public/observations":
			json.NewEncoder(w).Encode(map[string]any{"data": []any{}, "meta": map[string]any{"totalPages": 0}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer backend.Close()

	// KINE=off shape: no CR client, no APIReader; only the service reader.
	h := &ProjectHandler{namespace: "default", resourceReader: NewServiceResourceReader(svc.URL, "internal-token")}
	admin := &authpkg.CallerIdentity{Role: authpkg.RoleAdmin}

	getConfig := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.GetObservabilityConfig(rec, withCaller(httptest.NewRequest("GET", "/api/v1/observability/config", nil), admin))
		return rec
	}
	if rec := getConfig(); rec.Code != 200 {
		t.Fatalf("empty GET config: %d %s", rec.Code, rec.Body.String())
	}
	body := `{"backend":"langfuse","enabled":true,"captureContent":true,"mode":"collector","langfuseUrl":"` + backend.URL + `","publicKey":"pk","secretKey":"private-query-secret","collectorEndpoint":"http://collector:4318","collectorHeaders":"Authorization=Bearer%20ingest"}`
	rec := httptest.NewRecorder()
	h.PutObservabilityConfig(rec, withCaller(httptest.NewRequest("PUT", "/api/v1/observability/config", strings.NewReader(body)), admin))
	if rec.Code != 200 || strings.Contains(rec.Body.String(), "private-query-secret") {
		t.Fatalf("PUT config via service: %d %s", rec.Code, rec.Body.String())
	}
	if rec := getConfig(); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"configured":true`) {
		t.Fatalf("GET config after PUT: %d %s", rec.Code, rec.Body.String())
	}

	r := withCaller(httptest.NewRequest("GET", "/api/v1/traces?limit=5", nil), admin)
	rec = httptest.NewRecorder()
	h.ListTraces(rec, r)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"totalItems":1`) {
		t.Fatalf("ListTraces without CR client: %d %s", rec.Code, rec.Body.String())
	}

	r = withCaller(httptest.NewRequest("GET", "/api/v1/traces/"+id, nil), admin)
	r.SetPathValue("traceId", id)
	rec = httptest.NewRecorder()
	h.GetTrace(rec, r)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"backend":"langfuse"`) {
		t.Fatalf("GetTrace without CR client: %d %s", rec.Code, rec.Body.String())
	}
}

// TestTraceWorkersWithoutCRClient checks the scope index alone: worker and
// team membership resolve through the service face when h.client is nil.
func TestTraceWorkersWithoutCRClient(t *testing.T) {
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/internal/v1/resources/workers":
			json.NewEncoder(w).Encode(map[string]any{"items": []map[string]any{
				{"metadata": map[string]any{"name": "worker-cr"}, "spec": map[string]any{"workerName": "worker"}},
				{"metadata": map[string]any{"name": "foreign"}, "spec": map[string]any{"workerName": "foreign"}},
			}})
		case "/internal/v1/resources/teams":
			json.NewEncoder(w).Encode(map[string]any{"items": []map[string]any{
				{"metadata": map[string]any{"name": "alpha"}, "spec": map[string]any{"workerMembers": []map[string]any{{"name": "worker-cr"}}}},
			}})
		case "/internal/v1/resources/managers":
			json.NewEncoder(w).Encode(map[string]any{"items": []map[string]any{{"metadata": map[string]any{"name": "default"}}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer svc.Close()
	h := &ProjectHandler{namespace: "default", resourceReader: NewServiceResourceReader(svc.URL, "internal-token")}
	scope, err := h.traceWorkers(t.Context(), &authpkg.CallerIdentity{Role: authpkg.RoleAdmin})
	if err != nil {
		t.Fatal(err)
	}
	if scope["worker"].RuntimeName != "worker" || !scope["worker"].Teams["alpha"] {
		t.Fatalf("worker scope not resolved from service: %+v", scope)
	}
	if scope["manager"].RuntimeName != "manager" {
		t.Fatalf("manager scope missing: %+v", scope)
	}
}
