package task

import (
	"net/http"
	"strconv"
)

// createLegacyImport serves POST /imports/legacy.
func (h *Handler) createLegacyImport(w http.ResponseWriter, r *http.Request) {
	if h.ACL != nil && !CallerFromRequest(r).IsAdmin() {
		writeTaskError(w, ErrForbidden)
		return
	}
	var body struct {
		Source     string         `json:"source"`
		Scope      string         `json:"scope"`
		Path       string         `json:"path"`
		SHA256     string         `json:"sha256"`
		DirName    string         `json:"dir_name"`
		ProjectUID string         `json:"project_uid"`
		DryRun     bool           `json:"dry_run"`
		Meta       map[string]any `json:"meta"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeTaskError(w, err)
		return
	}
	rep, err := h.Store.ImportLegacyProject(r.Context(), LegacyImportRequest{
		Source: body.Source, Scope: body.Scope, Path: body.Path, SHA256: body.SHA256,
		DirName: body.DirName, ProjectUID: body.ProjectUID, Meta: body.Meta, DryRun: body.DryRun,
	}, actorOf(r))
	if err != nil {
		writeTaskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

// listLegacyImports serves GET /imports.
func (h *Handler) listLegacyImports(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := h.Store.ListImportBatches(r.Context(), limit)
	if err != nil {
		writeTaskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"batches": list})
}

// getLegacyImport serves GET /imports/{id}.
func (h *Handler) getLegacyImport(w http.ResponseWriter, r *http.Request) {
	b, err := h.Store.GetImportBatch(r.Context(), r.PathValue("id"))
	if err != nil {
		writeTaskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, b)
}

// rollbackLegacyImport serves POST /imports/{id}/rollback.
func (h *Handler) rollbackLegacyImport(w http.ResponseWriter, r *http.Request) {
	if h.ACL != nil && !CallerFromRequest(r).IsAdmin() {
		writeTaskError(w, ErrForbidden)
		return
	}
	id := r.PathValue("id")
	if err := h.Store.RollbackImportBatch(r.Context(), id, actorOf(r)); err != nil {
		writeTaskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"batch_id": id, "status": "rolled_back"})
}
