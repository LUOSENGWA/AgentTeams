package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	authpkg "github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/auth"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/httputil"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/oss"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/taskforge"
	"sigs.k8s.io/controller-runtime/pkg/log"
)

// Project file area (Y-05): the per-project working-file surface under
// /api/v1/projects/{id}/files, mirroring the per-human file area
// (#1414 P1/P3): file read / list / write / soft-delete, the recycle bin,
// the quota, the incremental change feed, and the sync manifest.
//
// Storage layout, under the project's flat projects/<id>/ prefix (T-55):
//
//	projects/<id>/files/...        project working files (this API)
//	projects/<id>/.trash/<id>/     recycle bin entries (this API)
//	projects/<id>/.control/quota.json  project quota (controller-owned)
//	projects/<id>/.sync/manifest.json  sync manifest (this API)
//	projects/<id>/.changes/<changeID>.json  change log (this API)
//
// Authorization is resolved from the service project ACL
// (GET /internal/v1/projects/{id}/acl, fetched with the caller's real
// claims — never a substituted system claim), mirroring the service's
// Evaluate semantics: a direct project_members row overrides any team
// grant; a project_teams row grants rw/ro and, when workspace_scope is
// non-empty, confines the caller to that path prefix inside files/.
// Callers with no grant are hidden as 404 (no existence probing); known
// members whose grant does not cover the request get 403. Writes never
// escape the caller's grants: every operation re-checks the target path
// against the resolved grant set.
type projectFilesHandler struct {
	oss            oss.StorageClient
	aclReader      projectACLReader
	claimsAudience string
	maxFileBytes   int64
	// changesPruneMu guards changesPruneAt, the last retention sweep per
	// project (mirrors the human change log's gate).
	changesPruneMu sync.Mutex
	changesPruneAt map[string]time.Time
}

// projectACLReader fetches the service project ACL control-plane view for
// one project. Optional: without it every non-admin caller is hidden
// (fail closed), exactly like the legacy project read gate without a
// reader.
type projectACLReader interface {
	GetProjectACL(ctx context.Context, projectUID string) ([]byte, error)
}

func NewProjectFilesHandler(sc oss.StorageClient, audience string) *projectFilesHandler {
	h := &projectFilesHandler{
		oss:            sc,
		claimsAudience: audience,
		maxFileBytes:   defaultHumanFileMaxBytes,
		changesPruneAt: make(map[string]time.Time),
	}
	if v := os.Getenv("HUMAN_FILE_MAX_BYTES"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			h.maxFileBytes = n
		}
	}
	return h
}

func (h *projectFilesHandler) SetProjectACLReader(r projectACLReader) { h.aclReader = r }

// --- Storage layout -------------------------------------------------------

func projectAreaPrefix(projectID string) string { return "projects/" + projectID + "/" }
func projectFilesPrefix(projectID string) string {
	return projectAreaPrefix(projectID) + "files/"
}
func projectTrashPrefix(projectID string) string { return projectAreaPrefix(projectID) + ".trash/" }
func projectChangesPrefix(projectID string) string {
	return projectAreaPrefix(projectID) + ".changes/"
}
func projectQuotaKey(projectID string) string {
	return projectAreaPrefix(projectID) + ".control/quota.json"
}
func projectSyncManifestKey(projectID string) string {
	return projectAreaPrefix(projectID) + ".sync/manifest.json"
}

// --- ACL resolution -------------------------------------------------------

// projectACLDetail mirrors the service GET /internal/v1/projects/{uid}/acl
// control-plane view (agentteams-service/internal/modules/task/project_acl.go).
type projectACLDetail struct {
	ProjectUID string `json:"project_uid"`
	Members    []struct {
		PrincipalUID string `json:"principal_uid"`
		Role         string `json:"role"`
	} `json:"members"`
	Teams []struct {
		TeamUID        string `json:"team_uid"`
		AccessMode     string `json:"access_mode"`
		WorkspaceScope string `json:"workspace_scope,omitempty"`
	} `json:"teams"`
}

// projectScopeGrant is one resolved grant: the caller may access files
// under prefix ("" = the whole area); rw=false confines it to reads.
type projectScopeGrant struct {
	prefix string
	rw     bool
}

// projectFileAccess is the resolved grant set for one request.
type projectFileAccess struct {
	caller *authpkg.CallerIdentity
	admin  bool // owner/admin member role or RoleAdmin: may set the quota
	grants []projectScopeGrant
}

// allows reports whether the grant set covers rel for a read or a write.
func (a *projectFileAccess) allows(rel string, write bool) bool {
	if a == nil {
		return false
	}
	for _, g := range a.grants {
		if g.prefix != "" && !projectPathInScope(rel, g.prefix) {
			continue
		}
		if !write || g.rw {
			return true
		}
	}
	return false
}

// wholeArea reports whether some grant covers the entire area (an empty
// workspace_scope or a direct member row). The sync manifest is whole-area
// state, so scoped team grants never reach it.
func (a *projectFileAccess) wholeArea() bool {
	if a == nil {
		return false
	}
	for _, g := range a.grants {
		if g.prefix == "" {
			return true
		}
	}
	return false
}

// projectPathInScope reports whether rel (files/-relative, normalized) is
// inside the workspace_scope prefix. The scope names a directory: both
// the directory itself and everything below it are in scope.
func projectPathInScope(rel, scope string) bool {
	scope = strings.TrimSuffix(scope, "/")
	if scope == "" {
		return true
	}
	return rel == scope || strings.HasPrefix(rel, scope+"/")
}

// normalizeScopePrefix renders a workspace_scope value as a prefix with
// one trailing slash ("" stays "").
func normalizeScopePrefix(scope string) string {
	scope = strings.TrimSpace(strings.TrimPrefix(scope, "/"))
	if scope == "" {
		return ""
	}
	return strings.TrimSuffix(scope, "/") + "/"
}

