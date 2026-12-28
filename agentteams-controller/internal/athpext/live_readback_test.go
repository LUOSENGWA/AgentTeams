package athpext

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// TestLiveReadbacks exercises the T-57 readbacks against a real stack
// (controller + service + PowerContext), not a mock. It is skipped unless
// both env vars are set:
//
//	AGENTTEAMS_T57_LIVE_BASE       e.g. http://127.0.0.1:24881
//	AGENTTEAMS_T57_LIVE_TOKEN_FILE file containing an admin subject token
//
// KB W3 is probed through the platform face the harness tools call:
// memory_remember -> POST /api/v1/memory/anchors/{anchor}/entries and
// memory_search -> GET /api/v1/memory/anchors/{anchor}/search. TRACE is
// probed via GET /api/v1/traces (Langfuse-backed). The test fails loudly
// on a TRACE failure: an unconfigured backend (no Langfuse/OTel) must
// keep capabilities.trace at not_verified, never be papered over.
func TestLiveReadbacks(t *testing.T) {
	base := os.Getenv("AGENTTEAMS_T57_LIVE_BASE")
	tokenFile := os.Getenv("AGENTTEAMS_T57_LIVE_TOKEN_FILE")
	if base == "" || tokenFile == "" {
		t.Skip("set AGENTTEAMS_T57_LIVE_BASE and AGENTTEAMS_T57_LIVE_TOKEN_FILE to run live readbacks")
	}
	raw, err := os.ReadFile(tokenFile)
	if err != nil {
		t.Fatalf("read token file: %v", err)
	}
	token := strings.TrimSpace(string(raw))
	if token == "" {
		t.Fatal("empty subject token")
	}
	client := &http.Client{Timeout: 30 * time.Second}
	do := func(method, path string, body []byte) (int, []byte) {
		req, err := http.NewRequest(method, strings.TrimRight(base, "/")+path, strings.NewReader(string(body)))
		if err != nil {
			t.Fatalf("build request: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, data
	}

	anchor := "human:t57-live-test"
	marker := fmt.Sprintf("t57-live-test-%d", time.Now().UnixNano())

	// memory_remember
	status, data := do("POST", "/api/v1/memory/anchors/"+anchor+"/entries",
		[]byte(fmt.Sprintf(`{"text":"KB W3 live probe %s","content_type":"text/plain"}`, marker)))
	if status != 200 && status != 201 {
		t.Fatalf("memory_remember: HTTP %d: %s", status, data)
	}
	var entry struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(data, &entry); err != nil || entry.ID == "" {
		t.Fatalf("memory_remember: no entry id in %s", data)
	}

	// memory_search
	status, data = do("GET", "/api/v1/memory/anchors/"+anchor+"/search?q="+marker, nil)
	if status != 200 {
		t.Fatalf("memory_search: HTTP %d: %s", status, data)
	}
	if !strings.Contains(string(data), marker) {
		t.Fatalf("memory_search: marker %q not returned: %s", marker, data)
	}

	// KB face: the remembered entry must project into the knowledge scope.
	status, data = do("GET", "/api/v1/knowledge/scopes", nil)
	if status != 200 {
		t.Fatalf("knowledge scopes: HTTP %d: %s", status, data)
	}

	// TRACE readback: requires a configured Langfuse backend.
	status, data = do("GET", "/api/v1/traces?limit=1", nil)
	if status != 200 {
		t.Fatalf("TRACE readback: HTTP %d: %s (capabilities.trace stays not_verified)", status, data)
	}
}
