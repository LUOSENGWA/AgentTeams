// Package http is the service's root HTTP face (58 §6, 54 §3.1): one
// listener with the kernel's fixed routes plus the two authenticated route
// trees:
//
//	GET /healthz     liveness, no auth (byte contract: body "ok", no newline)
//	GET /readyz      backend readiness (R1: both DB pools), no auth
//	/api/v1/…        public API → auth.RequireAuth (per-request token review)
//	/internal/v1/…   controller↔service → adapter.RequireInternal (shared
//	                 Bearer token + X-AT-Timestamp replay window, 58 §5)
//
// Modules register their routes on the host's two muxes during Init (29
// §3); the kernel owns the auth boundaries and the health routes.
package http

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/adapter"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/auth"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/httputil"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/modules"
)

// Host implements modules.Host for the in-kernel (R1) server: two route
// tables and the dep container.
type Host struct {
	public   *http.ServeMux
	internal *http.ServeMux
	deps     *modules.Deps
}

// NewHost builds the module host around the dep container.
func NewHost(deps *modules.Deps) *Host {
	return &Host{
		public:   http.NewServeMux(),
		internal: http.NewServeMux(),
		deps:     deps,
	}
}

func (h *Host) PublicMux() *http.ServeMux   { return h.public }
func (h *Host) InternalMux() *http.ServeMux { return h.internal }
func (h *Host) Deps() *modules.Deps         { return h.deps }

// Server is the root handler (the kernel's fixed routes + the two
// authenticated trees).
type Server struct {
	Host *Host
	Log  *slog.Logger
	// Ready reports readiness for GET /readyz (R1: both DB pools). A nil
	// Ready makes /readyz report not-ready (503).
	Ready func(ctx context.Context) error
	// now backs the internal-auth replay-window clock (tests pin it).
	now func() time.Time
}

// NewServer builds the root server over the host.
func NewServer(h *Host, log *slog.Logger) *Server {
	if log == nil {
		log = slog.Default()
	}
	return &Server{Host: h, Log: log, now: time.Now}
}

// Handler assembles the root mux. The /api/v1 and /internal/v1 subtrees
// sit behind the kernel auth boundaries; everything else is the kernel's
// own routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /readyz", s.readyz)
	mux.Handle("/api/v1/",
		auth.RequireAuth(s.Host.Deps().Reviewer, s.Host.Deps().Audit, s.Log)(s.Host.PublicMux()))
	mux.Handle("/internal/v1/",
		adapter.RequireInternal(s.Host.Deps().Config.InternalToken, s.now)(s.Host.InternalMux()))
	return mux
}

// healthz is the liveness probe. Byte contract (G1): 200, body "ok", no
// trailing newline, no auth.
func (s *Server) healthz(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, "ok")
}

// readyBody is the /readyz body. The exact shape is an R1 choice (29 leaves
// the health surface open); the status codes (200/503) are the contract.
type readyBody struct {
	Ready  bool   `json:"ready"`
	Reason string `json:"reason,omitempty"`
}

// readyz pings the backend dependencies. In R1 that is the two DB pools
// (injected as Server.Ready by main).
func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	if s.Ready == nil {
		httputil.WriteJSON(w, http.StatusServiceUnavailable, readyBody{Ready: false, Reason: "not configured"})
		return
	}
	if err := s.Ready(r.Context()); err != nil {
		httputil.WriteJSON(w, http.StatusServiceUnavailable, readyBody{Ready: false, Reason: err.Error()})
		return
	}
	httputil.WriteJSON(w, http.StatusOK, readyBody{Ready: true})
}
