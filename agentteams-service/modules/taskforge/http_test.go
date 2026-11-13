//go:build integration

package taskforge

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTaskHTTPAPI(t *testing.T) {
	store, db := tempStore(t)
	const project = "01PROJECTTASKHTTPAPI00001"
	seedProject(t, db, project, "active")
	api := &API{Store: store}
	srv := httptest.NewServer(api.Handler())
	defer srv.Close()

	do := func(method, path, body, token string) (int, map[string]any) {
		t.Helper()
		req, err := http.NewRequest(method, srv.URL+path, bytes.NewBufferString(body))
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return resp.StatusCode, out
	}

	code, created := do(http.MethodPost, "/api/v1/tasks",
		`{"id":"api-1","project_uid":"`+project+`","title":"API task","actor_type":"human","actor_id":"h1"}`, "")
	if code != http.StatusCreated || created["status"] != "planned" || created["id"] != "api-1" {
		t.Fatalf("create = %d %v", code, created)
	}

	code, got := do(http.MethodGet, "/api/v1/tasks/api-1", "", "")
	if code != http.StatusOK || got["title"] != "API task" {
		t.Fatalf("get = %d %v", code, got)
	}
	code, list := do(http.MethodGet, "/api/v1/tasks?project_uid="+project, "", "")
	if code != http.StatusOK || list["total"] != float64(1) {
		t.Fatalf("list = %d %v", code, list)
	}

	code, claimed := do(http.MethodPost, "/api/v1/tasks/api-1:claim",
		`{"actor_type":"worker","actor_id":"w1","lease_ttl_seconds":60}`, "")
	if code != http.StatusOK || claimed["status"] != "in_progress" {
		t.Fatalf("claim = %d %v", code, claimed)
	}
	lease, _ := claimed["lease_id"].(string)
	if lease == "" {
		t.Fatalf("lease missing: %v", claimed)
	}

	code, submitted := do(http.MethodPost, "/api/v1/tasks/api-1:submit",
		`{"actor_type":"worker","actor_id":"w1","lease_id":"`+lease+`","result_ref":"r1"}`, "")
	if code != http.StatusOK || submitted["status"] != "submitted" {
		t.Fatalf("submit = %d %v", code, submitted)
	}
	code, completed := do(http.MethodPost, "/api/v1/tasks/api-1:accept",
		`{"actor_type":"leader","actor_id":"l1"}`, "")
	if code != http.StatusOK || completed["status"] != "completed" {
		t.Fatalf("accept = %d %v", code, completed)
	}
	code, timeline := do(http.MethodGet, "/api/v1/tasks/api-1/timeline", "", "")
	if code != http.StatusOK || timeline["total"] != float64(4) {
		t.Fatalf("timeline = %d %v", code, timeline)
	}

	code, _ = do(http.MethodGet, "/api/v1/tasks/missing", "", "")
	if code != http.StatusNotFound {
		t.Fatalf("missing = %d", code)
	}
	code, _ = do(http.MethodPost, "/api/v1/tasks/api-1:cancel", `{"actor_type":"human","actor_id":"h1"}`, "")
	if code != http.StatusConflict {
		t.Fatalf("terminal cancel = %d", code)
	}

	secured := httptest.NewServer((&API{Store: store, Token: "s3cr3t"}).Handler())
	defer secured.Close()
	resp, err := http.Get(secured.URL + "/api/v1/tasks/api-1")
	if err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("auth missing = %v/%v", resp, err)
	}
	resp.Body.Close()
	req, _ := http.NewRequest(http.MethodGet, secured.URL+"/api/v1/tasks/api-1", nil)
	req.Header.Set("Authorization", "Bearer s3cr3t")
	resp, err = http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("auth ok = %v/%v", resp, err)
	}
	resp.Body.Close()
}
