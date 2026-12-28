package innetwork

import (
	"context"
	"net/http"
	"strings"
	"time"
)

// Health states for the optional in-network GET /health probe. The
// design (ATHP decision record §8.1) requires that an unreachable
// in-network agent reports unknown, never ok.
const (
	HealthOK      = "ok"
	HealthUnknown = "unknown"
)

// ProbeHealth probes baseURL + "/health" with the given client (nil
// means a default client with a 5s timeout). Only an HTTP 200 is ok;
// any transport error, timeout, or non-200 status is unknown. The
// probe is optional: hosts that do not implement /health are unknown,
// not failed.
func ProbeHealth(ctx context.Context, baseURL string, client *http.Client) string {
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return HealthUnknown
	}
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/health", nil)
	if err != nil {
		return HealthUnknown
	}
	resp, err := client.Do(req)
	if err != nil {
		return HealthUnknown
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return HealthUnknown
	}
	return HealthOK
}

// ProbeHealthURL is ProbeHealth with a bounded context timeout.
func ProbeHealthURL(ctx context.Context, baseURL string, timeout time.Duration) string {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return ProbeHealth(ctx, baseURL, nil)
}
