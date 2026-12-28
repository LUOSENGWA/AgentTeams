package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

// SessClient is the controller ingress for the session plane: it calls the
// service's /internal/v1/sessions face with the shared internal bearer plus
// X-AT-Timestamp / X-AT-Request-Id (httpapi.InternalAuth). It never falls
// back to a local store: a transport or non-2xx answer is an error, so the
// controller cannot claim a second session authority. Public routes are not
// mounted yet (caller ACL enforcement is pending); callers of this client
// must authorize the caller themselves before invoking it.
type SessClient struct {
	baseURL string
	token   string
	client  *http.Client
	now     func() time.Time
	seq     atomic.Int64
}

func NewSessClient(serviceURL, token string) *SessClient {
	return &SessClient{
		baseURL: strings.TrimRight(strings.TrimSpace(serviceURL), "/"),
		token:   strings.TrimSpace(token),
		client:  &http.Client{Timeout: 15 * time.Second},
		now:     time.Now,
	}
}

func (c *SessClient) requestID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("sess-%d-%s", c.seq.Add(1), hex.EncodeToString(b[:]))
}

func (c *SessClient) do(ctx context.Context, method, path string, query url.Values, body any) ([]byte, error) {
	if c.baseURL == "" || c.token == "" {
		return nil, fmt.Errorf("session plane service backend is not configured (service URL and internal token are required)")
	}
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encode session request: %w", err)
		}
		reader = bytes.NewReader(raw)
	}
	target := c.baseURL + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, fmt.Errorf("build session request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("X-AT-Timestamp", c.now().UTC().Format(time.RFC3339))
	req.Header.Set("X-AT-Request-Id", c.requestID())
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("session service request: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("read session service response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("session service %s %s: HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return raw, nil
}

// CreateSession starts (idempotently) a session on the service.
func (c *SessClient) CreateSession(ctx context.Context, body any) (json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodPost, "/internal/v1/sessions", nil, body)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

// GetSession reads session metadata.
func (c *SessClient) GetSession(ctx context.Context, sessionID string) (json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodGet, "/internal/v1/sessions/"+url.PathEscape(sessionID), nil, nil)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

// AppendEvents appends one canonical batch.
func (c *SessClient) AppendEvents(ctx context.Context, sessionID string, body any) (json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodPost, "/internal/v1/sessions/"+url.PathEscape(sessionID)+"/events", nil, body)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

// EndSession ends a session.
func (c *SessClient) EndSession(ctx context.Context, sessionID string, body any) (json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodPost, "/internal/v1/sessions/"+url.PathEscape(sessionID)+"/end", nil, body)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

// ListEvents lists events after a seq cursor.
func (c *SessClient) ListEvents(ctx context.Context, sessionID string, afterSeq int64, limit int) (json.RawMessage, error) {
	q := url.Values{}
	if afterSeq > 0 {
		q.Set("after_seq", fmt.Sprintf("%d", afterSeq))
	}
	if limit > 0 {
		q.Set("limit", fmt.Sprintf("%d", limit))
	}
	raw, err := c.do(ctx, http.MethodGet, "/internal/v1/sessions/"+url.PathEscape(sessionID)+"/events", q, nil)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

// CreateHandoff persists a prepared cross-runtime handoff (resume manifest
// pinned to the boundary) on the service.
func (c *SessClient) CreateHandoff(ctx context.Context, sessionID string, body any) (json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodPost, "/internal/v1/sessions/"+url.PathEscape(sessionID)+"/handoffs", nil, body)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

// ListHandoffs lists a session's handoffs in creation order.
func (c *SessClient) ListHandoffs(ctx context.Context, sessionID string) (json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodGet, "/internal/v1/sessions/"+url.PathEscape(sessionID)+"/handoffs", nil, nil)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

// GetHandoff reads one handoff.
func (c *SessClient) GetHandoff(ctx context.Context, sessionID, handoffID string) (json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodGet, "/internal/v1/sessions/"+url.PathEscape(sessionID)+"/handoffs/"+url.PathEscape(handoffID), nil, nil)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

// TransitionHandoff advances one handoff by one state-machine step.
func (c *SessClient) TransitionHandoff(ctx context.Context, sessionID, handoffID string, body any) (json.RawMessage, error) {
	raw, err := c.do(ctx, http.MethodPost, "/internal/v1/sessions/"+url.PathEscape(sessionID)+"/handoffs/"+url.PathEscape(handoffID)+"/transition", nil, body)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

// Export fetches the deterministic JSONL export + manifest.
func (c *SessClient) Export(ctx context.Context, sessionID string, fromSeq, toSeq int64) (json.RawMessage, error) {
	q := url.Values{}
	if fromSeq > 0 {
		q.Set("from_seq", fmt.Sprintf("%d", fromSeq))
	}
	if toSeq > 0 {
		q.Set("to_seq", fmt.Sprintf("%d", toSeq))
	}
	raw, err := c.do(ctx, http.MethodGet, "/internal/v1/sessions/"+url.PathEscape(sessionID)+"/export", q, nil)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}