// projectActorID derives the ACL actor id exactly as taskForgeClaims does
// (WorkerName -> Username -> MatrixUserID), so the grant lookup keys on
// the same identity the service evaluates.
func projectActorID(c *authpkg.CallerIdentity) string {
	if c.WorkerName != "" {
		return c.WorkerName
	}
	if c.Username != "" {
		return c.Username
	}
	return c.MatrixUserID
}

// resolveProjectGrants resolves the caller's grant set for one project
// without any path check. Non-members and ACL faults hide as 404.
func (h *projectFilesHandler) resolveProjectGrants(r *http.Request, projectID string) (*projectFileAccess, int, string) {
	ctx := r.Context()
	caller := authpkg.CallerFromContext(ctx)
	if caller == nil || strings.TrimSpace(projectID) == "" {
		return nil, http.StatusNotFound, "project not found"
	}
	if caller.Role == authpkg.RoleAdmin {
		return &projectFileAccess{caller: caller, admin: true, grants: []projectScopeGrant{{rw: true}}}, 0, ""
	}
	if h.aclReader == nil {
		return nil, http.StatusNotFound, "project not found"
	}
	claims := taskForgeClaims(caller, r, h.claimsAudience)
	data, err := h.aclReader.GetProjectACL(taskforge.WithClaims(ctx, claims), projectID)
	if err != nil {
		return nil, http.StatusNotFound, "project not found"
	}
	var detail projectACLDetail
	if json.Unmarshal(data, &detail) != nil {
		return nil, http.StatusNotFound, "project not found"
	}
	a := &projectFileAccess{caller: caller}
	// A direct member row overrides any team-derived grant (service
	// Evaluate), and carries no workspace_scope confinement.
	actorID := projectActorID(caller)
	for _, m := range detail.Members {
		if m.PrincipalUID != actorID {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(m.Role)) {
		case "owner", "admin":
			a.admin = true
			a.grants = []projectScopeGrant{{rw: true}}
		case "reviewer", "contributor", "member", "write":
			a.grants = []projectScopeGrant{{rw: true}}
		case "reader", "viewer", "read":
			a.grants = []projectScopeGrant{{rw: false}}
		default:
			// An unknown role grants nothing.
			return nil, http.StatusNotFound, "project not found"
		}
		break
	}
	if len(a.grants) == 0 {
		refs := make([]string, 0, len(caller.Teams)+1)
		if caller.Team != "" {
			refs = append(refs, caller.Team)
		}
		refs = append(refs, caller.Teams...)
		seen := map[string]bool{}
		for _, ref := range refs {
			if ref == "" || seen[ref] {
				continue
			}
			seen[ref] = true
			for _, t := range detail.Teams {
				if t.TeamUID != ref {
					continue
				}
				mode := strings.ToLower(strings.TrimSpace(t.AccessMode))
				if mode != "rw" && mode != "write" && mode != "ro" && mode != "read" {
					continue
				}
				a.grants = append(a.grants, projectScopeGrant{
					prefix: normalizeScopePrefix(t.WorkspaceScope),
					rw:     mode == "rw" || mode == "write",
				})
			}
		}
		if len(a.grants) == 0 {
			return nil, http.StatusNotFound, "project not found"
		}
	}
	return a, 0, ""
}

// authorizeProjectFile resolves the caller's grant for one project file
// operation and applies the path check. rel is the normalized
// files/-relative path ("" for the area root). On denial it returns
// (nil, status, message); the caller writes the error. Non-members and
// ACL faults hide as 404; known members without write/scope/admin
// permission get 403.
func (h *projectFilesHandler) authorizeProjectFile(r *http.Request, projectID, rel string, isWrite, adminOnly bool) (*projectFileAccess, int, string) {
	a, status, msg := h.resolveProjectGrants(r, projectID)
	if a == nil {
		return nil, status, msg
	}
	if isWrite && !a.allows(rel, true) {
		return nil, http.StatusForbidden, "forbidden"
	}
	if !isWrite && !a.allows(rel, false) {
		return nil, http.StatusForbidden, "forbidden"
	}
	if adminOnly && !a.admin {
		return nil, http.StatusForbidden, "forbidden"
	}
	return a, 0, ""
}

// --- List / read / write --------------------------------------------------

type projectFileEntry struct {
	Path      string `json:"path"` // "files/<rel>"
	Size      int64  `json:"size"`
	ETag      string `json:"etag,omitempty"`
	UpdatedAt string `json:"updatedAt,omitempty"`
}

type projectFileListResponse struct {
	Entries []projectFileEntry `json:"entries"`
	NextKey *string            `json:"nextKey"`
}

// listFiles handles GET /api/v1/projects/{id}/files: the flat recursive
// listing of the project file area, filtered to the caller's grants.
// ?limit= (default 1000, max 10000) and ?cursor= page the walk.
func (h *projectFilesHandler) listFiles(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	a, status, msg := h.authorizeProjectFile(r, id, "", false, false)
	if a == nil {
		httputil.WriteError(w, status, msg)
		return
	}
	limit := defaultHumanFileListLimit
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := clampHumanFileListLimit(v)
		if err != nil {
			httputil.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		limit = n
	}
	prefix := projectFilesPrefix(id)
	startAfter := r.URL.Query().Get("cursor")
	entries := make([]projectFileEntry, 0)
	for {
		infos, next, err := h.oss.ListObjectsRecursive(r.Context(), prefix, startAfter, limit-len(entries))
		if err != nil {
			writeProjectStorageError(w, err, http.StatusInternalServerError, "list files failed")
			return
		}
		for _, info := range infos {
			// info.Name is relative to the files/ prefix.
			rel := info.Name
			if rel == "" {
				continue
			}
			if !a.allows(rel, false) {
				continue
			}
			entries = append(entries, projectFileEntry{
				Path: "files/" + rel, Size: info.Size, ETag: info.ETag, UpdatedAt: info.UpdatedAt,
			})
			if len(entries) >= limit {
				break
			}
		}
		if next == "" || len(entries) >= limit {
			var nextKey *string
			if next != "" && len(entries) >= limit {
				nextKey = &next
			}
			httputil.WriteJSON(w, http.StatusOK, projectFileListResponse{Entries: entries, NextKey: nextKey})
			return
		}
		startAfter = next
	}
}

