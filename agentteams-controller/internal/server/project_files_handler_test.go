package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	authpkg "github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/auth"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/oss/ossfake"
)

const projectFilesACLJSON = `{"project_uid":"proj-1","acl_version":1,` +
	`"members":[{"principal_uid":"alice","role":"owner"},{"principal_uid":"bob","role":"reader"}],` +
	`"teams":[{"team_uid":"team-a","access_mode":"rw","workspace_scope":"workstreams/team-a/"},` +
	`{"team_uid":"team-b","access_mode":"ro","workspace_scope":""}]}`

type fakeProjectACLReader struct{ body []byte }

func (f *fakeProjectACLReader) GetProjectACL(context.Context, string) ([]byte, error) {
	return f.body, nil
}

func projectFilesFixture(t *testing.T) (*projectFilesHandler, *ossfake.Memory) {
	t.Helper()
	store := ossfake.NewMemory()
	h := NewProjectFilesHandler(store, "agentteams-service")
	h.SetProjectACLReader(&fakeProjectACLReader{body: []byte(projectFilesACLJSON)})
	return h, store
}

func pfReq(t *testing.T, method, target string, caller *authpkg.CallerIdentity, body string) *http.Request {
	t.Helper()
	var rdr *strings.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	} else {
		rdr = strings.NewReader("")
	}
	req := httptest.NewRequest(method, target, rdr)
	req.SetPathValue("id", "proj-1")
	if p, ok := strings.CutPrefix(target, "/api/v1/projects/proj-1/files/"); ok && p != "" && !strings.Contains(p, "?") {
		req.SetPathValue("path", strings.Split(p, "?")[0])
	}
	return withCaller(req, caller)
}

func pfCaller(role, username, workerName, team string) *authpkg.CallerIdentity {
	return &authpkg.CallerIdentity{Role: role, Username: username, WorkerName: workerName, Team: team}
}

