package taskforge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// HTTPPublisher posts one outbox event as JSON to a webhook/bridge endpoint.
// It is the R3-2 transport seam: a Matrix bridge or Controller event endpoint
// can sit behind it without the dispatcher knowing the transport.
type HTTPPublisher struct {
	URL    string
	Token  string
	Client *http.Client
}

func (p *HTTPPublisher) Publish(ctx context.Context, event OutboxEvent) error {
	if strings.TrimSpace(p.URL) == "" {
		return fmt.Errorf("taskforge: http publisher URL is empty")
	}
	body, err := json.Marshal(struct {
		EventID        string          `json:"event_id"`
		Scope          string          `json:"scope"`
		TeamUID        string          `json:"team_uid,omitempty"`
		ProjectUID     string          `json:"project_uid,omitempty"`
		TaskID         string          `json:"task_id,omitempty"`
		EventType      string          `json:"event_type"`
		Destination    string          `json:"destination"`
		DestinationRef string          `json:"destination_ref,omitempty"`
		Payload        json.RawMessage `json:"payload"`
	}{
		EventID: event.EventID, Scope: event.Scope, TeamUID: event.TeamUID,
		ProjectUID: event.ProjectUID, TaskID: event.TaskID, EventType: event.EventType,
		Destination: event.Destination, DestinationRef: event.DestinationRef, Payload: event.Payload,
	})
	if err != nil {
		return fmt.Errorf("taskforge: encode publish event: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.URL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("taskforge: build publish request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if p.Token != "" {
		req.Header.Set("Authorization", "Bearer "+p.Token)
	}
	client := p.Client
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("taskforge: publish: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode <= 299 {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil
	}
	detail, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	return fmt.Errorf("taskforge: publish status %d: %s", resp.StatusCode, strings.TrimSpace(string(detail)))
}
