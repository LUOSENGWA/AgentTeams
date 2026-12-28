package innetwork

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// MatrixTimelineSource is the real TimelineSource for an in-network
// host: it long-polls the agent's own Matrix homeserver outbound
// (GET /_matrix/client/v3/sync) with the agent's own access token —
// never a controller/admin token. Each poll returns only
// m.room.message events from joined rooms, converted to Event; room,
// sender, and mention filtering plus de-duplication stay in Consumer,
// so this source does not drop events the consumer would select.
//
// This is the Phase 2 host-consumption transport: the host process
// (not the controller) holds the agent identity and pulls task-room
// messages itself.
type MatrixTimelineSource struct {
	// BaseURL is the homeserver base URL, e.g. "http://hs:6167".
	BaseURL string
	// AccessToken is the agent's own Matrix access token.
	AccessToken string
	// Client is the HTTP client; nil means a default client.
	Client *http.Client
	// SyncTimeout is the server-side long-poll wait sent as the
	// "timeout" query parameter (default 30s).
	SyncTimeout time.Duration
}

// NewMatrixTimelineSource builds a source for the given homeserver
// and agent access token.
func NewMatrixTimelineSource(baseURL, accessToken string, client *http.Client) *MatrixTimelineSource {
	return &MatrixTimelineSource{BaseURL: baseURL, AccessToken: accessToken, Client: client, SyncTimeout: 30 * time.Second}
}

type syncResponse struct {
	NextBatch string `json:"next_batch"`
	Rooms     struct {
		Join map[string]struct {
			Timeline struct {
				Events []struct {
					Type    string `json:"type"`
					EventID string `json:"event_id"`
					Sender  string `json:"sender"`
					Content struct {
						MsgType  string `json:"msgtype"`
						Body     string `json:"body"`
						Mentions struct {
							UserIDs []string `json:"user_ids"`
						} `json:"m.mentions"`
					} `json:"content"`
				} `json:"events"`
			} `json:"timeline"`
		} `json:"join"`
	} `json:"rooms"`
}

// Fetch implements TimelineSource: one outbound /sync long-poll.
func (s *MatrixTimelineSource) Fetch(ctx context.Context, since string) ([]Event, string, error) {
	if strings.TrimSpace(s.BaseURL) == "" {
		return nil, since, fmt.Errorf("innetwork: matrix timeline source: empty homeserver base URL")
	}
	if s.AccessToken == "" {
		return nil, since, fmt.Errorf("innetwork: matrix timeline source: empty access token")
	}
	timeout := s.SyncTimeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	// Bound the HTTP request a little beyond the server-side wait so a
	// hung connection cannot block the poll loop forever.
	reqCtx := ctx
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		reqCtx, cancel = context.WithTimeout(ctx, timeout+10*time.Second)
		defer cancel()
	}
	q := url.Values{}
	q.Set("timeout", fmt.Sprintf("%d", timeout.Milliseconds()))
	q.Set("full_state", "false")
	if since != "" {
		q.Set("since", since)
	}
	endpoint := strings.TrimRight(strings.TrimSpace(s.BaseURL), "/") + "/_matrix/client/v3/sync?" + q.Encode()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, since, fmt.Errorf("innetwork: matrix timeline source: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+s.AccessToken)
	client := s.Client
	if client == nil {
		client = &http.Client{}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, since, fmt.Errorf("innetwork: matrix timeline source: sync: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, since, fmt.Errorf("innetwork: matrix timeline source: sync: HTTP %d", resp.StatusCode)
	}
	var decoded syncResponse
	if err := json.NewDecoder(resp.Body).Decode(&decoded); err != nil {
		return nil, since, fmt.Errorf("innetwork: matrix timeline source: decode sync response: %w", err)
	}
	var events []Event
	for roomID, room := range decoded.Rooms.Join {
		for _, ev := range room.Timeline.Events {
			if ev.Type != "m.room.message" || ev.EventID == "" {
				continue
			}
			// Only plain text messages start turns; skip notices,
			// emotes, and other msgtypes.
			if ev.Content.MsgType != "" && ev.Content.MsgType != "m.text" {
				continue
			}
			events = append(events, Event{
				ID:               ev.EventID,
				RoomID:           roomID,
				Sender:           ev.Sender,
				Body:             ev.Content.Body,
				MentionedUserIDs: ev.Content.Mentions.UserIDs,
			})
		}
	}
	return events, decoded.NextBatch, nil
}
