package innetwork

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"strconv"
	"strings"
	"time"
)

// Phase 3 (T-06): host process entrypoint. Phase 2 gave the host a real
// TimelineSource (MatrixTimelineSource) and a dispatching Consumer, but
// nothing assembled them into a runnable process. This file is that
// assembly: configuration in, Consumer.Run + MatrixTimelineSource loop
// out, with restart/backoff on transient fetch/dispatch errors so one
// bad /sync response does not kill the host.
//
// The turn handler is host-specific (the local agent loop lives in the
// host, not here). RunHost takes the handler as a parameter; hosts that
// only need the consumption half use JournalHandler, which durably
// records each selected turn as one JSON line and returns nil, leaving
// the actual turn execution to the host's own loop.

// Config is the host process configuration. All fields are validated
// by Validate before use; zero PollInterval/SyncTimeout/RetryBackoff
// fall back to defaults.
type Config struct {
	// HomeserverURL is the Matrix homeserver base URL.
	HomeserverURL string
	// AccessToken is the agent's own Matrix access token (never a
	// controller/admin token).
	AccessToken string
	// SelfUserID is the agent's Matrix user ID, e.g. "@bot:hs".
	SelfUserID string
	// Rooms is the set of subscribed task room IDs.
	Rooms []string
	// PollInterval is the delay between poll cycles.
	PollInterval time.Duration
	// SyncTimeout is the server-side /sync long-poll wait.
	SyncTimeout time.Duration
	// RetryBackoff is the initial delay before restarting Consumer.Run
	// after an error; it doubles up to MaxRetryBackoff.
	RetryBackoff time.Duration
	// MaxRetryBackoff caps the restart backoff.
	MaxRetryBackoff time.Duration
	// ProfilePath, when non-empty, is an ATHP profile JSON file
	// validated with ValidateInNetworkProfile at startup.
	ProfilePath string
	// JournalPath, when non-empty, is used by JournalHandler when no
	// explicit handler is supplied; empty means stdout.
	JournalPath string
	// ExecutorCmd, when non-empty, selects the agent loop: a host
	// command run per selected turn (see CommandExecutor). Empty keeps
	// the journal-only default.
	ExecutorCmd string
	// ExecutorTimeout bounds one executor invocation (default 5m when
	// ExecutorCmd is set and the timeout is zero).
	ExecutorTimeout time.Duration
	// Logger receives host lifecycle messages; nil means log.Default.
	Logger *log.Logger
}

// Validate checks the required fields and applies defaults to the
// duration fields.
func (c *Config) Validate() error {
	if strings.TrimSpace(c.HomeserverURL) == "" {
		return fmt.Errorf("innetwork host: homeserver URL is required")
	}
	if strings.TrimSpace(c.AccessToken) == "" {
		return fmt.Errorf("innetwork host: access token is required")
	}
	if strings.TrimSpace(c.SelfUserID) == "" {
		return fmt.Errorf("innetwork host: self user ID is required")
	}
	if len(c.Rooms) == 0 {
		return fmt.Errorf("innetwork host: at least one room is required")
	}
	if c.PollInterval <= 0 {
		c.PollInterval = time.Second
	}
	if c.SyncTimeout <= 0 {
		c.SyncTimeout = 30 * time.Second
	}
	if c.RetryBackoff <= 0 {
		c.RetryBackoff = time.Second
	}
	if c.MaxRetryBackoff <= 0 {
		c.MaxRetryBackoff = 30 * time.Second
	}
	if c.MaxRetryBackoff < c.RetryBackoff {
		return fmt.Errorf("innetwork host: max retry backoff %s is below retry backoff %s", c.MaxRetryBackoff, c.RetryBackoff)
	}
	return nil
}

// ConfigFromEnv builds a Config from environment variables:
//
//	INNETWORK_HOMESERVER_URL  INNETWORK_ACCESS_TOKEN
//	INNETWORK_SELF_USER_ID    INNETWORK_ROOMS (comma-separated)
//	INNETWORK_POLL_INTERVAL   INNETWORK_SYNC_TIMEOUT
//	INNETWORK_RETRY_BACKOFF   INNETWORK_MAX_RETRY_BACKOFF
//	INNETWORK_PROFILE_PATH    INNETWORK_JOURNAL_PATH
//
// Duration values accept Go duration strings ("1s", "500ms") or a bare
// integer meaning seconds. Unset durations keep zero values for
// Validate to default.
func ConfigFromEnv(getenv func(string) string) (Config, error) {
	var cfg Config
	cfg.HomeserverURL = getenv("INNETWORK_HOMESERVER_URL")
	cfg.AccessToken = getenv("INNETWORK_ACCESS_TOKEN")
	cfg.SelfUserID = getenv("INNETWORK_SELF_USER_ID")
	if rooms := getenv("INNETWORK_ROOMS"); rooms != "" {
		for _, r := range strings.Split(rooms, ",") {
			if r = strings.TrimSpace(r); r != "" {
				cfg.Rooms = append(cfg.Rooms, r)
			}
		}
	}
	cfg.ProfilePath = getenv("INNETWORK_PROFILE_PATH")
	cfg.JournalPath = getenv("INNETWORK_JOURNAL_PATH")
	cfg.ExecutorCmd = getenv("INNETWORK_EXECUTOR_CMD")
	var err error
	if v := getenv("INNETWORK_POLL_INTERVAL"); v != "" {
		if cfg.PollInterval, err = parseDuration(v); err != nil {
			return cfg, fmt.Errorf("innetwork host: INNETWORK_POLL_INTERVAL: %w", err)
		}
	}
	if v := getenv("INNETWORK_SYNC_TIMEOUT"); v != "" {
		if cfg.SyncTimeout, err = parseDuration(v); err != nil {
			return cfg, fmt.Errorf("innetwork host: INNETWORK_SYNC_TIMEOUT: %w", err)
		}
	}
	if v := getenv("INNETWORK_RETRY_BACKOFF"); v != "" {
		if cfg.RetryBackoff, err = parseDuration(v); err != nil {
			return cfg, fmt.Errorf("innetwork host: INNETWORK_RETRY_BACKOFF: %w", err)
		}
	}
	if v := getenv("INNETWORK_MAX_RETRY_BACKOFF"); v != "" {
		if cfg.MaxRetryBackoff, err = parseDuration(v); err != nil {
			return cfg, fmt.Errorf("innetwork host: INNETWORK_MAX_RETRY_BACKOFF: %w", err)
		}
	}
	if v := getenv("INNETWORK_EXECUTOR_TIMEOUT"); v != "" {
		if cfg.ExecutorTimeout, err = parseDuration(v); err != nil {
			return cfg, fmt.Errorf("innetwork host: INNETWORK_EXECUTOR_TIMEOUT: %w", err)
		}
	}
	return cfg, nil
}

