package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"

	v1beta1 "github.com/agentscope-ai/AgentTeams/agentteams-controller/api/v1beta1"
	athttputil "github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/httputil"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// teamWriteValidationBodyLimit bounds the bodies buffered for validation.
const teamWriteValidationBodyLimit = 1 << 20

// newTeamWriteProxy wraps the service resource proxy so the external-agent
// roster is validated before a Team write is forwarded under the service Team
// write cutover. The service validates the roster shape but cannot see
// ExternalAgent CRs, so a dangling reference would otherwise be stored and
// fail Team reconcile afterwards.
func newTeamWriteProxy(rh *ResourceHandler, rawBase string) http.Handler {
	proxy := newServiceResourceProxy(rawBase)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost && r.Method != http.MethodPut {
			proxy.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, teamWriteValidationBodyLimit))
		if err != nil {
			proxy.ServeHTTP(w, r)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		if msg := rh.validateTeamWriteExternalAgents(r.Context(), r, body); msg != "" {
			athttputil.WriteError(w, http.StatusBadRequest, msg)
			return
		}
		proxy.ServeHTTP(w, r)
	})
}

// validateTeamWriteExternalAgents returns a client-facing error message for an
// invalid externalAgentMembers roster, or "" when the write may proceed. A
// missing roster field is left to the service; malformed bodies are also
// forwarded so the service's own JSON error applies.
func (h *ResourceHandler) validateTeamWriteExternalAgents(ctx context.Context, r *http.Request, body []byte) string {
	var req struct {
		Name                 string                         `json:"name"`
		WorkerMembers        []v1beta1.TeamWorkerRef        `json:"workerMembers"`
		ExternalAgentMembers []v1beta1.TeamExternalAgentRef `json:"externalAgentMembers"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return ""
	}
	if req.ExternalAgentMembers == nil {
		return ""
	}
	teamName := r.PathValue("name")
	if teamName == "" {
		teamName = req.Name
	}
	workers := req.WorkerMembers
	if workers == nil && r.Method == http.MethodPut && teamName != "" {
		// A partial update carries no workerMembers; validate collisions
		// against the stored team.
		var team v1beta1.Team
		if err := h.referenceReader().Get(ctx, client.ObjectKey{Name: teamName, Namespace: h.namespace}, &team); err == nil {
			workers = team.Spec.WorkerMembers
		}
	}
	if err := h.validateTeamExternalAgentMembers(ctx, teamName, req.ExternalAgentMembers, workers); err != nil {
		return err.Error()
	}
	return ""
}
