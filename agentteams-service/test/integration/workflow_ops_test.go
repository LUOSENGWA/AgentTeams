//go:build integration

package integration

import (
	"net/http"
	"testing"
)

func TestWorkflowOpsHTTP(t *testing.T) {
	ts, _ := newTaskHTTP(t)
	uid := "01ARZ3NDEKTSV4RRFFQ69G5FAV"
	code, _ := httpJSON(t, http.MethodPost, ts.URL+"/api/v1/workflows/"+uid+"/sync", legacyProjectJSON, nil)
	if code != http.StatusOK {
		t.Fatalf("sync = %d", code)
	}

	code, body := httpJSON(t, http.MethodPost, ts.URL+"/api/v1/workflows/"+uid+"/checkpoints", `{"kind":"manual","name":"cp1","state":{"x":1}}`, nil)
	if code != http.StatusOK || body["seq"].(float64) != 1 {
		t.Fatalf("checkpoint1 = %d %v", code, body)
	}
	code, body = httpJSON(t, http.MethodPost, ts.URL+"/api/v1/workflows/"+uid+"/checkpoints", `{"kind":"auto","state":{"x":2}}`, nil)
	if code != http.StatusOK || body["seq"].(float64) != 2 {
		t.Fatalf("checkpoint2 = %d %v", code, body)
	}
	code, body = httpJSON(t, http.MethodGet, ts.URL+"/api/v1/workflows/"+uid+"/checkpoints", "", nil)
	if code != http.StatusOK {
		t.Fatalf("list checkpoints = %d", code)
	}
	if cps, _ := body["checkpoints"].([]any); len(cps) != 2 {
		t.Fatalf("checkpoints = %v", body["checkpoints"])
	}

	code, body = httpJSON(t, http.MethodPost, ts.URL+"/api/v1/workflows/"+uid+"/approvals", `{"node_key":"n1","decision":"approved","comment":"ok"}`, map[string]string{"X-Atf-Actor": "u1"})
	if code != http.StatusOK || body["decision"] != "approved" {
		t.Fatalf("approval = %d %v", code, body)
	}
	code, body = httpJSON(t, http.MethodGet, ts.URL+"/api/v1/workflows/"+uid+"/approvals", "", nil)
	if code != http.StatusOK {
		t.Fatalf("list approvals = %d", code)
	}
	if as, _ := body["approvals"].([]any); len(as) != 1 {
		t.Fatalf("approvals = %v", body["approvals"])
	}
	code, _ = httpJSON(t, http.MethodPost, ts.URL+"/api/v1/workflows/"+uid+"/approvals", `{"node_key":"n1","decision":"maybe"}`, nil)
	if code != http.StatusBadRequest {
		t.Fatalf("bad decision = %d", code)
	}

	code, body = httpJSON(t, http.MethodPost, ts.URL+"/api/v1/workflows/templates", `{"template_id":"tpl1","key":"k1","name":"T","scope":"global","definition":{"nodes":[]}}`, nil)
	if code != http.StatusOK || body["version"].(float64) != 1 {
		t.Fatalf("template v1 = %d %v", code, body)
	}
	code, body = httpJSON(t, http.MethodPost, ts.URL+"/api/v1/workflows/templates", `{"template_id":"tpl1","key":"k1","name":"T","scope":"global","definition":{"nodes":[1]}}`, nil)
	if code != http.StatusOK || body["version"].(float64) != 2 {
		t.Fatalf("template v2 = %d %v", code, body)
	}
	code, body = httpJSON(t, http.MethodGet, ts.URL+"/api/v1/workflows/templates", "", nil)
	if code != http.StatusOK {
		t.Fatalf("list templates = %d", code)
	}
	if ts2, _ := body["templates"].([]any); len(ts2) != 1 {
		t.Fatalf("templates = %v", body["templates"])
	}

	code, _ = httpJSON(t, http.MethodGet, ts.URL+"/api/v1/workflows/01ARZ3NDEKTSV4RRFFQ69G5FZZ/checkpoints", "", nil)
	if code != http.StatusNotFound {
		t.Fatalf("unknown workflow = %d", code)
	}
}