// getFile handles GET /api/v1/projects/{id}/files/{path...}.
func (h *projectFilesHandler) getFile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	rel, err := validateHumanFilePath(r.PathValue("path"))
	if err != nil {
		httputil.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	a, status, msg := h.authorizeProjectFile(r, id, rel, false, false)
	if a == nil {
		httputil.WriteError(w, status, msg)
		return
	}
	if rel == "" {
		httputil.WriteError(w, http.StatusBadRequest, "path is required")
		return
	}
	key := projectFilesPrefix(id) + rel
	meta, err := h.oss.StatMeta(r.Context(), key)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			httputil.WriteError(w, http.StatusNotFound, "file not found")
			return
		}
		writeProjectStorageError(w, err, http.StatusInternalServerError, "stat file failed")
		return
	}
	data, err := h.oss.GetObject(r.Context(), key)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			httputil.WriteError(w, http.StatusNotFound, "file not found")
			return
		}
		writeProjectStorageError(w, err, http.StatusInternalServerError, "read file failed")
		return
	}
	if meta.ETag != "" {
		w.Header().Set("ETag", meta.ETag)
	}
	if ct := mime.TypeByExtension(filepath.Ext(rel)); ct != "" {
		w.Header().Set("Content-Type", ct)
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	w.Header().Set("Content-Length", strconv.FormatInt(int64(len(data)), 10))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// putFile handles PUT /api/v1/projects/{id}/files/{path...}: write the
// body to files/<rel>, enforcing the per-file cap and the project quota
// (fail closed when usage cannot be verified).
func (h *projectFilesHandler) putFile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	rel, err := validateHumanFilePath(r.PathValue("path"))
	if err != nil {
		httputil.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if rel == "" {
		httputil.WriteError(w, http.StatusBadRequest, "path is required")
		return
	}
	a, status, msg := h.authorizeProjectFile(r, id, rel, true, false)
	if a == nil {
		httputil.WriteError(w, status, msg)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, h.maxFileBytes+1))
	if err != nil {
		httputil.WriteError(w, http.StatusInternalServerError, "read request body failed")
		return
	}
	if int64(len(body)) > h.maxFileBytes {
		httputil.WriteError(w, http.StatusRequestEntityTooLarge,
			fmt.Sprintf("file exceeds the %d byte limit", h.maxFileBytes))
		return
	}
	key := projectFilesPrefix(id) + rel
	if quota, set, qerr := h.projectQuota(r.Context(), id); qerr != nil {
		writeProjectStorageError(w, qerr, http.StatusInternalServerError, "read quota failed")
		return
	} else if set {
		used, uerr := h.projectUsedBytes(r.Context(), id)
		if uerr != nil {
			writeProjectStorageError(w, uerr, http.StatusInternalServerError, "compute usage failed")
			return
		}
		var oldSize int64
		if meta, serr := h.oss.StatMeta(r.Context(), key); serr == nil {
			oldSize = meta.Size
		} else if !errors.Is(serr, os.ErrNotExist) {
			writeProjectStorageError(w, serr, http.StatusInternalServerError, "stat file failed")
			return
		}
		if used-oldSize+int64(len(body)) > quota {
			httputil.WriteError(w, http.StatusRequestEntityTooLarge, "quota exceeded")
			return
		}
	}
	if err := h.oss.PutObject(r.Context(), key, body); err != nil {
		writeProjectStorageError(w, err, http.StatusInternalServerError, "write file failed")
		return
	}
	h.appendProjectChange(r.Context(), id, humanChangeEntry{
		Op: "put", Path: "files/" + rel, Size: int64(len(body)), ETag: md5Hex(body),
	})
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"path": "files/" + rel, "size": int64(len(body))})
}

// deleteFile handles DELETE /api/v1/projects/{id}/files/{path...}: soft
// delete into .trash/<id>/{meta.json,content}; the original is removed
// only after both trash objects land.
func (h *projectFilesHandler) deleteFile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	rel, err := validateHumanFilePath(r.PathValue("path"))
	if err != nil {
		httputil.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if rel == "" {
		httputil.WriteError(w, http.StatusBadRequest, "path is required")
		return
	}
	a, status, msg := h.authorizeProjectFile(r, id, rel, true, false)
	if a == nil {
		httputil.WriteError(w, status, msg)
		return
	}
	key := projectFilesPrefix(id) + rel
	meta, err := h.oss.StatMeta(r.Context(), key)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			httputil.WriteError(w, http.StatusNotFound, "file not found")
			return
		}
		writeProjectStorageError(w, err, http.StatusInternalServerError, "stat file failed")
		return
	}
	data, err := h.oss.GetObject(r.Context(), key)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			httputil.WriteError(w, http.StatusNotFound, "file not found")
			return
		}
		writeProjectStorageError(w, err, http.StatusInternalServerError, "read file failed")
		return
	}
	tid, err := newTrashID()
	if err != nil {
		httputil.WriteError(w, http.StatusInternalServerError, "generate trash id failed")
		return
	}
	trashKey := projectTrashPrefix(id) + tid + "/"
	if err := h.oss.PutObject(r.Context(), trashKey+"content", data); err != nil {
		writeProjectStorageError(w, err, http.StatusInternalServerError, "write trash content failed")
		return
	}
	tmeta := trashMeta{
		Path:      "files/" + rel,
		DeletedAt: time.Now().UTC().Format(time.RFC3339),
		Caller:    a.caller.Username,
		Role:      a.caller.Role,
		Size:      meta.Size,
	}
	tmetaRaw, _ := json.Marshal(tmeta)
	if err := h.oss.PutObject(r.Context(), trashKey+"meta.json", tmetaRaw); err != nil {
		// Roll back the content object so a failed delete never strands a
		// half-entry; the original stays put.
		_ = h.oss.DeleteObject(r.Context(), trashKey+"content")
		writeProjectStorageError(w, err, http.StatusInternalServerError, "write trash meta failed")
		return
	}
	if err := h.oss.DeleteObject(r.Context(), key); err != nil {
		writeProjectStorageError(w, err, http.StatusInternalServerError, "delete file failed")
		return
	}
	h.appendProjectChange(r.Context(), id, humanChangeEntry{Op: "delete", Path: "files/" + rel, Size: meta.Size})
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"path": "files/" + rel, "trashId": tid})
}

