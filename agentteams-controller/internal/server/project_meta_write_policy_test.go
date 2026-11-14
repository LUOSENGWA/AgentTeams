package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	authpkg "github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/auth"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/oss/ossfake"
)

func metaWritePolicyHandler(t *testing.T, store *ossfake.Memory, required, stopped bool) *ProjectHandler {
	t.Helper()
	h := newProjectTestHandler(t, store, team("alpha-team"))
	h.SetMetaWritePolicy(required, stopped)
	return h
}

func putMetaRequest(t *testing.T, h *ProjectHandler, store *ossfake.Memory, key, body string) *httptest.ResponseRecorder {
	t.Helper()
	meta, err := store.StatMeta(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPut, "/api/v1/projects/pm1/meta", strings.NewReader(body))
	req.SetPathValue("id", "pm1")
	req.Header.Set("If-Match", meta.ETag)
	req = withCaller(req, &authpkg.CallerIdentity{Role: authpkg.RoleAdmin, Username: "admin"})
	rec := httptest.NewRecorder()
	h.PutProjectMeta(rec, req)
	return rec
}

func TestPutProjectMeta_StopMetaWrites(t *testing.T) {
	store := ossfake.NewMemory()
	key := metaCommitKey("alpha-team", "pm1")
	original := []byte(`{"project_id":"pm1","title":"PM1","status":"active","plan_type":"dag","team_id":"alpha-team"}`)
	if err := store.PutObject(context.Background(), key, original); err != nil {
		t.Fatal(err)
	}
	h := metaWritePolicyHandler(t, store, false, true)
	rec := putMetaRequest(t, h, store, key, `{"project_id":"pm1","title":"CHANGED","status":"active","team_id":"alpha-team"}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "meta_writes_stopped") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	got, err := store.GetObject(context.Background(), key)
	if err != nil || string(got) != string(original) {
		t.Fatalf("object changed after stop: %q err=%v", got, err)
	}
}

func TestPutProjectMeta_DualWriteRequired(t *testing.T) {
	store := ossfake.NewMemory()
	key := metaCommitKey("alpha-team", "pm1")
	original := []byte(`{"project_id":"pm1","title":"PM1","status":"active","plan_type":"dag","team_id":"alpha-team"}`)
	if err := store.PutObject(context.Background(), key, original); err != nil {
		t.Fatal(err)
	}
	h := metaWritePolicyHandler(t, store, true, false)
	var calls int
	h.SetWorkflowSync(func(context.Context, string, []byte) error {
		calls++
		return errors.New("service down")
	})
	rec := putMetaRequest(t, h, store, key, `{"project_id":"pm1","title":"CHANGED","status":"active","team_id":"alpha-team"}`)
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "taskforge_mirror_required") {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if calls != 1 {
		t.Fatalf("mirror calls = %d", calls)
	}
	got, err := store.GetObject(context.Background(), key)
	if err != nil || string(got) != string(original) {
		t.Fatalf("object advanced despite failed mirror: %q err=%v", got, err)
	}
	// A successful mirror lets the commit through.
	h.SetWorkflowSync(func(context.Context, string, []byte) error {
		calls++
		return nil
	})
	rec = putMetaRequest(t, h, store, key, `{"project_id":"pm1","title":"CHANGED","status":"active","team_id":"alpha-team"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if calls != 2 {
		t.Fatalf("mirror calls = %d", calls)
	}
	got, _ = store.GetObject(context.Background(), key)
	if !strings.Contains(string(got), "CHANGED") {
		t.Fatalf("commit not written: %s", got)
	}
}

func TestPutProjectMeta_BestEffortMirrorOnRawCommit(t *testing.T) {
	store := ossfake.NewMemory()
	key := metaCommitKey("alpha-team", "pm1")
	if err := store.PutObject(context.Background(), key, []byte(`{"project_id":"pm1","title":"PM1","status":"active","plan_type":"dag","team_id":"alpha-team"}`)); err != nil {
		t.Fatal(err)
	}
	h := metaWritePolicyHandler(t, store, false, false)
	called := 0
	h.SetWorkflowSync(func(context.Context, string, []byte) error {
		called++
		return errors.New("ignored")
	})
	rec := putMetaRequest(t, h, store, key, `{"project_id":"pm1","title":"PM2","status":"active","team_id":"alpha-team"}`)
	if rec.Code != http.StatusOK || called != 1 {
		t.Fatalf("status=%d calls=%d body=%s", rec.Code, called, rec.Body.String())
	}
}
