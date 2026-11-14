package task

import (
	"encoding/json"
	"net/http"
	"strconv"
)

// createLoop serves POST /loops.
func (h *Handler) createLoop(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TeamUID        string          `json:"team_uid"`
		ProjectUID     string          `json:"project_uid"`
		Name           string          `json:"name"`
		Goal           string          `json:"goal"`
		Trigger        json.RawMessage `json:"trigger"`
		MaxIterations  int             `json:"max_iterations"`
		MaxHumanTouch  int             `json:"max_human_touch"`
		MinIntervalSec int             `json:"min_interval_seconds"`
		MaxIntervalSec int             `json:"max_interval_seconds"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeTaskError(w, err)
		return
	}
	if err := h.authorizeProject(r.Context(), r, body.ProjectUID, true); err != nil {
		writeTaskError(w, err)
		return
	}
	l, err := h.Store.CreateLoop(r.Context(), &Loop{
		TeamUID: body.TeamUID, ProjectUID: body.ProjectUID, Name: body.Name, Goal: body.Goal,
		Trigger: body.Trigger, MaxIterations: body.MaxIterations, MaxHumanTouch: body.MaxHumanTouch,
		MinIntervalSec: body.MinIntervalSec, MaxIntervalSec: body.MaxIntervalSec,
	}, actorOf(r))
	if err != nil {
		writeTaskError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, toLoopView(l))
}

// loopAction serves POST /loops/{id}/{action}.
func (h *Handler) loopAction(w http.ResponseWriter, r *http.Request, action string) {
	var body struct {
		Source string `json:"source"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeBody(r, &body); err != nil {
			writeTaskError(w, err)
			return
		}
	}
	if h.ACL != nil {
		cur, err := h.Store.GetLoop(r.Context(), r.PathValue("id"))
		if err != nil {
			writeTaskError(w, err)
			return
		}
		if err := h.authorizeProject(r.Context(), r, cur.ProjectUID, true); err != nil {
			writeTaskError(w, err)
			return
		}
	}
	l, err := h.Store.LoopAction(r.Context(), r.PathValue("id"), action, body.Source)
	if err != nil {
		writeTaskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toLoopView(l))
}

// triggerLoop serves POST /loops/{id}/trigger (manual occurrence).
func (h *Handler) triggerLoop(w http.ResponseWriter, r *http.Request) {
	l, err := h.Store.GetLoop(r.Context(), r.PathValue("id"))
	if err != nil {
		writeTaskError(w, err)
		return
	}
	if err := h.authorizeProject(r.Context(), r, l.ProjectUID, true); err != nil {
		writeTaskError(w, err)
		return
	}
	now := h.Store.now()
	occ, created, err := h.Store.CreateOccurrence(r.Context(), l.ID, "manual", now, now, "pending", now)
	if err != nil {
		writeTaskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"occurrence": toOccurrenceView(occ), "created": created})
}

// listLoopOccurrences serves GET /loops/{id}/occurrences.
func (h *Handler) listLoopOccurrences(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := h.Store.ListOccurrences(r.Context(), r.PathValue("id"), r.URL.Query().Get("status"), limit)
	if err != nil {
		writeTaskError(w, err)
		return
	}
	out := make([]map[string]any, 0, len(list))
	for _, o := range list {
		out = append(out, toOccurrenceView(o))
	}
	writeJSON(w, http.StatusOK, map[string]any{"occurrences": out})
}

// listLoopIterations serves GET /loops/{id}/iterations.
func (h *Handler) listLoopIterations(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := h.Store.ListIterations(r.Context(), r.PathValue("id"), limit)
	if err != nil {
		writeTaskError(w, err)
		return
	}
	out := make([]map[string]any, 0, len(list))
	for _, it := range list {
		out = append(out, map[string]any{
			"id": it.ID, "loop_id": it.LoopID, "occurrence_id": it.OccurrenceID, "n": it.N,
			"status": it.Status, "dispatch_ref": it.DispatchRef, "next_action": it.NextAction,
			"kick_state": it.KickState, "created_at": it.CreatedAt, "updated_at": it.UpdatedAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"iterations": out})
}

// getOccurrence serves GET /occurrences/{id}.
func (h *Handler) getOccurrence(w http.ResponseWriter, r *http.Request) {
	o, err := h.Store.GetOccurrence(r.Context(), r.PathValue("id"))
	if err != nil {
		writeTaskError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toOccurrenceView(o))
}

func toOccurrenceView(o *Occurrence) map[string]any {
	return map[string]any{
		"id": o.ID, "loop_id": o.LoopID, "trigger_kind": o.TriggerKind,
		"window_start": o.WindowStart, "window_end": o.WindowEnd, "status": o.Status,
		"attempt": o.Attempt, "created_at": o.CreatedAt, "updated_at": o.UpdatedAt,
	}
}