// --- Trash ---------------------------------------------------------------

type projectTrashEntry struct {
	ID          string `json:"id"`
	Path        string `json:"path"` // "files/<rel>"
	DeletedAt   string `json:"deletedAt"`
	Caller      string `json:"caller"`
	Size        int64  `json:"size"`
	ContentType string `json:"contentType,omitempty"`
}

// readProjectTrashMeta reads one trash entry's meta.json.
func (h *projectFilesHandler) readProjectTrashMeta(ctx context.Context, projectID, tid string) (*trashMeta, error) {
	data, err := h.oss.GetObject(ctx, projectTrashPrefix(projectID)+tid+"/meta.json")
	if err != nil {
		return nil, err
	}
	var m trashMeta
	if json.Unmarshal(data, &m) != nil {
		return nil, fmt.Errorf("corrupt trash meta for %s", tid)
	}
	return &m, nil
}

// listTrash handles GET /api/v1/projects/{id}/trash: entries whose
// original path is within the caller's grants.
func (h *projectFilesHandler) listTrash(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	a, status, msg := h.authorizeProjectFile(r, id, "", false, false)
	if a == nil {
		httputil.WriteError(w, status, msg)
		return
	}
	entries := make([]projectTrashEntry, 0)
	startAfter := ""
	for {
		infos, next, err := h.oss.ListObjectsRecursive(r.Context(), projectTrashPrefix(id), startAfter, 1000)
		if err != nil {
			writeProjectStorageError(w, err, http.StatusInternalServerError, "list trash failed")
			return
		}
		for _, info := range infos {
			name := strings.TrimPrefix(info.Name, ".trash/")
			if !strings.HasSuffix(name, "/meta.json") {
				continue
			}
			tid := strings.TrimSuffix(name, "/meta.json")
			if !trashIDRegex.MatchString(tid) {
				continue
			}
			m, merr := h.readProjectTrashMeta(r.Context(), id, tid)
			if merr != nil {
				continue
			}
			rel, ok := strings.CutPrefix(m.Path, "files/")
			if !ok || !a.allows(rel, false) {
				continue
			}
			entries = append(entries, projectTrashEntry{
				ID: tid, Path: m.Path, DeletedAt: m.DeletedAt, Caller: m.Caller, Size: m.Size, ContentType: m.ContentType,
			})
		}
		if next == "" {
			break
		}
		startAfter = next
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

// restoreTrash handles POST /api/v1/projects/{id}/trash/{tid}/restore:
// move the entry back to files/<path> (409 when the path exists again).
func (h *projectFilesHandler) restoreTrash(w http.ResponseWriter, r *http.Request) {
	id, tid := r.PathValue("id"), r.PathValue("tid")
	if !trashIDRegex.MatchString(tid) {
		httputil.WriteError(w, http.StatusBadRequest, "invalid trash id")
		return
	}
	m, err := h.readProjectTrashMeta(r.Context(), id, tid)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			httputil.WriteError(w, http.StatusNotFound, "trash entry not found")
			return
		}
		writeProjectStorageError(w, err, http.StatusInternalServerError, "read trash meta failed")
		return
	}
	rel, ok := strings.CutPrefix(m.Path, "files/")
	if !ok || rel == "" {
		httputil.WriteError(w, http.StatusBadRequest, "trash entry has no restorable path")
		return
	}
	if _, err := validateHumanFilePath(rel); err != nil {
		httputil.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, status, msg := h.authorizeProjectFile(r, id, rel, true, false); status != 0 {
		httputil.WriteError(w, status, msg)
		return
	}
	key := projectFilesPrefix(id) + rel
	if err := h.oss.Stat(r.Context(), key); err == nil {
		httputil.WriteError(w, http.StatusConflict, "file already exists")
		return
	} else if !errors.Is(err, os.ErrNotExist) {
		writeProjectStorageError(w, err, http.StatusInternalServerError, "stat file failed")
		return
	}
	data, err := h.oss.GetObject(r.Context(), projectTrashPrefix(id)+tid+"/content")
	if err != nil {
		writeProjectStorageError(w, err, http.StatusInternalServerError, "read trash content failed")
		return
	}
	if err := h.oss.PutObject(r.Context(), key, data); err != nil {
		writeProjectStorageError(w, err, http.StatusInternalServerError, "restore file failed")
		return
	}
	_ = h.oss.DeleteObject(r.Context(), projectTrashPrefix(id)+tid+"/meta.json")
	_ = h.oss.DeleteObject(r.Context(), projectTrashPrefix(id)+tid+"/content")
	h.appendProjectChange(r.Context(), id, humanChangeEntry{Op: "restore", Path: m.Path, Size: int64(len(data)), ETag: md5Hex(data)})
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"path": m.Path, "restored": true})
}

