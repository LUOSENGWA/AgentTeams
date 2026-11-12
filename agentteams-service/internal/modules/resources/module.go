package resources

import (
	"context"
	"net/http"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/auth"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/modules"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/outbox"
)

// moduleVersion is the resources module version reported by
// GET /internal/v1/modules (R1: pinned to the kernel release).
const moduleVersion = "1"

// Module is the R1 resources module (29 §3): the res.workers repository
// plus the five public worker routes (58 §1) and the internal status route
// (58 §5). It is the only R1 module; the registry/lifecycle around it are
// the kernel's (29 §0/§2).
type Module struct {
	deps    *modules.Deps
	store   Store
	handler *Handler
	proxy   *Proxy

	dispatchCancel context.CancelFunc
}

// New builds the resources module from the kernel dep container (the store
// is constructed over deps.Res; the idempotency store and outbox come from
// deps, built over deps.Ops by main).
func New(deps *modules.Deps) *Module {
	store := NewMySQL(deps.Res)
	handler := NewHandler(
		store,
		deps.Idem,
		deps.Adapter,
		deps.Audit,
		deps.Log,
		deps.Config.DefaultWorkerRuntime,
		deps.Config.DefaultModel,
	)
	proxy := NewProxy(deps.Config.ControllerURL, store, deps.Audit, deps.Log, nil)
	return &Module{deps: deps, store: store, handler: handler, proxy: proxy}
}

func (m *Module) ID() string      { return "resources" }
func (m *Module) Version() string { return moduleVersion }

// Init registers the routes on the host (29 §3):
//
//	public:
//	  POST   /api/v1/workers          native (authz create)
//	  GET    /api/v1/workers          native (authz list, ETag on fields=spec)
//	  GET    /api/v1/workers/{name}   native (authz get)
//	  PUT    /api/v1/workers/{name}   proxy to the controller (D110=A1)
//	  DELETE /api/v1/workers/{name}   proxy to the controller (D110=A1)
//	internal:
//	  POST   /internal/v1/workers/status
//
// The proxy routes deliberately skip the service-side authz layer: the
// controller re-authenticates and re-authorizes with the original token
// and the service stays byte-transparent (58 §1.5).
func (m *Module) Init(ctx context.Context, h modules.Host) error {
	deps := h.Deps()
	resolve := m.store.TeamSlug // matches auth.TeamResolver

	pub := h.PublicMux()
	pub.Handle("POST /api/v1/workers",
		auth.NativeAuthz(deps.Authorizer, deps.Audit, resolve, auth.ActionCreate, nil)(
			http.HandlerFunc(m.handler.CreateWorker)))
	pub.Handle("GET /api/v1/workers",
		auth.NativeAuthz(deps.Authorizer, deps.Audit, resolve, auth.ActionList, nil)(
			listWithETag(http.HandlerFunc(m.handler.ListWorkers))))
	pub.Handle("GET /api/v1/workers/{name}",
		auth.NativeAuthz(deps.Authorizer, deps.Audit, resolve, auth.ActionGet, pathName)(
			http.HandlerFunc(m.handler.GetWorker)))
	pub.Handle("PUT /api/v1/workers/{name}", http.HandlerFunc(m.proxy.Update))
	pub.Handle("DELETE /api/v1/workers/{name}", http.HandlerFunc(m.proxy.Delete))

	h.InternalMux().Handle("POST /internal/v1/workers/status",
		http.HandlerFunc(m.handler.WorkerStatus))
	return nil
}

// Start begins the outbox dispatcher (single writer, R1) and returns; the
// dispatcher runs until Stop.
func (m *Module) Start(ctx context.Context) error {
	dispatcher := &outbox.Dispatcher{
		Store:    m.deps.Outbox,
		Sink:     outbox.NewControllerSink(m.deps.Adapter),
		Idem:     m.deps.Idem,
		Interval: m.deps.Config.OutboxInterval,
		Log:      m.deps.Log,
	}
	dispatchCtx, cancel := context.WithCancel(ctx)
	m.dispatchCancel = cancel
	go dispatcher.Run(dispatchCtx)
	return nil
}

// Stop cancels the dispatcher.
func (m *Module) Stop(ctx context.Context) error {
	if m.dispatchCancel != nil {
		m.dispatchCancel()
		m.dispatchCancel = nil
	}
	return nil
}

// pathName extracts the {name} wildcard for the authz middleware.
func pathName(r *http.Request) string { return r.PathValue("name") }
