// Package modules defines the in-process module contract (29 号, R1 form).
//
// 29 号's full design makes each module (taskforge, powercontext, …) an
// independent process on a unix socket. R1 ships only the in-kernel
// resources module; the registry, lifecycle and manifest surface below
// are the in-process realization of the same contract, and the unix-socket
// process form is deliberately NOT built (no taskforge in R1).
//
// GET /internal/v1/modules exposes {modules:[{id,version,status}]} (29 §0
// "模块清单 + 状态"; the exact JSON shape is an R1 choice, 29 leaves it open).
package modules

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"
	"sync"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/adapter"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/audit"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/auth"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/config"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/idem"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/outbox"
)

// Status values reported by List.
const (
	StatusStopped  = "stopped"
	StatusStarting = "starting"
	StatusRunning  = "running"
	StatusFailed   = "failed"
)

// Info is one module entry for GET /internal/v1/modules.
type Info struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Status  string `json:"status"`
}

// Deps is the kernel dependency container handed to every module at Init.
type Deps struct {
	Config     *config.Config
	Log        *slog.Logger
	Res        *sql.DB // res schema pool (business writes)
	Ops        *sql.DB // ops schema pool (outbox/audit/idem)
	Adapter    *adapter.Client
	Reviewer   *auth.Reviewer
	Authorizer *auth.Authorizer
	Audit      audit.Sink
	Idem       idem.Store
	Outbox     outbox.Store
}

// Host is what the kernel server offers to a module during Init: the two
// route tables (public /api/v1, internal /internal/v1) and the deps.
type Host interface {
	PublicMux() *http.ServeMux
	InternalMux() *http.ServeMux
	Deps() *Deps
}

// Module is one in-process capability area.
type Module interface {
	// ID is the stable module id (e.g. "resources").
	ID() string
	// Version is the module version (R1: kernel version).
	Version() string
	// Init wires routes and resources; called once before Start.
	Init(ctx context.Context, h Host) error
	// Start begins long-running work (dispatchers, …).
	Start(ctx context.Context) error
	// Stop is called in reverse registration order on shutdown.
	Stop(ctx context.Context) error
}

type entry struct {
	mod    Module
	status string
}

// Registry is the module list + lifecycle owner.
type Registry struct {
	mu      sync.RWMutex
	entries []*entry
}

// NewRegistry builds an empty registry.
func NewRegistry() *Registry { return &Registry{} }

// Register adds a module; duplicate ids are an error.
func (r *Registry) Register(m Module) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.entries {
		if e.mod.ID() == m.ID() {
			return fmt.Errorf("module %q already registered", m.ID())
		}
	}
	r.entries = append(r.entries, &entry{mod: m, status: StatusStopped})
	return nil
}

// InitAll calls Init on every module in registration order.
func (r *Registry) InitAll(ctx context.Context, h Host) error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, e := range r.entries {
		e.status = StatusStarting
		if err := e.mod.Init(ctx, h); err != nil {
			e.status = StatusFailed
			return fmt.Errorf("module %s init: %w", e.mod.ID(), err)
		}
	}
	return nil
}

// StartAll starts every module in registration order.
func (r *Registry) StartAll(ctx context.Context) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.entries {
		if err := e.mod.Start(ctx); err != nil {
			e.status = StatusFailed
			return fmt.Errorf("module %s start: %w", e.mod.ID(), err)
		}
		e.status = StatusRunning
	}
	return nil
}

// StopAll stops every module in REVERSE registration order (29 §2).
func (r *Registry) StopAll(ctx context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := len(r.entries) - 1; i >= 0; i-- {
		if err := r.entries[i].mod.Stop(ctx); err != nil {
			r.entries[i].status = StatusFailed
		} else {
			r.entries[i].status = StatusStopped
		}
	}
}

// List snapshots the module manifest for GET /internal/v1/modules.
func (r *Registry) List() []Info {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Info, 0, len(r.entries))
	for _, e := range r.entries {
		out = append(out, Info{ID: e.mod.ID(), Version: e.mod.Version(), Status: e.status})
	}
	return out
}