// purgeTrash handles DELETE /api/v1/projects/{id}/trash/{tid}: permanently
// remove a trash entry. Requires write access to the entry's original path.
func (h *projectFilesHandler) purgeTrash(w http.ResponseWriter, r *http.Request) {
	id, tid := r.PathValue("id"), r.PathValue("tid")
	if !trashIDRegex.MatchString(tid) {
		httputil.WriteError(w, http.StatusBadRequest, "invalid trash id")
		return
	}
	m, err := h.readProjectTrashMeta(r.Context(), id, tid)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			httputil.WriteError(w, http.StatusNotFound, "trash entry not found")
			return
		}
		writeProjectStorageError(w, err, http.StatusInternalServerError, "read trash meta failed")
		return
	}
	rel, _ := strings.CutPrefix(m.Path, "files/")
	if _, status, msg := h.authorizeProjectFile(r, id, rel, true, false); status != 0 {
		httputil.WriteError(w, status, msg)
		return
	}
	if err := h.oss.DeleteObject(r.Context(), projectTrashPrefix(id)+tid+"/meta.json"); err != nil {
		writeProjectStorageError(w, err, http.StatusInternalServerError, "purge trash meta failed")
		return
	}
	if err := h.oss.DeleteObject(r.Context(), projectTrashPrefix(id)+tid+"/content"); err != nil {
		writeProjectStorageError(w, err, http.StatusInternalServerError, "purge trash content failed")
		return
	}
	if rel != "" {
		h.appendProjectChange(r.Context(), id, humanChangeEntry{Op: "purge", Path: m.Path, Size: m.Size})
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"purged": true, "trashId": tid})
}

// --- Quota ---------------------------------------------------------------

// projectQuotaConfig is the .control/quota.json body: quotaBytes null (or
// an absent file) means unlimited.
type projectQuotaConfig struct {
	QuotaBytes *int64 `json:"quotaBytes"`
}

func (h *projectFilesHandler) projectQuota(ctx context.Context, projectID string) (int64, bool, error) {
	data, err := h.oss.GetObject(ctx, projectQuotaKey(projectID))
	if errors.Is(err, os.ErrNotExist) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	var cfg projectQuotaConfig
	if json.Unmarshal(data, &cfg) != nil || cfg.QuotaBytes == nil {
		return 0, false, nil
	}
	return *cfg.QuotaBytes, true, nil
}

// projectUsedBytes sums the object sizes under files/ and .trash/ (the
// same walk scope as the human quota: hidden prefixes never count).
func (h *projectFilesHandler) projectUsedBytes(ctx context.Context, projectID string) (int64, error) {
	var total int64
	for _, prefix := range []string{projectFilesPrefix(projectID), projectTrashPrefix(projectID)} {
		startAfter := ""
		for {
			infos, next, err := h.oss.ListObjectsRecursive(ctx, prefix, startAfter, 1000)
			if err != nil {
				return 0, err
			}
			for _, info := range infos {
				total += info.Size
			}
			if next == "" {
				break
			}
			startAfter = next
		}
	}
	return total, nil
}

func (h *projectFilesHandler) getQuota(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, status, msg := h.authorizeProjectFile(r, id, "", false, false); status != 0 {
		httputil.WriteError(w, status, msg)
		return
	}
	used, err := h.projectUsedBytes(r.Context(), id)
	if err != nil {
		writeProjectStorageError(w, err, http.StatusInternalServerError, "compute usage failed")
		return
	}
	quota, set, err := h.projectQuota(r.Context(), id)
	if err != nil {
		writeProjectStorageError(w, err, http.StatusInternalServerError, "read quota failed")
		return
	}
	var quotaBytes *int64
	if set {
		quotaBytes = &quota
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"usedBytes": used, "quotaBytes": quotaBytes})
}