func TestProjectFilesAdminRoundTrip(t *testing.T) {
	h, store := projectFilesFixture(t)
	admin := pfCaller(authpkg.RoleAdmin, "admin", "", "")

	req := pfReq(t, http.MethodPut, "/api/v1/projects/proj-1/files/notes/a.txt", admin, "hello")
	req.SetPathValue("path", "notes/a.txt")
	rec := httptest.NewRecorder()
	h.putFile(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("put: %d %s", rec.Code, rec.Body.String())
	}
	if data, err := store.GetObject(context.Background(), "projects/proj-1/files/notes/a.txt"); err != nil || string(data) != "hello" {
		t.Fatalf("stored = %q err=%v", data, err)
	}

	req = pfReq(t, http.MethodGet, "/api/v1/projects/proj-1/files/notes/a.txt", admin, "")
	req.SetPathValue("path", "notes/a.txt")
	rec = httptest.NewRecorder()
	h.getFile(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "hello" {
		t.Fatalf("get: %d %q", rec.Code, rec.Body.String())
	}

	req = pfReq(t, http.MethodGet, "/api/v1/projects/proj-1/files", admin, "")
	rec = httptest.NewRecorder()
	h.listFiles(rec, req)
	var list struct {
		Entries []projectFileEntry `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list.Entries) != 1 || list.Entries[0].Path != "files/notes/a.txt" {
		t.Fatalf("list: %d %s", rec.Code, rec.Body.String())
	}
}

func TestProjectFilesWorkspaceScopeEnforced(t *testing.T) {
	h, _ := projectFilesFixture(t)
	teamA := pfCaller(authpkg.RoleWorker, "w-a", "w-a", "team-a")
	teamB := pfCaller(authpkg.RoleWorker, "w-b", "w-b", "team-b")
	outsider := pfCaller(authpkg.RoleHuman, "eve", "", "")

	do := func(handler func(http.ResponseWriter, *http.Request), method, target string, caller *authpkg.CallerIdentity, body string) int {
		req := pfReq(t, method, target, caller, body)
		if i := strings.Index(target, "/files/"); i >= 0 {
			req.SetPathValue("path", strings.TrimPrefix(target[i+len("/files/"):], ""))
		}
		rec := httptest.NewRecorder()
		handler(rec, req)
		return rec.Code
	}

	// team-a (rw, scope workstreams/team-a/): write inside scope OK.
	if code := do(h.putFile, http.MethodPut, "/api/v1/projects/proj-1/files/workstreams/team-a/x.txt", teamA, "x"); code != http.StatusOK {
		t.Fatalf("in-scope put: %d", code)
	}
	// Write outside scope: 403.
	if code := do(h.putFile, http.MethodPut, "/api/v1/projects/proj-1/files/other/y.txt", teamA, "y"); code != http.StatusForbidden {
		t.Fatalf("out-of-scope put: %d, want 403", code)
	}
	// Read outside scope: 403 (known member, no grant for the path).
	if code := do(h.getFile, http.MethodGet, "/api/v1/projects/proj-1/files/other/y.txt", teamA, ""); code != http.StatusForbidden {
		t.Fatalf("out-of-scope get: %d, want 403", code)
	}
	// team-b (ro, whole area): read OK, write 403.
	if code := do(h.getFile, http.MethodGet, "/api/v1/projects/proj-1/files/workstreams/team-a/x.txt", teamB, ""); code != http.StatusOK {
		t.Fatalf("ro read: %d", code)
	}
	if code := do(h.putFile, http.MethodPut, "/api/v1/projects/proj-1/files/z.txt", teamB, "z"); code != http.StatusForbidden {
		t.Fatalf("ro write: %d, want 403", code)
	}
	// Outsider: hidden as 404 on every operation.
	if code := do(h.getFile, http.MethodGet, "/api/v1/projects/proj-1/files/workstreams/team-a/x.txt", outsider, ""); code != http.StatusNotFound {
		t.Fatalf("outsider get: %d, want 404", code)
	}
	if code := do(h.putFile, http.MethodPut, "/api/v1/projects/proj-1/files/workstreams/team-a/x.txt", outsider, "x"); code != http.StatusNotFound {
		t.Fatalf("outsider put: %d, want 404", code)
	}
}

func TestProjectFilesHumanRoles(t *testing.T) {
	h, _ := projectFilesFixture(t)
	alice := pfCaller(authpkg.RoleHuman, "alice", "", "")
	bob := pfCaller(authpkg.RoleHuman, "bob", "", "")

	req := pfReq(t, http.MethodPut, "/api/v1/projects/proj-1/files/shared.txt", alice, "data")
	req.SetPathValue("path", "shared.txt")
	rec := httptest.NewRecorder()
	h.putFile(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner put: %d %s", rec.Code, rec.Body.String())
	}

	req = pfReq(t, http.MethodGet, "/api/v1/projects/proj-1/files/shared.txt", bob, "")
	req.SetPathValue("path", "shared.txt")
	rec = httptest.NewRecorder()
	h.getFile(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("reader get: %d %s", rec.Code, rec.Body.String())
	}

	req = pfReq(t, http.MethodPut, "/api/v1/projects/proj-1/files/other.txt", bob, "no")
	req.SetPathValue("path", "other.txt")
	rec = httptest.NewRecorder()
	h.putFile(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("reader put: %d, want 403", rec.Code)
	}

	req = pfReq(t, http.MethodPut, "/api/v1/projects/proj-1/quota", bob, `{"quotaBytes":100}`)
	rec = httptest.NewRecorder()
	h.putQuota(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("reader quota put: %d, want 403", rec.Code)
	}
}

func TestProjectFilesQuotaEnforced(t *testing.T) {
	h, _ := projectFilesFixture(t)
	alice := pfCaller(authpkg.RoleHuman, "alice", "", "")

	req := pfReq(t, http.MethodPut, "/api/v1/projects/proj-1/quota", alice, `{"quotaBytes":5}`)
	rec := httptest.NewRecorder()
	h.putQuota(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("quota set: %d %s", rec.Code, rec.Body.String())
	}

	req = pfReq(t, http.MethodPut, "/api/v1/projects/proj-1/files/a.txt", alice, "12345")
	req.SetPathValue("path", "a.txt")
	rec = httptest.NewRecorder()
	h.putFile(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("put at quota: %d %s", rec.Code, rec.Body.String())
	}

	req = pfReq(t, http.MethodPut, "/api/v1/projects/proj-1/files/b.txt", alice, "x")
	req.SetPathValue("path", "b.txt")
	rec = httptest.NewRecorder()
	h.putFile(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("over-quota put: %d, want 413", rec.Code)
	}

	req = pfReq(t, http.MethodGet, "/api/v1/projects/proj-1/quota", alice, "")
	rec = httptest.NewRecorder()
	h.getQuota(rec, req)
	var q struct {
		UsedBytes  int64  `json:"usedBytes"`
		QuotaBytes *int64 `json:"quotaBytes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &q); err != nil || q.UsedBytes != 5 || q.QuotaBytes == nil || *q.QuotaBytes != 5 {
		t.Fatalf("quota get: %d %s -> %+v", rec.Code, rec.Body.String(), q)
	}
}

func TestProjectFilesTrashLifecycle(t *testing.T) {
	h, store := projectFilesFixture(t)
	alice := pfCaller(authpkg.RoleHuman, "alice", "", "")

	put := func(path, body string) int {
		req := pfReq(t, http.MethodPut, "/api/v1/projects/proj-1/files/"+path, alice, body)
		req.SetPathValue("path", path)
		rec := httptest.NewRecorder()
		h.putFile(rec, req)
		return rec.Code
	}
	if code := put("workstreams/team-a/note.txt", "note-body"); code != http.StatusOK {
		t.Fatalf("put: %d", code)
	}

	req := pfReq(t, http.MethodDelete, "/api/v1/projects/proj-1/files/workstreams/team-a/note.txt", alice, "")
	req.SetPathValue("path", "workstreams/team-a/note.txt")
	rec := httptest.NewRecorder()
	h.deleteFile(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body.String())
	}
	if err := store.Stat(context.Background(), "projects/proj-1/files/workstreams/team-a/note.txt"); err == nil {
		t.Fatal("original still present after soft delete")
	}
	var del struct {
		TrashID string `json:"trashId"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &del); err != nil || del.TrashID == "" {
		t.Fatalf("delete response: %s", rec.Body.String())
	}

	req = pfReq(t, http.MethodGet, "/api/v1/projects/proj-1/trash", alice, "")
	rec = httptest.NewRecorder()
	h.listTrash(rec, req)
	var tl struct {
		Entries []projectTrashEntry `json:"entries"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &tl); err != nil || len(tl.Entries) != 1 || tl.Entries[0].Path != "files/workstreams/team-a/note.txt" {
		t.Fatalf("trash list: %d %s", rec.Code, rec.Body.String())
	}

	// A scoped team caller cannot restore a path outside its scope.
	teamA := pfCaller(authpkg.RoleWorker, "w-a", "w-a", "team-a")
	req = pfReq(t, http.MethodPost, "/api/v1/projects/proj-1/trash/"+del.TrashID+"/restore", teamA, "")
	req.SetPathValue("tid", del.TrashID)
	rec = httptest.NewRecorder()
	h.restoreTrash(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("in-scope restore: %d %s", rec.Code, rec.Body.String())
	}
	if data, err := store.GetObject(context.Background(), "projects/proj-1/files/workstreams/team-a/note.txt"); err != nil || string(data) != "note-body" {
		t.Fatalf("restored = %q err=%v", data, err)
	}
}

