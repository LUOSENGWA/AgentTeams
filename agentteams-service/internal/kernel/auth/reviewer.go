package auth

import (
	"context"
	"crypto/sha256"
	"fmt"
	"sync"
	"time"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/adapter"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/config"
)

// ReviewFunc resolves a public bearer token to its claims. The production
// implementation is adapter.Client.TokenReview (POST /internal/v1/token-review).
type ReviewFunc func(ctx context.Context, token string) (*adapter.Claims, error)

// Reviewer resolves identities per request and caches them for 60s
// (58 §5 frozen value: "按 token_jti 缓存 60s"). The cache key is
// sha256(token) so the same token re-resolves without a network round-trip;
// each entry is bound to the reviewed token's jti (token_jti). Revocation =
// cache miss after TTL + controller-side revocation (58 §5).
type Reviewer struct {
	review ReviewFunc
	ttl    time.Duration
	max    int
	now    func() time.Time

	mu    sync.RWMutex
	cache map[[32]byte]reviewCacheEntry
}

type reviewCacheEntry struct {
	identity *Identity
	jti      string
	expiry   time.Time
}

const defaultCacheMax = 4096

// NewReviewer builds a Reviewer around the token-review backend.
func NewReviewer(review ReviewFunc) *Reviewer {
	return &Reviewer{
		review: review,
		ttl:    config.ReviewCacheTTL,
		max:    defaultCacheMax,
		now:    time.Now,
		cache:  make(map[[32]byte]reviewCacheEntry),
	}
}

// Review resolves the token to an Identity (cached 60s).
func (r *Reviewer) Review(ctx context.Context, token string) (*Identity, error) {
	if token == "" {
		return nil, fmt.Errorf("auth: empty token")
	}
	key := sha256.Sum256([]byte(token))

	r.mu.RLock()
	if entry, ok := r.cache[key]; ok && r.now().Before(entry.expiry) {
		id := *entry.identity
		r.mu.RUnlock()
		return &id, nil
	}
	r.mu.RUnlock()

	claims, err := r.review(ctx, token)
	if err != nil {
		return nil, err
	}
	id := claimsToIdentity(claims)

	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.cache) >= r.max {
		r.sweepExpiredLocked(r.now())
	}
	r.cache[key] = reviewCacheEntry{
		identity: id,
		jti:      claims.TokenJTI,
		expiry:   r.now().Add(r.ttl),
	}
	cp := *id
	return &cp, nil
}

// SweepExpired removes expired cache entries (returns the count removed).
func (r *Reviewer) SweepExpired() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sweepExpiredLocked(r.now())
}

// StartCleanup periodically sweeps expired entries until ctx is cancelled.
func (r *Reviewer) StartCleanup(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.SweepExpired()
		}
	}
}

func (r *Reviewer) sweepExpiredLocked(now time.Time) int {
	n := 0
	for k, v := range r.cache {
		if !now.Before(v.expiry) {
			delete(r.cache, k)
			n++
		}
	}
	return n
}

// claimsToIdentity maps the 42 号 claims onto the service Identity:
// sub → Sub/Username (username claim wins when present); teams[0] → the
// SA single-team field; accessibleTeams → the L2 multi-team scope.
func claimsToIdentity(c *adapter.Claims) *Identity {
	username := c.Username
	if username == "" {
		username = c.Sub
	}
	var team string
	if len(c.Teams) > 0 {
		team = c.Teams[0]
	}
	return &Identity{
		Sub:               c.Sub,
		Username:          username,
		Role:              c.Role,
		Team:              team,
		Teams:             c.AccessibleTeams,
		Capabilities:      c.Capabilities,
		AccessibleWorkers: c.AccessibleWorkers,
		TokenJTI:          c.TokenJTI,
	}
}