// putQuota handles PUT /api/v1/projects/{id}/quota (owner/admin only).
// Body: {"quotaBytes": N} to set, {"quotaBytes": null} to clear.
func (h *projectFilesHandler) putQuota(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, status, msg := h.authorizeProjectFile(r, id, "", false, true); status != 0 {
		httputil.WriteError(w, status, msg)
		return
	}
	var body struct {
		QuotaBytes *int64 `json:"quotaBytes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httputil.WriteError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if body.QuotaBytes != nil && *body.QuotaBytes < 0 {
		httputil.WriteError(w, http.StatusBadRequest, "quotaBytes must not be negative")
		return
	}
	out, _ := json.Marshal(projectQuotaConfig{QuotaBytes: body.QuotaBytes})
	if err := h.oss.PutObject(r.Context(), projectQuotaKey(id), out); err != nil {
		writeProjectStorageError(w, err, http.StatusInternalServerError, "write quota failed")
		return
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{"quotaBytes": body.QuotaBytes})
}

// --- Change feed ---------------------------------------------------------

func (h *projectFilesHandler) appendProjectChange(ctx context.Context, projectID string, e humanChangeEntry) {
	id, err := newHumanChangeID()
	if err != nil {
		log.FromContext(ctx).Info("warning: project change-log append skipped: could not generate a change id",
			"project", projectID, "op", e.Op, "error", err.Error())
		return
	}
	e.TS = time.Now().UTC().Format(time.RFC3339)
	data, err := json.Marshal(e)
	if err != nil {
		log.FromContext(ctx).Info("warning: project change-log append skipped: could not encode the entry",
			"project", projectID, "op", e.Op, "error", err.Error())
		return
	}
	if err := h.oss.PutObject(ctx, projectChangesPrefix(projectID)+id+".json", data); err != nil {
		log.FromContext(ctx).Info("warning: project change-log append failed; the change is missing from the delta feed",
			"project", projectID, "op", e.Op, "path", e.Path, "error", err.Error())
		return
	}
	h.pruneProjectChanges(ctx, projectID)
}

func (h *projectFilesHandler) pruneProjectChanges(ctx context.Context, projectID string) {
	now := time.Now()
	h.changesPruneMu.Lock()
	if last, ok := h.changesPruneAt[projectID]; ok && now.Sub(last) < humanChangePruneInterval {
		h.changesPruneMu.Unlock()
		return
	}
	h.changesPruneAt[projectID] = now
	h.changesPruneMu.Unlock()

	prefix := projectChangesPrefix(projectID)
	ageCut := fmt.Sprintf("%020d", now.Add(-humanChangeRetentionWindow).UnixNano())
	ids := make([]string, 0)
	startAfter := ""
	for {
		infos, next, err := h.oss.ListObjectsRecursive(ctx, prefix, startAfter, humanChangeDefaultLimit)
		if err != nil {
			log.FromContext(ctx).Info("warning: project change-log retention walk failed",
				"project", projectID, "error", err.Error())
			return
		}
		for i := range infos {
			if id, ok := changeIDFromObjectName(infos[i].Name); ok {
				ids = append(ids, id)
			}
		}
		if next == "" {
			break
		}
		startAfter = next
	}
	dropCount := len(ids) - humanChangeRetentionMax
	if dropCount < 0 {
		dropCount = 0
	}
	for i, id := range ids {
		if i >= dropCount && id[:20] >= ageCut {
			continue
		}
		if err := h.oss.DeleteObject(ctx, prefix+id+".json"); err != nil {
			log.FromContext(ctx).Info("warning: project change-log retention delete failed",
				"project", projectID, "key", prefix+id+".json", "error", err.Error())
		}
	}
}

// fileChanges handles GET /api/v1/projects/{id}/files/changes?since=<cursor>&limit=N,
// the project file area's delta feed (same wire shape as the human feed).
// Entries outside the caller's grants are filtered out, so a scoped team
// only ever sees changes under its workspace_scope.
func (h *projectFilesHandler) fileChanges(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	a, status, msg := h.authorizeProjectFile(r, id, "", false, false)
	if a == nil {
		httputil.WriteError(w, status, msg)
		return
	}
	ctx := r.Context()
	prefix := projectChangesPrefix(id)
	since := r.URL.Query().Get("since")
	cursorID, ok := parseHumanChangeCursor(since)
	if !ok {
		httputil.WriteJSON(w, http.StatusBadRequest, humanFileCursorError{Code: "InvalidCursor"})
		return
	}
	limit := humanChangeDefaultLimit
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			httputil.WriteError(w, http.StatusBadRequest, "invalid limit")
			return
		}
		if n > humanChangeDefaultLimit {
			n = humanChangeDefaultLimit
		}
		limit = n
	}
	if cursorID != "" {
		minID, found, err := h.projectChangesMinID(ctx, prefix)
		if err != nil {
			writeProjectStorageError(w, err, http.StatusInternalServerError, "list change log failed")
			return
		}
		if !found {
			httputil.WriteJSON(w, http.StatusGone, humanFileCursorError{Code: "CursorExpired", Latest: humanChangeCursorPrefix})
			return
		}
		if cursorID < minID {
			httputil.WriteJSON(w, http.StatusGone, humanFileCursorError{
				Code:   "CursorExpired",
				Latest: h.projectChangesLatest(ctx, prefix),
			})
			return
		}
	}
	startAfter := ""
	if cursorID != "" {
		startAfter = prefix + cursorID + ".json"
	}
	items := make([]humanFileChangeItem, 0)
	deleted := make([]string, 0)
	lastID := ""
	stop := false
	for len(items)+len(deleted) < limit && !stop {
		infos, next, err := h.oss.ListObjectsRecursive(ctx, prefix, startAfter, limit)
		if err != nil {
			writeProjectStorageError(w, err, http.StatusInternalServerError, "list change log failed")
			return
		}
		for i := range infos {
			eid, ok := changeIDFromObjectName(infos[i].Name)
			if !ok {
				continue
			}
			data, gerr := h.oss.GetObject(ctx, prefix+infos[i].Name)
			if gerr != nil {
				if errors.Is(gerr, oss.ErrStorageUnavailable) {
					writeStorageUnavailable(w)
					return
				}
				stop = true
				break
			}
			var e humanChangeEntry
			if json.Unmarshal(data, &e) != nil {
				continue
			}
			rel, isFile := strings.CutPrefix(e.Path, "files/")
			if !isFile || !a.allows(rel, false) {
				lastID = eid
				continue
			}
			switch e.Op {
			case "put", "restore":
				items = append(items, humanFileChangeItem{Path: e.Path, Size: e.Size, ETag: e.ETag, Op: e.Op})
			case "delete":
				if e.Path != "" {
					deleted = append(deleted, e.Path)
				}
			}
			lastID = eid
			if len(items)+len(deleted) >= limit {
				break
			}
		}
		if stop || next == "" || len(items)+len(deleted) >= limit {
			break
		}
		startAfter = next
	}
	if lastID == "" {
		httputil.WriteJSON(w, http.StatusOK, humanFileChangesResponse{Items: items, Deleted: deleted, Cursor: since})
		return
	}
	httputil.WriteJSON(w, http.StatusOK, humanFileChangesResponse{Items: items, Deleted: deleted, Cursor: humanChangeCursorPrefix + lastID})
}

func (h *projectFilesHandler) projectChangesMinID(ctx context.Context, prefix string) (string, bool, error) {
	startAfter := ""
	for {
		infos, next, err := h.oss.ListObjectsRecursive(ctx, prefix, startAfter, 100)
		if err != nil {
			return "", false, err
		}
		for i := range infos {
			if id, ok := changeIDFromObjectName(infos[i].Name); ok {
				return id, true, nil
			}
		}
		if next == "" {
			return "", false, nil
		}
		startAfter = next
	}
}

func (h *projectFilesHandler) projectChangesLatest(ctx context.Context, prefix string) string {
	startAfter := ""
	latest := ""
	for {
		infos, next, err := h.oss.ListObjectsRecursive(ctx, prefix, startAfter, humanChangeDefaultLimit)
		if err != nil {
			break
		}
		for i := range infos {
			if id, ok := changeIDFromObjectName(infos[i].Name); ok {
				latest = id
			}
		}
		if next == "" {
			break
		}
		startAfter = next
	}
	return humanChangeCursorPrefix + latest
}

// --- Sync manifest -------------------------------------------------------

// authorizeProjectSync requires a whole-area grant (direct member, admin,
// or a team grant with an empty workspace_scope). Scoped-only callers are
// hidden as 404: the manifest describes the whole area, and a scoped
// caller must not learn whether one exists.
func (h *projectFilesHandler) authorizeProjectSync(r *http.Request, projectID string, isWrite bool) (*projectFileAccess, int, string) {
	a, status, msg := h.resolveProjectGrants(r, projectID)
	if a == nil {
		return nil, status, msg
	}
	if !a.wholeArea() {
		return nil, http.StatusNotFound, "project not found"
	}
	if isWrite && !a.allows("", true) {
		return nil, http.StatusForbidden, "forbidden"
	}
	return a, 0, ""
}

// getSyncManifest handles GET /api/v1/projects/{id}/sync/manifest: the
// stored manifest verbatim with its storage ETag; a missing manifest is
// 404.
func (h *projectFilesHandler) getSyncManifest(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, status, msg := h.authorizeProjectSync(r, id, false); status != 0 {
		httputil.WriteError(w, status, msg)
		return
	}
	key := projectSyncManifestKey(id)
	meta, err := h.oss.StatMeta(r.Context(), key)
	if errors.Is(err, os.ErrNotExist) {
		httputil.WriteError(w, http.StatusNotFound, "manifest not found")
		return
	}
	if err != nil {
		writeProjectStorageError(w, err, http.StatusInternalServerError, "stat manifest failed")
		return
	}
	if inm := r.Header.Get("If-None-Match"); inm != "" && meta.ETag != "" &&
		(inm == "*" || strings.EqualFold(httputil.BareETag(inm), httputil.BareETag(meta.ETag))) {
		w.Header().Set("ETag", meta.ETag)
		w.WriteHeader(http.StatusNotModified)
		return
	}
	data, err := h.oss.GetObject(r.Context(), key)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			httputil.WriteError(w, http.StatusNotFound, "manifest not found")
			return
		}
		writeProjectStorageError(w, err, http.StatusInternalServerError, "read manifest failed")
		return
	}
	if meta.ETag != "" {
		w.Header().Set("ETag", meta.ETag)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

// putSyncManifest handles PUT /api/v1/projects/{id}/sync/manifest: always
// conditional (If-Match <etag>, or If-None-Match: * for the first write),
// generation is server-owned and bumped from the stored base.
func (h *projectFilesHandler) putSyncManifest(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	a, status, msg := h.authorizeProjectSync(r, id, true)
	if a == nil {
		httputil.WriteError(w, status, msg)
		return
	}
	ctx := r.Context()
	key := projectSyncManifestKey(id)
	ifMatch := r.Header.Get("If-Match")
	ifNoneMatch := r.Header.Get("If-None-Match")
	switch {
	case ifMatch == "" && ifNoneMatch == "":
		writeProjectFileCodedError(w, http.StatusBadRequest, "conditional_write_required",
			"a conditional write is required: If-Match <etag>, or If-None-Match: * for a first write")
		return
	case ifMatch != "" && ifNoneMatch != "":
		writeProjectFileCodedError(w, http.StatusBadRequest, "conditional_write_required",
			"exactly one of If-Match and If-None-Match is allowed")
		return
	case ifNoneMatch != "" && ifNoneMatch != "*":
		writeProjectFileCodedError(w, http.StatusBadRequest, "conditional_write_required",
			"If-None-Match only supports *")
		return
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, humanManifestMaxBytes+1))
	if err != nil {
		httputil.WriteError(w, http.StatusInternalServerError, "read request body failed")
		return
	}
	if int64(len(data)) > humanManifestMaxBytes {
		writeProjectFileCodedError(w, http.StatusRequestEntityTooLarge, "manifest_too_large",
			fmt.Sprintf("manifest exceeds the %d byte limit", humanManifestMaxBytes))
		return
	}
	manifest, err := parseSyncManifest(data)
	if err != nil {
		writeProjectFileCodedError(w, http.StatusBadRequest, "invalid_manifest", err.Error())
		return
	}
	var baseGen int64
	if ifMatch != "" {
		meta, merr := h.oss.StatMeta(ctx, key)
		switch {
		case errors.Is(merr, os.ErrNotExist):
			writeProjectFileCodedError(w, http.StatusPreconditionFailed, "etag_mismatch",
				"If-Match failed: the manifest does not exist")
			return
		case merr != nil:
			writeProjectStorageError(w, merr, http.StatusInternalServerError, "stat manifest failed")
			return
		case meta.ETag != "" && !strings.EqualFold(httputil.BareETag(meta.ETag), httputil.BareETag(ifMatch)):
			writeProjectFileCodedError(w, http.StatusPreconditionFailed, "etag_mismatch",
				"If-Match failed: the manifest changed since it was read")
			return
		}
		if old, oerr := h.oss.GetObject(ctx, key); oerr == nil {
			baseGen = storedSyncGeneration(old)
		} else if !errors.Is(oerr, os.ErrNotExist) {
			writeProjectStorageError(w, oerr, http.StatusInternalServerError, "read manifest failed")
			return
		}
	} else {
		if _, merr := h.oss.StatMeta(ctx, key); merr == nil {
			writeProjectFileCodedError(w, http.StatusConflict, "manifest_exists",
				"a manifest already exists; read it and retry with If-Match")
			return
		} else if !errors.Is(merr, os.ErrNotExist) {
			writeProjectStorageError(w, merr, http.StatusInternalServerError, "stat manifest failed")
			return
		}
	}
	manifest.Generation = baseGen + 1
	manifest.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	manifest.UpdatedBy = a.caller.Username
	out, err := json.Marshal(&manifest)
	if err != nil {
		httputil.WriteError(w, http.StatusInternalServerError, "encode manifest failed")
		return
	}
	var werr error
	if ifMatch != "" {
		werr = h.oss.PutObjectIfMatch(ctx, key, out, httputil.BareETag(ifMatch))
	} else {
		werr = h.oss.PutObjectIfAbsent(ctx, key, out)
	}
	if werr != nil {
		if errors.Is(werr, oss.ErrPreconditionFailed) {
			if ifMatch != "" {
				writeProjectFileCodedError(w, http.StatusPreconditionFailed, "etag_mismatch",
					"If-Match failed: the manifest changed since it was read")
			} else {
				writeProjectFileCodedError(w, http.StatusConflict, "manifest_exists",
					"a manifest already exists; read it and retry with If-Match")
			}
			return
		}
		writeProjectStorageError(w, werr, http.StatusInternalServerError, "write manifest failed")
		return
	}
	etag := ""
	if meta, merr := h.oss.StatMeta(ctx, key); merr == nil && meta.ETag != "" {
		etag = meta.ETag
	} else {
		etag = md5Hex(out)
	}
	httputil.WriteJSON(w, http.StatusOK, map[string]any{
		"etag":       etag,
		"generation": manifest.Generation,
		"updatedAt":  manifest.UpdatedAt,
	})
}

// getSyncStatus handles GET /api/v1/projects/{id}/sync/status: the stored
// manifest's summary; a missing manifest is a zero summary with 200.
func (h *projectFilesHandler) getSyncStatus(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, status, msg := h.authorizeProjectSync(r, id, false); status != 0 {
		httputil.WriteError(w, status, msg)
		return
	}
	data, err := h.oss.GetObject(r.Context(), projectSyncManifestKey(id))
	if errors.Is(err, os.ErrNotExist) {
		httputil.WriteJSON(w, http.StatusOK, syncStatus{})
		return
	}
	if err != nil {
		writeProjectStorageError(w, err, http.StatusInternalServerError, "read manifest failed")
		return
	}
	var m syncManifest
	if json.Unmarshal(data, &m) != nil {
		httputil.WriteError(w, http.StatusInternalServerError, "stored manifest is corrupt")
		return
	}
	httputil.WriteJSON(w, http.StatusOK, syncStatus{
		Entries: len(m.Entries), Tombstones: len(m.Tombstones), Generation: m.Generation,
		UpdatedAt: m.UpdatedAt, UpdatedBy: m.UpdatedBy,
	})
}

// writeProjectFileCodedError mirrors writeHumanFileCodedError's stable
// {"code": ..., "message": ...} body for the project file area.
func writeProjectFileCodedError(w http.ResponseWriter, status int, code, message string) {
	httputil.WriteJSON(w, status, map[string]any{"code": code, "message": message})
}

// taskForgeClaims derives signed taskforge claims from the caller. The
// ExternalAgent legs are omitted: upstream has no RoleExternalAgent.
func taskForgeClaims(c *authpkg.CallerIdentity, r *http.Request, audience string) taskforge.Claims {
	actorType := taskforge.ActorHuman
	switch c.Role {
	case authpkg.RoleAdmin:
		actorType = taskforge.ActorSystem
	case authpkg.RoleManager:
		actorType = taskforge.ActorManager
	case authpkg.RoleTeamLeader:
		actorType = taskforge.ActorLeader
	case authpkg.RoleWorker:
		actorType = taskforge.ActorWorker
	}
	actorID := c.WorkerName
	if actorID == "" {
		actorID = c.Username
	}
	if actorID == "" {
		actorID = c.MatrixUserID
	}
	// L2 humans authenticate via Matrix with the multi-team set from the Human
	// CR (accessibleTeams). The claim carries the set in the existing team
	// field (comma-separated) so the service can evaluate the highest project
	// grant across all memberships; single-team humans keep the same one-team
	// value they had before.
	teamID := c.Team
	if teamID == "" && c.Role == authpkg.RoleHuman && len(c.Teams) > 0 {
		teamID = strings.Join(c.Teams, ",")
	}
	projectUID := r.URL.Query().Get("project_uid")
	if projectUID == "" {
		projectUID = r.Header.Get("X-Atf-Project")
	}
	return taskforge.Claims{
		ActorType: actorType, ActorID: actorID, TeamID: teamID,
		OnBehalfOf: c.OnBehalfOf,
		ProjectUID: projectUID, Audience: audience,
		RequestID: r.Header.Get("X-Request-Id"), TraceID: r.Header.Get("X-Trace-Id"),
		IssuedAt: time.Now().Unix(),
		// Privileged-human attestation is for L1 humans ONLY (Human CR
		// permissionLevel 1 = admin). The service-side memory actor policy
		// treats `X-Atf-Human: 1` as L1-equivalent (every anchor); an L2
		// (level 2) or L3 (level 3) human carrying the attestation would
		// bypass the own-human/team/project anchor policy entirely.
		// Levels 2/3 flow as ordinary human actors.
		Human: c.HumanPermissionLevel == 1,
	}
}

