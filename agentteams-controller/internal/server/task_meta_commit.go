package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"reflect"
	"strings"

	v1beta1 "github.com/agentscope-ai/AgentTeams/agentteams-controller/api/v1beta1"
	authpkg "github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/auth"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/httputil"
	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/taskforge"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Task meta read surface (#1471 read half, follow-up to the project meta
// commit of #1402).
//
// The task meta conditional commit endpoint (PutTaskMeta) was removed in
// U4-4: the task module is the write authority, and the worker/leader
// actions that used to commit the whole task record (submit/ack/report/
// request_attention and the Controller's CancelTask) run through the task
// module now. The read endpoint keeps the legacy meta object as fallback,
// and resolveTaskMetaCommitKey stays for the worker recovery fence
// (UpdateExecution), which still verifies against the stored record.

// taskMetaCommitMaxBytes bounds the commit body. A task meta carries the
// result fence, the continuity block and the capped transition history; it
// is far smaller than the project meta; the same 1 MiB ceiling
// bounds the remaining commit-adjacent surfaces (execution fence).
const taskMetaCommitMaxBytes = 1 << 20

// the Go project workflow (isTerminalTaskStatus and the completion math) and
// the TeamHarness transition table compare with ==, so any other spelling
// would persist a state no reader interprets as the writer meant.
var canonicalTaskStatuses = map[string]struct{}{
	"planned":     {},
	"prepared":    {},
	"assigned":    {},
	"in_progress": {},
	"submitted":   {},
	"completed":   {},
	"revision":    {},
	"blocked":     {},
	"cancelled":   {},
}

// read-modify-write batch as status=cancelled. A cancelled task is terminal,
// so a later commit may keep them but never change or drop them.
var taskCancellationFields = []string{
	"cancel_reason",
	"cancelled_at",
	"replacement_task_id",
}

// rawJSONField walks a JSON object by exact key path and returns the raw
// value. It is used for byte-identical comparisons of values this endpoint
// protects (cancellation fields, the resolved continuation).
func rawJSONField(meta []byte, keys ...string) (json.RawMessage, bool) {
	var current json.RawMessage = meta
	for _, key := range keys {
		if len(current) == 0 {
			return nil, false
		}
		var object map[string]json.RawMessage
		if err := json.Unmarshal(current, &object); err != nil {
			return nil, false
		}
		value, ok := object[key]
		if !ok {
			return nil, false
		}
		current = value
	}
	return current, true
}

// sameJSONValue reports whether two raw JSON values are semantically equal
// (key order and whitespace do not matter).
func sameJSONValue(a, b json.RawMessage) bool {
	var values [2]any
	for i, raw := range []json.RawMessage{a, b} {
		if !json.Valid(raw) {
			return false
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		// Keep large integers distinct when comparing authority fields.
		decoder.UseNumber()
		if err := decoder.Decode(&values[i]); err != nil {
			return false
		}
	}
	return reflect.DeepEqual(values[0], values[1])
}

// resolveTaskMetaCommitKey resolves {id} (plus an optional ?team= qualifier)
// to the stored task meta key. Task ids are project-scoped in the runtime but
// the object store keeps them per team, so the same id can exist in two
// teams; an ambiguous id is a 409 with the ?team= hint (same rule as the
// project endpoints).
func (h *ProjectHandler) resolveTaskMetaCommitKey(
	w http.ResponseWriter, r *http.Request, taskID string,
) (key string, team string, ok bool) {
	ctx := r.Context()
	caller := authpkg.CallerFromContext(ctx)
	teamFilter := strings.TrimSpace(r.URL.Query().Get("team"))

	prefixes, crToEffective, err := h.taskMetaPrefixes(ctx)
	if err != nil {
		writeK8sError(w, "resolve task prefixes", err)
		return "", "", false
	}
	type hit struct {
		key  string
		team string
	}
	var hits []hit
	for _, candidate := range prefixes {
		candidateKey := candidate + taskID + "/meta.json"
		if _, err := h.oss.StatMeta(ctx, candidateKey); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			writeError(w, http.StatusInternalServerError, "stat task meta: "+err.Error())
			return "", "", false
		}
		hits = append(hits, hit{key: candidateKey, team: candidateTeam(candidate)})
	}
	if teamFilter != "" {
		filtered := hits[:0]
		for _, candidate := range hits {
			if candidate.team == teamFilter {
				filtered = append(filtered, candidate)
			}
		}
		hits = filtered
	}
	switch len(hits) {
	case 0:
		writeError(w, http.StatusNotFound, "task not found")
		return "", "", false
	case 1:
	default:
		httputil.WriteJSON(w, http.StatusConflict, struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}{Code: "ambiguous_task", Message: "task id exists in several teams; pass ?team=<team>"})
		return "", "", false
	}
	key, team = hits[0].key, hits[0].team

	// Access boundary. The middleware cannot resolve task -> team (the
	// resource name carries only the id), so the handler is the real check:
	// a worker may commit only its own team's task; team leaders and L2
	// humans only tasks of a team they can access (404, never 403, so the
	// existence of another team's task is not probeable); admin/manager have
	// full access.
	if caller != nil {
		switch caller.Role {
		case authpkg.RoleWorker:
			if !callerMatchesStorageTeam(caller, team, crToEffective) {
				writeError(w, http.StatusForbidden, "worker can only commit the meta of a task in its own team")
				return "", "", false
			}
		case authpkg.RoleTeamLeader, authpkg.RoleHuman:
			if err := h.checkProjectAccess(caller, team, crToEffective); err != nil {
				if _, denied := err.(*accessDeniedError); denied {
					writeError(w, http.StatusNotFound, "task not found")
					return "", "", false
				}
				writeError(w, http.StatusForbidden, err.Error())
				return "", "", false
			}
		}
	}
	return key, team, true
}