func parseDuration(v string) (time.Duration, error) {
	if d, err := time.ParseDuration(v); err == nil {
		return d, nil
	}
	if n, err := strconv.Atoi(v); err == nil {
		return time.Duration(n) * time.Second, nil
	}
	return 0, fmt.Errorf("invalid duration %q (want e.g. 1s or 30)", v)
}

// checkProfile validates ProfilePath when set. The profile is read once
// at startup; a bad profile fails fast instead of running a host that
// violates the in-network contract.
func (c Config) checkProfile() error {
	if strings.TrimSpace(c.ProfilePath) == "" {
		return nil
	}
	data, err := os.ReadFile(c.ProfilePath)
	if err != nil {
		return fmt.Errorf("innetwork host: read profile %s: %w", c.ProfilePath, err)
	}
	if err := ValidateInNetworkProfile(data); err != nil {
		return fmt.Errorf("innetwork host: profile %s: %w", c.ProfilePath, err)
	}
	return nil
}

// JournalHandler returns a TurnHandler that appends one JSON line per
// selected turn to w and returns nil. It is the host-agnostic default:
// the consumption half is complete, and the host's own agent loop
// consumes the journal. A write error is returned so the Consumer
// retries the event instead of marking it seen.
func JournalHandler(w io.Writer) TurnHandler {
	return func(_ context.Context, turn Turn) error {
		rec := struct {
			EventID string `json:"event_id"`
			RoomID  string `json:"room_id"`
			Sender  string `json:"sender"`
			Body    string `json:"body"`
		}{turn.EventID, turn.RoomID, turn.Sender, turn.Body}
		enc := json.NewEncoder(w)
		if err := enc.Encode(rec); err != nil {
			return fmt.Errorf("innetwork host: journal turn %s: %w", turn.EventID, err)
		}
		return nil
	}
}

// RunHost validates cfg, optionally validates the ATHP profile, then
// runs Consumer over a MatrixTimelineSource until ctx is done. A nil
// handler selects JournalHandler writing to cfg.JournalPath (stdout if
// empty). Consumer.Run errors (fetch/dispatch) do not exit the host:
// RunHost retries after a doubling backoff, capped at
// MaxRetryBackoff, reusing the same Consumer so its seen-set still
// suppresses already-dispatched events across restarts. Returns nil on
// context cancellation.
func RunHost(ctx context.Context, cfg Config, handler TurnHandler) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	if err := cfg.checkProfile(); err != nil {
		return err
	}
	logger := cfg.Logger
	if logger == nil {
		logger = log.Default()
	}
	if handler == nil {
		var w io.Writer = os.Stdout
		if cfg.JournalPath != "" {
			f, err := os.OpenFile(cfg.JournalPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
			if err != nil {
				return fmt.Errorf("innetwork host: open journal %s: %w", cfg.JournalPath, err)
			}
			defer f.Close()
			w = f
		}
		handler = JournalHandler(w)
	}
	src := NewMatrixTimelineSource(cfg.HomeserverURL, cfg.AccessToken, nil)
	src.SyncTimeout = cfg.SyncTimeout
	consumer := NewConsumer(cfg.SelfUserID, cfg.Rooms, handler)
	consumer.PollInterval = cfg.PollInterval
	backoff := cfg.RetryBackoff
	for {
		if err := consumer.Run(ctx, src); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			logger.Printf("innetwork host: consumer stopped (%v); retrying in %s", err, backoff)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(backoff):
			}
			if backoff *= 2; backoff > cfg.MaxRetryBackoff {
				backoff = cfg.MaxRetryBackoff
			}
			continue
		}
		// Run only returns on ctx cancellation (handled above) or an
		// error; reaching here with ctx done means clean shutdown.
		if ctx.Err() != nil {
			return nil
		}
		return fmt.Errorf("innetwork host: consumer exited without error")
	}
}
