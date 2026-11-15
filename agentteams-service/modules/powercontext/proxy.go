package powercontext

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/httputil"
)

// ScopeGuard reports whether a PC scope exists in the anchor registry.
type ScopeGuard interface {
	Exists(ctx context.Context, scopeID string) (bool, error)
}

// ActorScopes resolves the PC scope owned by an actor anchor.
type ActorScopes interface {
	ScopeForString(ctx context.Context, anchorType, anchorID string) (string, error)
}

// Proxy forwards a bounded set of internal paths to the PowerContext UDS.
type Proxy struct {
	Socket        string
	ScopeGuard    ScopeGuard
	ActorScopes   ActorScopes
	RequireActor  bool
	Token         string
	Timeout       time.Duration
	MaxBody       int
	MaxResponse   int64
	clientOnce    sync.Once
	client        *http.Client
}

type route struct {
	method, internal, upstream string
}

var proxyRoutes = []route{
	{http.MethodGet, "/internal/v1/mem/scopes", "/v1/scopes"},
	{http.MethodPost, "/internal/v1/mem/scopes", "/v1/scopes"},
	{http.MethodPost, "/internal/v1/mem/search", "/v1/atomic-memory/search"},
	{http.MethodPost, "/internal/v1/mem/context/prepare", "/v1/context/prepare"},
	{http.MethodPost, "/internal/v1/mem/context/bootstrap", "/v1/context/bootstrap"},
	{http.MethodPost, "/internal/v1/mem/work/handoffs/prepare-current", "/v1/work/handoffs/prepare-current"},
	{http.MethodPost, "/internal/v1/mem/work/handoffs/acknowledge", "/v1/work/handoffs/acknowledge"},
	{http.MethodPost, "/internal/v1/mem/work/handoffs/continue", "/v1/handoff/continue"},
}

func routeFor(r *http.Request) *route {
	clean := r.URL.Path
	for i := range proxyRoutes {
		rt := &proxyRoutes[i]
		if rt.method == r.Method && rt.internal == clean {
			return rt
		}
	}
	return nil
}

// upstreamErrorCode maps an upstream non-2xx status into the 11 frozen 58
// error codes so replaced bodies stay contract-stable.
func upstreamErrorCode(status int) string {
	switch {
	case status == http.StatusUnauthorized:
		return httputil.CodeUnauthenticated
	case status == http.StatusForbidden:
		return httputil.CodeForbidden
	case status == http.StatusNotFound:
		return httputil.CodeNotFound
	case status == http.StatusConflict:
		return httputil.CodeAlreadyExists
	case status >= 500:
		return httputil.CodeUpstreamUnavailable
	default:
		return httputil.CodeInvalidRequest
	}
}

// httpClient lazily builds the one shared client (Minor 6): a UDS dialer plus
// a total timeout. Connection failures and in-flight timeouts stay
// distinguishable in Do's error, so the handler can answer 503 vs 504.
func (p *Proxy) httpClient() *http.Client {
	p.clientOnce.Do(func() {
		timeout := p.Timeout
		if timeout <= 0 {
			timeout = 30 * time.Second
		}
		p.client = &http.Client{
			Timeout: timeout,
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					d := net.Dialer{Timeout: 2 * time.Second}
					return d.DialContext(ctx, "unix", p.Socket)
				},
			},
		}
	})
	return p.client
}

func (p *Proxy) Handler() http.Handler {
	return http.HandlerFunc(p.handle)
}