func TestProjectFilesChangesFeed(t *testing.T) {
	h, _ := projectFilesFixture(t)
	alice := pfCaller(authpkg.RoleHuman, "alice", "", "")

	req := pfReq(t, http.MethodPut, "/api/v1/projects/proj-1/files/a.txt", alice, "hello")
	req.SetPathValue("path", "a.txt")
	rec := httptest.NewRecorder()
	h.putFile(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("put: %d %s", rec.Code, rec.Body.String())
	}
	req = pfReq(t, http.MethodDelete, "/api/v1/projects/proj-1/files/a.txt", alice, "")
	req.SetPathValue("path", "a.txt")
	rec = httptest.NewRecorder()
	h.deleteFile(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body.String())
	}

	req = pfReq(t, http.MethodGet, "/api/v1/projects/proj-1/files/changes?since=v1:", alice, "")
	rec = httptest.NewRecorder()
	h.fileChanges(rec, req)
	var feed humanFileChangesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &feed); err != nil {
		t.Fatalf("feed decode: %v %s", err, rec.Body.String())
	}
	if len(feed.Items) != 1 || feed.Items[0].Path != "files/a.txt" || len(feed.Deleted) != 1 || feed.Deleted[0] != "files/a.txt" {
		t.Fatalf("feed = %+v", feed)
	}
	if feed.Cursor == "v1:" || feed.Cursor == "" {
		t.Fatalf("feed cursor not advanced: %q", feed.Cursor)
	}
}

func TestProjectFilesManifestConditionalWrite(t *testing.T) {
	h, _ := projectFilesFixture(t)
	alice := pfCaller(authpkg.RoleHuman, "alice", "", "")
	teamA := pfCaller(authpkg.RoleWorker, "w-a", "w-a", "team-a")

	body := `{"version":1,"entries":{"files/a.txt":{"size":1}},"tombstones":[]}`
	req := pfReq(t, http.MethodPut, "/api/v1/projects/proj-1/sync/manifest", alice, body)
	req.Header.Set("If-None-Match", "*")
	rec := httptest.NewRecorder()
	h.putSyncManifest(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("first manifest write: %d %s", rec.Code, rec.Body.String())
	}
	var first struct {
		Generation int64 `json:"generation"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &first); err != nil || first.Generation != 1 {
		t.Fatalf("first generation: %s", rec.Body.String())
	}

	// Blind first-write retry: 409 manifest_exists.
	req = pfReq(t, http.MethodPut, "/api/v1/projects/proj-1/sync/manifest", alice, body)
	req.Header.Set("If-None-Match", "*")
	rec = httptest.NewRecorder()
	h.putSyncManifest(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("retry: %d, want 409", rec.Code)
	}

	// Scoped team caller: manifest is whole-area state, hidden.
	req = pfReq(t, http.MethodGet, "/api/v1/projects/proj-1/sync/manifest", teamA, "")
	rec = httptest.NewRecorder()
	h.getSyncManifest(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("scoped manifest read: %d, want 404", rec.Code)
	}

	// Owner reads it back verbatim.
	req = pfReq(t, http.MethodGet, "/api/v1/projects/proj-1/sync/manifest", alice, "")
	rec = httptest.NewRecorder()
	h.getSyncManifest(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("manifest read: %d %s", rec.Code, rec.Body.String())
	}
	var stored syncManifest
	if err := json.Unmarshal(rec.Body.Bytes(), &stored); err != nil || stored.Generation != 1 {
		t.Fatalf("stored manifest: %s", rec.Body.String())
	}
}
