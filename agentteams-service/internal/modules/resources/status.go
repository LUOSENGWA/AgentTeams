package resources

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/adapter"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/httputil"
)

// statusResult is the POST /internal/v1/workers/status ack. The shape is an
// R1 choice: 58 freezes the per-report semantics (observed-state write-back
// with the out-of-order guard), not the ack container.
type statusResult struct {
	Received int `json:"received"`
	Applied  int `json:"applied"`
}

// WorkerStatus applies controller→service observed-state reports (58 §5 —
// the replacement for the carved-out spec-sync). The body is a single
// StatusReport or an array of them (58 does not freeze the container
// shape). Reports with a generation below the stored one are dropped by
// the store's guard (counted in received, not applied); reports for
// unknown/soft-deleted workers are dropped the same way.
//
// A store error mid-batch answers 500; the already-applied reports keep
// their effect (the controller re-pushes observed state on the next
// heartbeat).
func (h *Handler) WorkerStatus(w http.ResponseWriter, r *http.Request) {
	const action = "apply worker status"
	ctx := r.Context()

	raw, err := io.ReadAll(io.LimitReader(r.Body, maxProxyBody))
	if err != nil {
		h.deny(w, r, action, http.StatusBadRequest, httputil.CodeInvalidRequest, "read request body: "+err.Error())
		return
	}
	reports, err := parseStatusReports(raw)
	if err != nil {
		h.deny(w, r, action, http.StatusBadRequest, httputil.CodeInvalidRequest, "invalid JSON: "+err.Error())
		return
	}

	applied := 0
	for _, rep := range reports {
		ok, err := h.Store.ApplyStatus(ctx, rep)
		if err != nil {
			h.deny(w, r, action, http.StatusInternalServerError, httputil.CodeInternal, "apply worker status: "+err.Error())
			return
		}
		if ok {
			applied++
		}
	}
	httputil.WriteJSON(w, http.StatusOK, statusResult{Received: len(reports), Applied: applied})
}

// parseStatusReports decodes the status body as an array or a single
// object (58 leaves the container shape open).
func parseStatusReports(raw []byte) ([]*adapter.StatusReport, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		var out []*adapter.StatusReport
		if err := json.Unmarshal(trimmed, &out); err != nil {
			return nil, err
		}
		return out, nil
	}
	var one adapter.StatusReport
	if err := json.Unmarshal(trimmed, &one); err != nil {
		return nil, err
	}
	return []*adapter.StatusReport{&one}, nil
}