func (p *Proxy) handle(w http.ResponseWriter, r *http.Request) {
	rt := routeFor(r)
	if rt == nil {
		httputil.WriteError(w, http.StatusNotFound, httputil.CodeNotFound, "route not found")
		return
	}
	maxBody := p.MaxBody
	if maxBody <= 0 {
		// Align with the kernel limitBody middleware (1 MiB) so this 413
		// branch is reachable; the kernel already caps larger bodies.
		maxBody = 1 << 20
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, int64(maxBody)+1))
	if err != nil || len(raw) > maxBody {
		httputil.WriteError(w, http.StatusRequestEntityTooLarge, httputil.CodeInvalidRequest,
			"request body exceeds the 1 MiB limit")
		return
	}
	var reqBody map[string]any
	if len(raw) > 0 {
		dec := json.NewDecoder(bytes.NewReader(raw))
		if err := dec.Decode(&reqBody); err != nil {
			httputil.WriteError(w, http.StatusBadRequest, httputil.CodeInvalidRequest, "body must be a JSON object")
			return
		}
	}
	if p.ScopeGuard != nil {
		if _, ok := reqBody["scope_id"]; !ok {
			if rt.upstream != "/v1/scopes" {
				httputil.WriteError(w, http.StatusBadRequest, httputil.CodeInvalidRequest, "scope_id is required")
				return
			}
		} else {
			scope := asString(reqBody["scope_id"])
			if scope == "" {
				httputil.WriteError(w, http.StatusBadRequest, httputil.CodeInvalidRequest, "scope_id is required")
				return
			}
			ok, err := p.ScopeGuard.Exists(r.Context(), scope)
			if err != nil {
				httputil.WriteError(w, http.StatusInternalServerError, httputil.CodeInternal, "scope lookup failed")
				return
			}
			if !ok {
				httputil.WriteError(w, http.StatusForbidden, httputil.CodeForbidden, "scope is not anchored")
				return
			}
		}
	}
	if p.RequireActor {
		actorType := r.Header.Get("X-AT-Actor-Type")
		actorID := r.Header.Get("X-AT-Actor-ID")
		if actorType == "" || actorID == "" {
			httputil.WriteError(w, http.StatusUnauthorized, httputil.CodeUnauthenticated, "actor is required")
			return
		}
		if p.ActorScopes == nil {
			httputil.WriteError(w, http.StatusInternalServerError, httputil.CodeInternal, "actor scopes unavailable")
			return
		}
		scope, err := p.ActorScopes.ScopeForString(r.Context(), actorType, actorID)
		if err != nil || scope == "" {
			httputil.WriteError(w, http.StatusForbidden, httputil.CodeForbidden, "actor is not anchored")
			return
		}
		want := ""
		if v, ok := reqBody["scope_id"]; ok {
			want = asString(v)
		}
		if want == "" {
			want = scope
		}
		if want != scope {
			httputil.WriteError(w, http.StatusForbidden, httputil.CodeForbidden, "actor does not own this scope")
			return
		}
	}
	u, err := url.Parse("http://unix" + rt.upstream)
	if err != nil {
		httputil.WriteError(w, http.StatusInternalServerError, httputil.CodeInternal, "proxy request failed")
		return
	}
	u.RawQuery = r.URL.RawQuery
	body := raw
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		body = nil
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, u.String(), bytes.NewReader(body))
	if err != nil {
		httputil.WriteError(w, http.StatusInternalServerError, httputil.CodeInternal, "proxy request failed")
		return
	}
	if ct := r.Header.Get("Content-Type"); ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	if p.Token != "" {
		req.Header.Set("Authorization", "Bearer "+p.Token)
	}
	resp, err := p.httpClient().Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			httputil.WriteError(w, http.StatusGatewayTimeout, httputil.CodeUpstreamUnavailable, "powercontext timed out")
			return
		}
		// Dial refused / adapter not running: the upstream is absent.
		httputil.WriteError(w, http.StatusServiceUnavailable, httputil.CodeUpstreamUnavailable, "powercontext unavailable")
		return
	}
	defer resp.Body.Close()
	maxResponse := p.MaxResponse
	if maxResponse <= 0 {
		maxResponse = 8 << 20
	}
	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || int64(len(rawResp)) > maxResponse {
		httputil.WriteError(w, http.StatusBadGateway, httputil.CodeUpstreamUnavailable, "powercontext response too large")
		return
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		// 2xx passes through untouched.
		if ct := resp.Header.Get("Content-Type"); ct != "" {
			w.Header().Set("Content-Type", ct)
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(rawResp)
		return
	}
	// Non-2xx upstream bodies are never echoed verbatim: a PC traceback or
	// internal path must not leak through the service face. Keep the upstream
	// status, replace the body with the unified envelope.
	httputil.WriteError(w, resp.StatusCode, upstreamErrorCode(resp.StatusCode), "powercontext upstream error")
}

func asString(v any) string {
	s, _ := v.(string)
	return s
}
