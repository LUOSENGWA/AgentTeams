package task

import (
	"errors"
	"net/http"
	"strings"
)

// createTaskCheckpoint serves POST /tasks/{id}/checkpoints.
func (h *Handler) createTaskCheckpoint(w http.ResponseWriter, r *http.Request) {
	if err := h.authorizeTask(r.Context(), r, r.PathValue("id"), true); err != nil {
		writeTaskError(w, err)
		return
	}
	var body struct {
		Kind string `json:"kind"`
		Name string `json:"name"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeBody(r, &body); err != nil {
			writeTaskError(w, err)
			return
		}
	}
	cp, err := h.Store.CreateCheckpoint(r.Context(), r.PathValue("id"), body.Kind, body.Name, actorOf(r))
	if err != nil {
		writeTaskError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"checkpoint_id": cp.CheckpointID, "seq": cp.Seq, "kind": cp.Kind, "name": cp.Name, "state_hash": cp.StateHash, "created_at": cp.CreatedAt})
}

// getTaskCheckpoint serves GET /tasks/{id}/checkpoints/{cid}.
func (h *Handler) getTaskCheckpoint(w http.ResponseWriter, r *http.Request) {
	cp, err := h.Store.GetCheckpoint(r.Context(), r.PathValue("id"), r.PathValue("cid"))
	if err != nil {
		writeTaskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"checkpoint_id": cp.CheckpointID, "seq": cp.Seq, "kind": cp.Kind, "name": cp.Name, "state_hash": cp.StateHash, "state": cp.State, "pinned": cp.Pinned, "created_at": cp.CreatedAt})
}

// restoreTaskCheckpoint serves POST /tasks/{id}/checkpoints/{cid}:restore.
// The wildcard captures the ":restore" suffix (canonical 21/26 path form).
func (h *Handler) restoreTaskCheckpoint(w http.ResponseWriter, r *http.Request) {
	if err := h.authorizeTask(r.Context(), r, r.PathValue("id"), true); err != nil {
		writeTaskError(w, err)
		return
	}
	cpid := strings.TrimSuffix(r.PathValue("cid"), ":restore")
	if cpid == r.PathValue("cid") {
		writeTaskError(w, errors.New("task: use /tasks/{id}/checkpoints/{cid}:restore"))
		return
	}
	var body struct {
		DryRun     bool   `json:"dry_run"`
		ApprovalID string `json:"approval_id"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeBody(r, &body); err != nil {
			writeTaskError(w, err)
			return
		}
	}
	diff, t, err := h.Store.RestoreCheckpoint(r.Context(), r.PathValue("id"), cpid, body.ApprovalID, body.DryRun, actorOf(r))
	if err != nil {
		writeTaskError(w, err)
		return
	}
	if body.DryRun {
		writeJSON(w, http.StatusOK, diff)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"restore": diff, "task": toView(t)})
}
