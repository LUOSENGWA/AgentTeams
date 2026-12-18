package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	v1beta1 "github.com/agentscope-ai/AgentTeams/agentteams-controller/api/v1beta1"
	authpkg "github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/auth"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/oss/ossfake"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestTaskForgeTaskViewIncludesControllerHandoffNotice(t *testing.T) {
	const receiptID = "0123456789abcdef0123456789abcdef"
	store := ossfake.NewMemory()
	putProject(store, "teams/alpha/shared/tasks/main/meta.json", map[string]any{
		"task_id": "main", "task_kind": "main", "status": "planned", "handoff_id": receiptID, "assigned_to": "@lead:test",
	})
	delivery := coordinationDelivery{
		Event: coordinationEvent{
			ID: receiptID, Kind: "handoff", Protocol: "task/v1", StorageTeam: "alpha",
			Recipient: "@lead:test", RecipientName: "lead", Tasks: []mainTaskRequest{{TaskID: "main"}},
		},
		Transport: "matrix", Status: "failed", NativeID: "matrix:$failed", HandoffRetryable: true, Error: "delivery failed",
	}
	data, err := json.Marshal(delivery)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.PutObject(context.Background(), coordinationDone+receiptID+".json", data); err != nil {
		t.Fatal(err)
	}
	k8s := fake.NewClientBuilder().WithScheme(newServerTestScheme(t)).
		WithObjects(&v1beta1.Team{ObjectMeta: metav1.ObjectMeta{Name: "alpha", Namespace: "default"}}).Build()
	h := NewProjectHandler(k8s, "default", store)
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Task-Service", "flat")
		_, _ = w.Write([]byte(`{"id":"main","task_kind":"main","status":"planned","title":"Original"}`))
	})
	r := httptest.NewRequest(http.MethodGet, "/api/v1/tasks/main", nil)
	r.SetPathValue("id", "main")
	r = withCaller(r, &authpkg.CallerIdentity{Role: authpkg.RoleAdmin, Username: "admin"})
	w := httptest.NewRecorder()
	h.withTaskForgeNotifications(next).ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("X-Task-Service"); got != "flat" {
		t.Fatalf("service header lost: %q", got)
	}
	var got struct {
		ID            string `json:"id"`
		TaskKind      string `json:"task_kind"`
		Status        string `json:"status"`
		Title         string `json:"title"`
		Notifications map[string]struct {
			Status        string `json:"status"`
			Error         string `json:"error"`
			RetryNativeID string `json:"retryNativeId"`
		} `json:"notifications"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("response is not JSON: %v", err)
	}
	notice, ok := got.Notifications["handoff"]
	if got.ID != "main" || got.TaskKind != "main" || got.Status != "planned" || got.Title != "Original" || !ok {
		t.Fatalf("task view not preserved or notice missing: %+v", got)
	}
	if notice.Status != "failed" || notice.Error != "delivery failed" || notice.RetryNativeID != "matrix:$failed" {
		t.Fatalf("notice = %+v", notice)
	}
}

func TestTaskForgeTaskViewLeavesNonMainTasksUnchanged(t *testing.T) {
	store := ossfake.NewMemory()
	k8s := fake.NewClientBuilder().WithScheme(newServerTestScheme(t)).Build()
	h := NewProjectHandler(k8s, "default", store)
	body := `{"id":"exec","task_kind":"execution","status":"in_progress"}`
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(body))
	})
	r := httptest.NewRequest(http.MethodGet, "/api/v1/tasks/exec", nil)
	r.SetPathValue("id", "exec")
	w := httptest.NewRecorder()
	h.withTaskForgeNotifications(next).ServeHTTP(w, r)
	if w.Code != http.StatusOK || w.Body.String() != body {
		t.Fatalf("non-main task response changed: %d %s", w.Code, w.Body.String())
	}
}
