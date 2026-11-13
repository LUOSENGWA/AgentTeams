package resources

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/httputil"
)

// TeamWriter is the write-through sink of the teams proxy: upsert a team from
// the controller's TeamResponse, or record a deletion tombstone.
type TeamWriter interface {
	UpsertTeamFromResponse(ctx context.Context, resp TeamResponse) error
	MarkTeamDeleted(ctx context.Context, slug string) error
}

// TeamProxy forwards teams create/update/delete to the controller and mirrors
// the outcome into res.teams/projection (D110 A1, R2-5a). The response bytes
// are always the controller's.
type TeamProxy struct {
	Store         TeamWriter
	ControllerURL string
	Client        *http.Client
	Log           *slog.Logger
}

// CreateHTTP mounts POST /api/v1/teams.
func (p *TeamProxy) CreateHTTP() http.Handler { return http.HandlerFunc(p.handleWrite) }

// UpdateHTTP mounts PUT /api/v1/teams/{name}.
func (p *TeamProxy) UpdateHTTP() http.Handler { return http.HandlerFunc(p.handleWrite) }

// DeleteHTTP mounts DELETE /api/v1/teams/{name}.
func (p *TeamProxy) DeleteHTTP() http.Handler { return http.HandlerFunc(p.handleDelete) }

func (p *TeamProxy) handleWrite(w http.ResponseWriter, r *http.Request) {
	up, ok := p.forward(w, r)
	if !ok {
		return
	}
	if up.status >= 200 && up.status <= 299 {
		var resp TeamResponse
		if err := json.Unmarshal(up.body, &resp); err != nil || resp.Name == "" {
			p.logger().Warn("team proxy: cannot decode controller response; read path may be stale",
				"status", up.status, "err", err, "request_id", requestID(r))
		} else if err := p.Store.UpsertTeamFromResponse(r.Context(), resp); err != nil {
			p.logger().Warn("team proxy: write-through failed; read path may be stale",
				"team", resp.Name, "err", err, "request_id", requestID(r))
		}
	}
	writeUpstream(w, up)
}

func (p *TeamProxy) handleDelete(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == "" {
		httputil.WriteError(w, http.StatusBadRequest, httputil.CodeInvalidName, "team name is required")
		return
	}
	up, ok := p.forward(w, r)
	if !ok {
		return
	}
	if up.status == http.StatusNoContent || up.status == http.StatusNotFound {
		if err := p.Store.MarkTeamDeleted(r.Context(), name); err != nil {
			p.logger().Warn("team proxy: tombstone failed; deleted team may still list",
				"team", name, "err", err, "request_id", requestID(r))
		}
	}
	writeUpstream(w, up)
}

// forward streams the inbound request to the controller and buffers the
// bounded response. On transport failure it writes the frozen 502 envelope.
func (p *TeamProxy) forward(w http.ResponseWriter, r *http.Request) (*upstreamResponse, bool) {
	if p.ControllerURL == "" {
		writeUpstreamUnavailable(w, "controller unavailable")
		return nil, false
	}
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	}
	target := strings.TrimRight(p.ControllerURL, "/") + r.URL.RequestURI()
	req, err := http.NewRequestWithContext(r.Context(), r.Method, target, r.Body)
	if err != nil {
		p.logger().Error("team proxy: build controller request", "err", err, "request_id", requestID(r))
		writeUpstreamUnavailable(w, "controller unavailable")
		return nil, false
	}
	if r.ContentLength >= 0 {
		req.ContentLength = r.ContentLength
	}
	for _, h := range proxyRequestHeaders {
		if v := r.Header.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	if id := requestID(r); id != "" {
		req.Header.Set(proxyRequestIDHeader, id)
	}
	client := p.Client
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		p.logger().Warn("team proxy: controller request failed", "err", err, "request_id", requestID(r))
		writeUpstreamUnavailable(w, "controller unavailable")
		return nil, false
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, proxyMaxResponseBytes+1))
	if err != nil {
		p.logger().Warn("team proxy: read controller response", "err", err, "request_id", requestID(r))
		writeUpstreamUnavailable(w, "controller unavailable")
		return nil, false
	}
	if len(body) > proxyMaxResponseBytes {
		writeUpstreamUnavailable(w, "controller response too large")
		return nil, false
	}
	return &upstreamResponse{status: resp.StatusCode, header: resp.Header.Clone(), body: body}, true
}

