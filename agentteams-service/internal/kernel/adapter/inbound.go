package adapter

import (
	"crypto/subtle"
	"net/http"
	"strconv"
	"time"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/httputil"
)

// RequireInternal authenticates controller→service internal calls (58 §5
// 鉴权): Bearer shared token (constant-time compare) + X-AT-Timestamp
// within ±5min (replay window). Any failure → 401 `unauthenticated`.
func RequireInternal(sharedToken string, now func() time.Time) func(http.Handler) http.Handler {
	if now == nil {
		now = time.Now
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token := bearerToken(r)
			if token == "" || subtle.ConstantTimeCompare([]byte(token), []byte(sharedToken)) != 1 {
				httputil.WriteError(w, http.StatusUnauthorized, httputil.CodeUnauthenticated, "invalid or missing bearer token")
				return
			}
			tsRaw := r.Header.Get(HeaderTimestamp)
			ts, err := strconv.ParseInt(tsRaw, 10, 64)
			if err != nil {
				httputil.WriteError(w, http.StatusUnauthorized, httputil.CodeUnauthenticated, "missing or invalid "+HeaderTimestamp)
				return
			}
			delta := now().Unix() - ts
			if delta < 0 {
				delta = -delta
			}
			if delta > HeaderReplaySecs {
				httputil.WriteError(w, http.StatusUnauthorized, httputil.CodeUnauthenticated, "stale "+HeaderTimestamp)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if len(h) <= len("Bearer ") {
		return ""
	}
	if h[:7] != "Bearer " {
		return ""
	}
	return h[7:]
}
