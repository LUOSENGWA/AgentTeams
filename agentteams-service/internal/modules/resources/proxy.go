package resources

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/adapter"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/audit"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/auth"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/httputil"
)

// maxProxyBody bounds the forwarded request and upstream response bodies.
// The frozen 58 §2 code set has no 413, so an oversized request body is a
// 400 invalid_request.
const maxProxyBody = 8 << 20

// hopByHop are the RFC 7230 hop-by-hop headers dropped on the way out and
// off the way back in.
var hopByHop = map[string]bool{
	"Connection":          true,
	"Keep-Alive":          true,
	"Proxy-Authenticate":  true,
	"Proxy-Authorization": true,
	"Te":                  true,
	"Trailer":             true,
	"Transfer-Encoding":   true,
	"Upgrade":             true,
}

// Proxy transparently forwards the two mutating worker routes (PUT/DELETE,
// D110=A1) to the controller's public API and writes the controller's
// outcome through into res.workers (58 §1.5 write-through).
//
// Transparency contract: the user's Authorization header travels
// unchanged, the controller re-authenticates and re-authorizes with the
// original token, and the upstream status + body are relayed byte-for-byte.
// The only headers the service adds are X-AT-Request-Id (when the client
// sent X-Request-Id) and X-AT-Timestamp (58 §5 metadata, ignored by the
// public face).
type Proxy struct {
	BaseURL string
	Store   Store
	Audit   audit.Sink
	Log     *slog.Logger
	HTTP    *http.Client
	now     func() time.Time
}

// NewProxy builds the forwarder. hc defaults to a 30s-timeout client.
func NewProxy(baseURL string, store Store, sink audit.Sink, log *slog.Logger, hc *http.Client) *Proxy {
	if log == nil {
		log = slog.Default()
	}
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	return &Proxy{BaseURL: baseURL, Store: store, Audit: sink, Log: log, HTTP: hc, now: time.Now}
}

// Update forwards PUT /api/v1/workers/{name}.
func (p *Proxy) Update(w http.ResponseWriter, r *http.Request) {
	p.forward(w, r, http.MethodPut, "proxied_update worker")
}

// Delete forwards DELETE /api/v1/workers/{name}.
func (p *Proxy) Delete(w http.ResponseWriter, r *http.Request) {
	p.forward(w, r, http.MethodDelete, "proxied_delete worker")
}

func (p *Proxy) forward(w http.ResponseWriter, r *http.Request, method, action string) {
	name := r.PathValue("name")
	if name == "" {
		p.deny(w, r, action, http.StatusBadRequest, httputil.CodeInvalidRequest, "worker name is required")
		return
	}

	// Pre-read with a bound (no 413 in the frozen code set).
	body, err := io.ReadAll(io.LimitReader(r.Body, maxProxyBody+1))
	if err != nil {
		p.deny(w, r, action, http.StatusInternalServerError, httputil.CodeInternal, "read request body: "+err.Error())
		return
	}
	if len(body) > maxProxyBody {
		p.deny(w, r, action, http.StatusBadRequest, httputil.CodeInvalidRequest, "request body too large")
		return
	}

	up, err := http.NewRequestWithContext(r.Context(), method, p.BaseURL+r.URL.RequestURI(), bytes.NewReader(body))
	if err != nil {
		p.deny(w, r, action, http.StatusInternalServerError, httputil.CodeInternal, "build upstream request: "+err.Error())
		return
	}
	up.ContentLength = int64(len(body))
	for k, vs := range r.Header {
		if hopByHop[http.CanonicalHeaderKey(k)] {
			continue
		}
		for _, v := range vs {
			up.Header.Add(k, v)
		}
	}
	if rid := httputil.RequestID(r); rid != "" {
		up.Header.Set(adapter.HeaderRequestID, rid)
	}
	up.Header.Set(adapter.HeaderTimestamp, strconv.FormatInt(p.now().Unix(), 10))

	res, err := p.HTTP.Do(up)
	if err != nil {
		// The operation did NOT happen upstream: the client must not
		// retry against the DB (the controller is the source of truth).
		p.deny(w, r, action, http.StatusBadGateway, httputil.CodeUpstreamUnavailable, "controller unreachable")
		return
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxProxyBody+1))
	if err != nil {
		p.deny(w, r, action, http.StatusInternalServerError, httputil.CodeInternal, "read upstream response: "+err.Error())
		return
	}

	// Byte-transparent relay (upstream headers minus hop-by-hop; the
	// Content-Length is recomputed by net/http from the written body).
	for k, vs := range res.Header {
		ck := http.CanonicalHeaderKey(k)
		if hopByHop[ck] || ck == "Content-Length" {
			continue
		}
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(res.StatusCode)
	_, _ = w.Write(data)

	if res.StatusCode >= 400 {
		// Pass-through denial: the DB row is untouched (a 409 includes the
		// controller's team-membership guard). Audited with the action as
		// the deny reason (15 号).
		p.audit(r, action, action)
		return
	}

	// 2xx: best-effort write-through; failures are logged, the relayed
	// response is never altered.
	caller := auth.IdentityFromContext(r.Context())
	switch method {
	case http.MethodPut:
		var resp WorkerResponse
		if len(data) > 0 && json.Unmarshal(data, &resp) == nil {
			// trusted = full-spec response: only admin/manager responses
			// carry the complete collections (a scoped response carries
			// subsets — overwriting would corrupt the stored spec).
			trusted := caller != nil && (caller.Role == auth.RoleAdmin || caller.Role == auth.RoleManager)
			if err := p.Store.UpsertFromResponse(r.Context(), name, &resp, trusted); err != nil {
				p.Log.Warn("write-through upsert failed", "worker", name, "err", err)
			}
		}
	case http.MethodDelete:
		if res.StatusCode == http.StatusNoContent {
			if err := p.Store.SoftDelete(r.Context(), name); err != nil && !errors.Is(err, ErrNotFound) {
				p.Log.Warn("write-through soft-delete failed", "worker", name, "err", err)
			}
		}
	}
}

// deny writes the service-side error (new envelope) and audits it.
func (p *Proxy) deny(w http.ResponseWriter, r *http.Request, action string, status int, code, message string) {
	p.audit(r, action, code)
	httputil.WriteError(w, status, code, message)
}

// audit records one service-side deny decision (best-effort, 15 号).
func (p *Proxy) audit(r *http.Request, action, denyReason string) {
	if p.Audit == nil {
		return
	}
	caller := auth.IdentityFromContext(r.Context())
	ev := audit.Event{
		RequestID:  httputil.RequestID(r),
		Action:     action,
		Decision:   audit.DecisionDeny,
		DenyReason: denyReason,
		Source:     audit.SourceService,
	}
	if caller != nil {
		ev.TokenJTI = caller.TokenJTI
		ev.ActorID = caller.Username
		if caller.Role == auth.RoleWorker {
			ev.ActorType = audit.ActorWorker
		} else {
			ev.ActorType = audit.ActorHuman
		}
	}
	p.Audit.Record(r.Context(), ev)
}
