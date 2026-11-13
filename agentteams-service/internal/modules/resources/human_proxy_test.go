package resources

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeHumanWriter struct {
	upserts []HumanResponse
	deletes []string
	err     error
}

func (f *fakeHumanWriter) UpsertHumanFromResponse(_ context.Context, resp HumanResponse) error {
	f.upserts = append(f.upserts, resp)
	return f.err
}

func (f *fakeHumanWriter) MarkHumanDeleted(_ context.Context, username string) error {
	f.deletes = append(f.deletes, username)
	return f.err
}

func TestHumanProxyPassthroughAndWriteThrough(t *testing.T) {
	resp := HumanResponse{
		Name: "proxy-human", DisplayName: "Proxy Human", Phase: "Active",
		PermissionLevel: 2, SystemAdmin: true, InitialPassword: "one-shot",
	}
	body, _ := json.Marshal(resp)
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost, http.MethodPut:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(body)
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer controller.Close()

	writer := &fakeHumanWriter{}
	proxy := &HumanProxy{Store: writer, ControllerURL: controller.URL}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/humans", strings.NewReader(`{"name":"proxy-human"}`))
	rec := httptest.NewRecorder()
	proxy.CreateHTTP().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != string(body) {
		t.Fatalf("create = %d %q", rec.Code, rec.Body.String())
	}
	if len(writer.upserts) != 1 || writer.upserts[0].Name != "proxy-human" {
		t.Fatalf("upserts = %+v", writer.upserts)
	}

	req = httptest.NewRequest(http.MethodPut, "/api/v1/humans/proxy-human", strings.NewReader("{}"))
	req.SetPathValue("name", "proxy-human")
	rec = httptest.NewRecorder()
	proxy.UpdateHTTP().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || len(writer.upserts) != 2 {
		t.Fatalf("update = %d upserts=%d", rec.Code, len(writer.upserts))
	}

	req = httptest.NewRequest(http.MethodDelete, "/api/v1/humans/proxy-human", nil)
	req.SetPathValue("name", "proxy-human")
	rec = httptest.NewRecorder()
	proxy.DeleteHTTP().ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent || len(writer.deletes) != 1 || writer.deletes[0] != "proxy-human" {
		t.Fatalf("delete = %d deletes=%+v", rec.Code, writer.deletes)
	}
}

func TestHumanProxyErrorsDoNotWriteThrough(t *testing.T) {
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"forbidden"}`, http.StatusForbidden)
	}))
	defer controller.Close()
	writer := &fakeHumanWriter{}
	proxy := &HumanProxy{Store: writer, ControllerURL: controller.URL}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/humans", strings.NewReader("{}"))
	rec := httptest.NewRecorder()
	proxy.CreateHTTP().ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden || len(writer.upserts) != 0 {
		t.Fatalf("error passthrough = %d upserts=%d", rec.Code, len(writer.upserts))
	}
}

func TestHumanProxyUnavailable(t *testing.T) {
	writer := &fakeHumanWriter{}
	proxy := &HumanProxy{Store: writer, ControllerURL: "http://127.0.0.1:1"}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/humans", strings.NewReader("{}"))
	rec := httptest.NewRecorder()
	proxy.CreateHTTP().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "upstream_unavailable") {
		t.Fatalf("unavailable = %d %s", rec.Code, rec.Body.String())
	}
}