func (p *TeamProxy) logger() *slog.Logger {
	if p.Log != nil {
		return p.Log
	}
	return slog.Default()
}

// UpsertTeamFromResponse rebuilds the projection from the controller
// TeamResponse. Fields the response does not carry (crd_uid, peerMentions,
// channelPolicy) stay empty; a later CR import can fill them.
func (s *SQLStore) UpsertTeamFromResponse(ctx context.Context, resp TeamResponse) error {
	if resp.Name == "" {
		return fmt.Errorf("resources: upsert team: empty name")
	}
	doc := teamDocumentFromResponse(resp)
	raw, err := json.Marshal(doc)
	if err != nil {
		return fmt.Errorf("resources: encode team %q: %w", resp.Name, err)
	}
	_, _, err = s.importTeam(ctx, raw, s.now())
	if err != nil {
		return fmt.Errorf("resources: upsert team %q: %w", resp.Name, err)
	}
	return nil
}

// MarkTeamDeleted records the tombstone that hides a controller-deleted team
// from the read path. An unknown team is a no-op (the controller may know a
// team this service never imported).
func (s *SQLStore) MarkTeamDeleted(ctx context.Context, slug string) error {
	now := s.now()
	return s.withTx(ctx, func(tx *sql.Tx) error {
		var uid string
		err := tx.QueryRowContext(ctx, "SELECT team_uid FROM teams WHERE team_slug = ? FOR UPDATE", slug).Scan(&uid)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("resources: lock team %q for delete: %w", slug, err)
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO team_deletions (team_uid, deleted_at, reason) VALUES (?, ?, 'controller') "+
				"ON DUPLICATE KEY UPDATE deleted_at = VALUES(deleted_at), reason = VALUES(reason)",
			uid, now); err != nil {
			return fmt.Errorf("resources: tombstone team %q: %w", slug, err)
		}
		return nil
	})
}

// teamDocumentFromResponse reconstructs the projection document from a
// controller TeamResponse. The response carries every field the read API
// renders; CR-only fields not in the response are left empty.
func teamDocumentFromResponse(resp TeamResponse) TeamDocument {
	var doc TeamDocument
	doc.Metadata.Name = resp.Name
	doc.Spec = TeamSpec{
		Description:                  resp.Description,
		TeamName:                     resp.TeamName,
		Admin:                        resp.Admin,
		HumanMembers:                 resp.HumanMembers,
		WorkerMembers:                resp.WorkerMembers,
		HeartbeatEvery:               resp.HeartbeatEvery,
		SubagentModel:                resp.SubagentModel,
		LlmStreamFirstContentTimeout: resp.LlmStreamFirstContentTimeout,
		LlmStreamIdleTimeout:         resp.LlmStreamIdleTimeout,
		LlmMaxRetries:                resp.LlmMaxRetries,
		LlmBackoffBase:               resp.LlmBackoffBase,
		LlmBackoffCap:                resp.LlmBackoffCap,
		LlmMaxConcurrent:             resp.LlmMaxConcurrent,
		LlmMaxQpm:                    resp.LlmMaxQpm,
		LlmRateLimitPause:            resp.LlmRateLimitPause,
		LlmRateLimitJitter:           resp.LlmRateLimitJitter,
		LlmAcquireTimeout:            resp.LlmAcquireTimeout,
	}
	doc.Status = TeamStatus{
		Phase:          resp.Phase,
		TeamRoomID:     resp.TeamRoomID,
		LeaderDMRoomID: resp.LeaderDMRoomID,
		LeaderReady:    resp.LeaderReady,
		ReadyWorkers:   resp.ReadyWorkers,
		TotalWorkers:   resp.TotalWorkers,
		Message:        resp.Message,
	}
	for name, ports := range resp.WorkerExposedPorts {
		ms := TeamMemberStatus{Name: name}
		for _, p := range ports {
			ms.ExposedPorts = append(ms.ExposedPorts, ExposedPortStatus(p))
		}
		doc.Status.Members = append(doc.Status.Members, ms)
	}
	return doc
}
