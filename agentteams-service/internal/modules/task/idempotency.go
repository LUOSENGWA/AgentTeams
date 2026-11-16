package task

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/idem"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/modules/resources"
)

// ErrIdempotencyConflict marks the same Idempotency-Key used with a
// different request payload (21 §3.2: 409 idempotency_conflict).
var ErrIdempotencyConflict = errors.New("task: idempotency key reused with a different payload")

// idempotent wraps a mutating task handler with the Idempotency-Key
// semantics: the first successful response is replayed for the same call,
// a different payload under the same key conflicts, and the record expires
// after 24h (ops.idempotency_keys). Without a key (or ops pool) it is a
// passthrough.
func (h *Handler) idempotent(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
		if key == "" || h.Store.Ops == nil {
			next(w, r)
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20+1))
		if err != nil || len(raw) > 1<<20 {
			writeTaskError(w, invalidRequest("task: invalid request body"))
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		caller := CallerFromRequest(r)
		principal := "task:" + caller.ActorType + ":" + caller.ActorID
		hash := requestHash(r.Method, r.URL.Path, raw)
		store := idem.NewSQLStore(h.Store.Ops)
		rec, err := store.Get(r.Context(), principal, key)
		if err == nil {
			if rec.RequestHash != hash {
				writeTaskError(w, ErrIdempotencyConflict)
				return
			}
			w.Header().Set("Idempotent-Replayed", "true")
			if rec.Status != 0 {
				w.WriteHeader(rec.Status)
			}
			_, _ = w.Write(rec.Body)
			return
		}
		if !errors.Is(err, resources.ErrIdemMiss) {
			writeTaskError(w, err)
			return
		}
		recW := &recordingWriter{ResponseWriter: w, status: http.StatusOK}
		next(recW, r)
		if recW.status >= 200 && recW.status < 300 {
			_ = store.Put(r.Context(), principal, key, hash, "task", recW.status, recW.body.Bytes(), 24*time.Hour)
		}
	}
}

func requestHash(method, path string, body []byte) string {
	sum := sha256.Sum256(append([]byte(method+"\n"+path+"\n"), body...))
	return hex.EncodeToString(sum[:])
}

type recordingWriter struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (w *recordingWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *recordingWriter) Write(p []byte) (int, error) {
	if w.body.Len()+len(p) > 8<<20 {
		return 0, errors.New("task: idempotency response too large")
	}
	w.body.Write(p)
	return w.ResponseWriter.Write(p)
}

// ensure context import is used by the replay helpers above
var _ = context.Background