// taskMetaPrefixes lists the task storage prefixes (per team, plus the
// standalone/global scope) and the CR -> effective team map used by the
// scoped access check.
func (h *ProjectHandler) taskMetaPrefixes(ctx context.Context) ([]string, map[string]string, error) {
	var teams v1beta1.TeamList
	if err := h.client.List(ctx, &teams, client.InNamespace(h.namespace)); err != nil {
		return nil, nil, err
	}
	prefixes := make([]string, 0, len(teams.Items))
	crToEffective := make(map[string]string, len(teams.Items))
	seen := map[string]bool{}
	for i := range teams.Items {
		effective := teams.Items[i].Spec.EffectiveTeamName(teams.Items[i].Name)
		crToEffective[teams.Items[i].Name] = effective
		for _, name := range []string{effective, teams.Items[i].Name} {
			prefix := "teams/" + name + "/shared/tasks/"
			if !seen[prefix] {
				seen[prefix] = true
				prefixes = append(prefixes, prefix)
			}
		}
	}
	prefixes = append(prefixes, "shared/tasks/")
	return prefixes, crToEffective, nil
}

// candidateTeam extracts the team segment from a task prefix
// ("teams/<team>/shared/tasks/" -> "<team>"; the global "shared/tasks/" -> "").
func candidateTeam(prefix string) string {
	trimmed := strings.TrimPrefix(prefix, "teams/")
	if trimmed == prefix {
		return ""
	}
	if idx := strings.Index(trimmed, "/"); idx >= 0 {
		return trimmed[:idx]
	}
	return trimmed
}

// GetTaskMeta serves GET /api/v1/tasks/{id}/meta: the stored task meta.json
// verbatim plus its ETag — the read half of the conditional commit pair
// (PutTaskMeta requires that ETag as If-Match, or If-None-Match:* to create).
// Task ids are project-scoped in the runtime and stored per team, so an id
// present in two teams is 409 with the ?team= hint (same rule as the commit).
func (h *ProjectHandler) GetTaskMeta(w http.ResponseWriter, r *http.Request) {
	taskID := strings.TrimSpace(r.PathValue("id"))
	if taskID == "" {
		writeError(w, http.StatusBadRequest, "task id is required")
		return
	}
	// U4-3 meta cutover (task detail): the service row is authoritative when
	// the reader is installed; the service gates the read on the caller's
	// claims (denied reads stay 403; hidden 404), so trying it first does not
	// bypass the team-scoped 404 hiding. A 404/5xx falls back to the legacy
	// meta.json, whose resolver re-applies the access boundary below.
	metaSource := false
	if h.taskForgeReader != nil {
		if caller := authpkg.CallerFromContext(r.Context()); caller != nil {
			ctx := taskforge.WithClaims(r.Context(), taskForgeClaims(caller, r, h.taskForgeClaimsAudience))
			svc, rerr := h.taskForgeReader.GetTaskMeta(ctx, taskID)
			if rerr == nil {
				etag := contentETag(svc)
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.Header().Set("ETag", etag)
				w.Header().Set("X-Workflow-Source", "service")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(svc)
				return
			}
			if !errors.Is(rerr, taskforge.ErrNotFound) {
				slog.Warn("U4-3 meta cutover: task service read failed; falling back to OSS meta", "task", taskID, "err", rerr)
			}
			metaSource = true
		}
	}
	key, _, ok := h.resolveTaskMetaCommitKey(w, r, taskID)
	if !ok {
		return
	}
	if metaSource {
		w.Header().Set("X-Workflow-Source", "meta")
	}
	data, err := h.oss.GetObject(r.Context(), key)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "read task meta: "+err.Error())
		return
	}
	// Bind the version to these bytes; a later StatMeta can observe a
	// concurrent write and incorrectly authorize committing the old body.
	etag := contentETag(data)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("ETag", etag)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}
