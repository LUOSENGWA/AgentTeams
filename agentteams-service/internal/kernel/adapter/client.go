// Package adapter is the service-side client for the controller internal
// API (58 §5): token-review, provision, deprovision, execution — plus the
// inbound authentication for controller→service calls (RequireInternal).
//
// Wire contract (frozen, 58 §5): Bearer shared token + X-AT-Request-Id +
// X-AT-Timestamp (±5min replay window). The controller implements the
// counterpart endpoints; R1 adds no public controller API.
package adapter

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const (
	// HeaderRequestID / HeaderTimestamp are the internal call metadata
	// (58 §5 鉴权).
	HeaderRequestID  = "X-AT-Request-Id"
	HeaderTimestamp  = "X-AT-Timestamp"
	HeaderReplaySecs = 5 * 60 // ±5min 重放窗（冻结）
)

type Client struct {
	baseURL string
	token   string
	httpc   *http.Client
	now     func() time.Time
	// requestID, when non-empty, is reused for all outbound calls of one
	// logical request (audit correlation).
	requestID string
}

// New builds the controller adapter client. baseURL is the controller
// internal base (e.g. http://127.0.0.1:8080); the client POSTs to
// baseURL + /internal/v1/...
func New(baseURL, token string, hc *http.Client) *Client {
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	return &Client{baseURL: baseURL, token: token, httpc: hc, now: time.Now}
}

// WithRequestID binds one logical request ID for audit correlation.
func (c *Client) WithRequestID(id string) *Client {
	clone := *c
	clone.requestID = id
	return &clone
}

func (c *Client) do(ctx context.Context, method, path string, body any, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("adapter: marshal %s %s: %w", method, path, err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, rd)
	if err != nil {
		return fmt.Errorf("adapter: %s %s: %w", method, path, err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set(HeaderRequestID, c.requestID)
	req.Header.Set(HeaderTimestamp, strconv.FormatInt(c.now().Unix(), 10))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpc.Do(req)
	if err != nil {
		return fmt.Errorf("adapter: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("adapter: read %s %s: %w", method, path, err)
	}
	if resp.StatusCode == http.StatusUnauthorized {
		return ErrUnauthenticated
	}
	if resp.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("adapter: %s %s: upstream %d: %s", method, path, resp.StatusCode, trim(string(data)))
	}
	if out != nil && len(data) > 0 {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("adapter: decode %s %s: %w", method, path, err)
		}
	}
	return nil
}

// TokenReview exchanges a public bearer token for the caller's Claims
// (58 §5; 42 号 claims structure). 401 → ErrUnauthenticated (the service
// surfaces it as the public 401 `unauthenticated`).
func (c *Client) TokenReview(ctx context.Context, token string) (*Claims, error) {
	var claims Claims
	err := c.do(ctx, http.MethodPost, "/internal/v1/token-review", map[string]string{"token": token}, &claims)
	if err != nil {
		return nil, err
	}
	return &claims, nil
}

// Provision asks the controller to (re)execute a worker spec (outbox sink,
// 58 §5). Idempotent on (name, generation).
func (c *Client) Provision(ctx context.Context, name string, generation int64, spec SpecSnapshot) error {
	payload := ProvisionPayload{Name: name, Generation: generation, SpecHash: spec.Hash(), Spec: spec}
	return c.do(ctx, http.MethodPost, "/internal/v1/workers/"+url.PathEscape(name)+"/provision", payload, nil)
}

// Deprovision stops the worker container / revokes credentials (58 §5).
func (c *Client) Deprovision(ctx context.Context, name string, generation int64) error {
	payload := DeprovisionPayload{Name: name, Generation: generation}
	return c.do(ctx, http.MethodPost, "/internal/v1/workers/"+url.PathEscape(name)+"/deprovision", payload, nil)
}

// Execution queries the controller for the live worker state (outbox retry
// decision + get-by-name lazy refresh, 58 §5). 404 → ErrNotFound.
func (c *Client) Execution(ctx context.Context, name string) (*Execution, error) {
	var exec Execution
	err := c.do(ctx, http.MethodGet, "/internal/v1/workers/"+url.PathEscape(name)+"/execution", nil, &exec)
	if err != nil {
		return nil, err
	}
	return &exec, nil
}

func trim(s string) string {
	if len(s) > 256 {
		return s[:256] + "…"
	}
	return s
}
