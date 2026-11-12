package resources

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/go-sql-driver/mysql"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/adapter"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/audit"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/auth"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/httputil"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/idem"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/outbox"
)

// Handler serves the native worker routes (58 §1): POST/GET list/GET get.
type Handler struct {
	Store   Store
	Idem    idem.Store
	Adapter *adapter.Client
	Audit   audit.Sink
	Log     *slog.Logger
	// DefaultWorkerRuntime / DefaultModel mirror the controller's
	// defaultWorkerRuntime / defaultWorkerModel (ResolveRuntime fallback,
	// create model default).
	DefaultWorkerRuntime string
	DefaultModel         string
}

// NewHandler builds the native handler. log may be nil (default logger).
func NewHandler(store Store, idemStore idem.Store, adapterClient *adapter.Client, sink audit.Sink, log *slog.Logger, defaultRuntime, defaultModel string) *Handler {
	if log == nil {
		log = slog.Default()
	}
	return &Handler{
		Store:                store,
		Idem:                 idemStore,
		Adapter:              adapterClient,
		Audit:                sink,
		Log:                  log,
		DefaultWorkerRuntime: defaultRuntime,
		DefaultModel:         defaultModel,
	}
}

// workerNameRe is the 58-frozen create-name contract (RFC 1123 label
// without the trailing-letter rule): [a-z0-9][a-z0-9-]*, total length
// ≤ 253. The controller only checks non-empty (the K8s API enforces the
// rest); the service enforces the full contract (58 §1).
var workerNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

func validWorkerName(name string) bool {
	return name != "" && len(name) <= 253 && workerNameRe.MatchString(name)
}

// deny writes a unified-envelope error and audits it (status ≥ 400 only,
// 15 号).
func (h *Handler) deny(w http.ResponseWriter, r *http.Request, action string, status int, code, message string) {
	if h.Audit != nil {
		caller := auth.IdentityFromContext(r.Context())
		ev := audit.Event{
			RequestID:  httputil.RequestID(r),
			Action:     action,
			Decision:   audit.DecisionDeny,
			DenyReason: code,
			Source:     audit.SourceService,
		}
		if caller != nil {
			ev.TokenJTI = caller.TokenJTI
			ev.ActorID = caller.Username
			if caller.Role == auth.RoleWorker {
				ev.ActorType = audit.ActorWorker
			} else {
				ev.ActorType = audit.ActorHuman
			}
		}
		h.Audit.Record(r.Context(), ev)
	}
	httputil.WriteError(w, status, code, message)
}

// renderJSON serializes exactly like httputil.WriteJSON (json.Encoder,
// trailing newline) so stored idempotency bytes replay byte-identical.
func renderJSON(v any) []byte {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(v); err != nil {
		return nil
	}
	return buf.Bytes()
}

func writeRendered(w http.ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// replayIdem serves a stored first outcome verbatim (58 §1.2).
func replayIdem(w http.ResponseWriter, entry *idem.Entry) {
	if len(entry.ResponseBody) > 0 && entry.ResponseBody[len(entry.ResponseBody)-1] == '\n' {
		writeRendered(w, entry.ResponseStatus, entry.ResponseBody)
		return
	}
	// Defensive: a body stored without the encoder newline is normalized.
	writeRendered(w, entry.ResponseStatus, append(append([]byte{}, entry.ResponseBody...), '\n'))
}

// --- POST /api/v1/workers ---

// CreateWorker mirrors the controller's CreateWorker validation order
// (58 §1/§2), with the 58 contract additions (name shape, unified
// envelope, idempotency, transactional outbox).
func (h *Handler) CreateWorker(w http.ResponseWriter, r *http.Request) {
	const action = "create worker"
	ctx := r.Context()
	caller := auth.IdentityFromContext(ctx)

	var req CreateWorkerRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.deny(w, r, action, http.StatusBadRequest, httputil.CodeInvalidRequest, "invalid JSON: "+err.Error())
		return
	}
	if req.Name == "" {
		h.deny(w, r, action, http.StatusBadRequest, httputil.CodeInvalidName, "name is required")
		return
	}
	if !validWorkerName(req.Name) {
		h.deny(w, r, action, http.StatusBadRequest, httputil.CodeInvalidName, "invalid worker name")
		return
	}
	if !h.validateEnv(w, r, caller, req.Env) {
		return
	}

	// containerManaged default is true (controller manages container).
	containerManaged := true
	if req.ContainerManaged != nil {
		containerManaged = *req.ContainerManaged
	}
	runtime := ResolveRuntime(req.Runtime, h.DefaultWorkerRuntime)
	if strings.EqualFold(runtime, "copaw") {
		h.deny(w, r, action, http.StatusBadRequest, httputil.CodeDeprecatedRuntime,
			"runtime \"copaw\" is deprecated and no longer offered for new workers; "+
				"use \"qwenpaw\" for new workers (existing CoPaw workers keep working "+
				"and can be migrated to QwenPaw — see issue #1310)")
		return
	}
	model := req.Model
	if strings.TrimSpace(model) == "" {
		model = h.DefaultModel
	}

	// Leader create: second line of defense (the middleware already denies
	// it; this pins the 409 even if the route is ever wired without authz).
	if caller != nil && caller.Role == auth.RoleTeamLeader {
		h.deny(w, r, action, http.StatusConflict, httputil.CodeAlreadyExists, "team leaders cannot create Worker resources")
		return
	}

	// Idempotency: consulted AFTER validation, BEFORE any side effect.
	if key := r.Header.Get("Idempotency-Key"); key != "" && h.Idem != nil {
		if entry, err := h.Idem.Lookup(ctx, key); err != nil {
			h.Log.Warn("idempotency lookup failed", "err", err)
		} else if entry != nil {
			replayIdem(w, entry)
			return
		}
	}

	if _, err := h.Store.Get(ctx, req.Name); err == nil {
		h.recordIdem(ctx, r, req.Name, http.StatusConflict, renderJSON(httputil.ErrorEnvelope{Code: httputil.CodeAlreadyExists, Message: "create worker: already exists"}))
		h.deny(w, r, action, http.StatusConflict, httputil.CodeAlreadyExists, "create worker: already exists")
		return
	} else if !errors.Is(err, ErrNotFound) {
		h.deny(w, r, action, http.StatusInternalServerError, httputil.CodeInternal, "create worker: "+err.Error())
		return
	}

	// Build the canonical spec (resolved values) and the row.
	spec := adapter.SpecSnapshot{
		Env:                          req.Env,
		WorkerName:                   req.WorkerName,
		Model:                        model,
		ModelProvider:                req.ModelProvider,
		SubagentModel:                req.SubagentModel,
		LlmStreamFirstContentTimeout: req.LlmStreamFirstContentTimeout,
		LlmStreamIdleTimeout:         req.LlmStreamIdleTimeout,
		LlmMaxRetries:                req.LlmMaxRetries,
		LlmBackoffBase:               req.LlmBackoffBase,
		LlmBackoffCap:                req.LlmBackoffCap,
		LlmMaxConcurrent:             req.LlmMaxConcurrent,
		LlmMaxQpm:                    req.LlmMaxQpm,
		LlmRateLimitPause:            req.LlmRateLimitPause,
		LlmRateLimitJitter:           req.LlmRateLimitJitter,
		LlmAcquireTimeout:            req.LlmAcquireTimeout,
		Runtime:                      runtime,
		Image:                        req.Image,
		Identity:                     req.Identity,
		Soul:                         req.Soul,
		Agents:                       req.Agents,
		Skills:                       req.Skills,
		RemoteSkills:                 req.RemoteSkills,
		McpServers:                   req.McpServers,
		Package:                      req.Package,
		Expose:                       req.Expose,
		ChannelPolicy:                req.ChannelPolicy,
		Resources:                    req.Resources,
		ContainerManaged:             containerManaged,
		State:                        derefStr(req.State),
	}
	specHash := spec.Hash()
	row := rowFromSpec(req.Name, &spec, specHash, 1)
	// Create has no team field (controller contract): team arrives later
	// via the status callback (team_slug cache).
	row.TeamSlug = nil

	eventID, err := outbox.NewEventID()
	if err != nil {
		h.deny(w, r, action, http.StatusInternalServerError, httputil.CodeInternal, "create worker: "+err.Error())
		return
	}
	idemKey := outbox.MakeIdemKey(req.Name, row.Generation, outbox.EventTypeProvision)
	payload, err := json.Marshal(adapter.ProvisionPayload{Name: req.Name, Generation: row.Generation, SpecHash: specHash, Spec: spec})
	if err != nil {
		h.deny(w, r, action, http.StatusInternalServerError, httputil.CodeInternal, "create worker: "+err.Error())
		return
	}

	if err := h.Store.InsertWithOutbox(ctx, row, eventID, idemKey, outbox.EventTypeProvision, payload); err != nil {
		if isDuplicateKey(err) {
			h.recordIdem(ctx, r, req.Name, http.StatusConflict, renderJSON(httputil.ErrorEnvelope{Code: httputil.CodeAlreadyExists, Message: "create worker: already exists"}))
			h.deny(w, r, action, http.StatusConflict, httputil.CodeAlreadyExists, "create worker: already exists")
			return
		}
		h.deny(w, r, action, http.StatusInternalServerError, httputil.CodeInternal, "create worker: "+err.Error())
		return
	}

	resp := row.ToResponse()
	body := renderJSON(resp)
	h.recordIdem(ctx, r, req.Name, http.StatusCreated, body)
	writeRendered(w, http.StatusCreated, body)
}

// recordIdem stores the first outcome best-effort when the request carried
// an Idempotency-Key (201/409 only — the only statuses recorded, 58 §1.2).
func (h *Handler) recordIdem(ctx context.Context, r *http.Request, name string, status int, body []byte) {
	if h.Idem == nil {
		return
	}
	key := r.Header.Get("Idempotency-Key")
	if key == "" {
		return
	}
	if err := h.Idem.Store(ctx, &idem.Entry{IdemKey: key, WorkerName: name, ResponseStatus: status, ResponseBody: body}); err != nil {
		h.Log.Warn("idempotency store failed", "err", err)
	}
}

// validateEnv mirrors the controller's validateWorkerEnvRequest with a
// FIXED reserved-key table (the service has no WorkerEnvBuilder; the table
// is a safe superset of its system keys — see reservedEnvKeys).
func (h *Handler) validateEnv(w http.ResponseWriter, r *http.Request, caller *auth.Identity, env map[string]string) bool {
	const action = "create worker"
	if env == nil {
		return true
	}
	if !caller.CanManageWorkerEnv() {
		h.deny(w, r, action, http.StatusForbidden, httputil.CodeForbidden, "environment variables require admin or manager access")
		return false
	}
	// Sorted iteration: the controller iterates the map (nondeterministic
	// first-violation key); the service is deterministic, same per-key
	// checks in the same per-key order (reserved first, then shape/NUL).
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if reservedEnvKeys[key] {
			h.deny(w, r, action, http.StatusBadRequest, httputil.CodeInvalidEnv, "environment variable is controlled by the system: "+key)
			return false
		}
		if !workerEnvName.MatchString(key) || strings.ContainsRune(env[key], '\x00') {
			h.deny(w, r, action, http.StatusBadRequest, httputil.CodeInvalidEnv, "invalid environment variable name or NUL in value")
			return false
		}
	}
	return true
}

var workerEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// reservedEnvKeys is the service-side fixed table of system-controlled
// env keys. It is a SAFE SUPERSET of the controller's reserved set
// (WorkerEnvBuilder.Build system keys + the 5 built-ins in
// server/worker_env.go):
//
//	AGENTTEAMS_WORKER_NAME, AGENTTEAMS_WORKER_GATEWAY_KEY,
//	AGENTTEAMS_WORKER_MATRIX_TOKEN, AGENTTEAMS_WORKER_ROOM_ID,
//	AGENTTEAMS_FS_ACCESS_KEY, AGENTTEAMS_FS_SECRET_KEY,
//	OPENCLAW_DISABLE_BONJOUR, OPENCLAW_MDNS_HOSTNAME,
//	AGENTTEAMS_CONSOLE_PORT, HOME,
//	AGENTTEAMS_ADMIN_USER, AGENTTEAMS_MATRIX_DOMAIN, AGENTTEAMS_FS_ENDPOINT,
//	AGENTTEAMS_FS_BUCKET, AGENTTEAMS_STORAGE_PREFIX, AGENTTEAMS_STORAGE_PROVIDER,
//	AGENTTEAMS_CONTROLLER_URL, AGENTTEAMS_AI_GATEWAY_URL, AGENTTEAMS_MATRIX_URL,
//	AGENTTEAMS_YOLO, AGENTTEAMS_MATRIX_DEBUG, AGENTTEAMS_CMS_TRACES_ENABLED,
//	AGENTTEAMS_CMS_METRICS_ENABLED, AGENTTEAMS_CMS_ENDPOINT,
//	AGENTTEAMS_CMS_LICENSE_KEY, AGENTTEAMS_CMS_PROJECT, AGENTTEAMS_CMS_WORKSPACE,
//	SKILLS_API_URL, NACOS_AUTH_TYPE,
//	+ AGENTTEAMS_WORKER_CR_NAME, AGENTTEAMS_WORKER_ROLE, AGENTTEAMS_AUTH_TOKEN,
//	AGENTTEAMS_AUTH_TOKEN_FILE, AGENTTEAMS_CONTROLLER_URL.
//
// A superset can only reject env keys the controller would have dropped
// from the container anyway (system-wins merge), never accept one the
// controller rejects.
var reservedEnvKeys = map[string]bool{
	"AGENTTEAMS_WORKER_NAME":         true,
	"AGENTTEAMS_WORKER_GATEWAY_KEY":  true,
	"AGENTTEAMS_WORKER_MATRIX_TOKEN": true,
	"AGENTTEAMS_WORKER_ROOM_ID":      true,
	"AGENTTEAMS_FS_ACCESS_KEY":       true,
	"AGENTTEAMS_FS_SECRET_KEY":       true,
	"OPENCLAW_DISABLE_BONJOUR":       true,
	"OPENCLAW_MDNS_HOSTNAME":         true,
	"AGENTTEAMS_CONSOLE_PORT":        true,
	"HOME":                           true,
	"AGENTTEAMS_ADMIN_USER":          true,
	"AGENTTEAMS_MATRIX_DOMAIN":       true,
	"AGENTTEAMS_FS_ENDPOINT":         true,
	"AGENTTEAMS_FS_BUCKET":           true,
	"AGENTTEAMS_STORAGE_PREFIX":      true,
	"AGENTTEAMS_STORAGE_PROVIDER":    true,
	"AGENTTEAMS_CONTROLLER_URL":      true,
	"AGENTTEAMS_AI_GATEWAY_URL":      true,
	"AGENTTEAMS_MATRIX_URL":          true,
	"AGENTTEAMS_YOLO":                true,
	"AGENTTEAMS_MATRIX_DEBUG":        true,
	"AGENTTEAMS_CMS_TRACES_ENABLED":  true,
	"AGENTTEAMS_CMS_METRICS_ENABLED": true,
	"AGENTTEAMS_CMS_ENDPOINT":        true,
	"AGENTTEAMS_CMS_LICENSE_KEY":     true,
	"AGENTTEAMS_CMS_PROJECT":         true,
	"AGENTTEAMS_CMS_WORKSPACE":       true,
	"SKILLS_API_URL":                 true,
	"NACOS_AUTH_TYPE":                true,
	// Built-in reserved (controller server/worker_env.go):
	"AGENTTEAMS_WORKER_CR_NAME":  true,
	"AGENTTEAMS_WORKER_ROLE":     true,
	"AGENTTEAMS_AUTH_TOKEN":      true,
	"AGENTTEAMS_AUTH_TOKEN_FILE": true,
}

// ResolveRuntime mirrors agentteams-controller internal/backend
// ResolveRuntime verbatim (reqRuntime wins, then fallback, then "openclaw").
func ResolveRuntime(reqRuntime, fallback string) string {
	if reqRuntime != "" {
		return reqRuntime
	}
	if fallback != "" {
		return fallback
	}
	return "openclaw"
}

// isDuplicateKey reports MySQL error 1062 (duplicate entry).
func isDuplicateKey(err error) bool {
	// *mysql.MySQLError: Error uses a pointer receiver in go-sql-driver
	// v1.8.1, so a value target neither implements error nor matches.
	var me *mysql.MySQLError
	if errors.As(err, &me) {
		return me.Number == 1062
	}
	return false
}

// --- GET /api/v1/workers ---

// ListWorkers mirrors the controller's ListWorkers: parse ?fields=, list
// in name order, trim env, apply the caller scope filter (rows hidden,
// W8), the ?team= filter, and the L3 MCP-URL scrub.
func (h *Handler) ListWorkers(w http.ResponseWriter, r *http.Request) {
	const action = "list workers"
	ctx := r.Context()
	caller := auth.IdentityFromContext(ctx)
	teamFilter := r.URL.Query().Get("team")
	views, err := parseWorkerListFields(r.URL.Query().Get("fields"))
	if err != nil {
		h.deny(w, r, action, http.StatusBadRequest, httputil.CodeInvalidRequest, err.Error())
		return
	}

	rows, err := h.Store.List(ctx)
	if err != nil {
		h.deny(w, r, action, http.StatusInternalServerError, httputil.CodeInternal, "list workers: "+err.Error())
		return
	}

	workers := make([]WorkerResponse, 0, len(rows))
	for _, row := range rows {
		resp := row.ToResponse()
		if !caller.CanManageWorkerEnv() {
			resp.Env = nil
			resp.EnvEditable = false
		}
		// Scoped readers (team leaders or humans) only see the workers in
		// the teams they control; L3 humans only their assigned workers.
		if caller != nil &&
			(caller.Role == auth.RoleTeamLeader || caller.Role == auth.RoleHuman) &&
			!caller.WorkerReadable(resp.Team, resp.Name) {
			continue
		}
		if teamFilter != "" && resp.Team != teamFilter {
			continue
		}
		if caller != nil && caller.IsWorkerScoped() {
			sanitizeWorkerResponseForL3(&resp)
		}
		workers = append(workers, resp)
	}

	if views == workerFieldsAll {
		httputil.WriteJSON(w, http.StatusOK, WorkerListResponse{Workers: workers, Total: len(workers)})
		return
	}
	projected := make([]any, 0, len(workers))
	for i := range workers {
		projected = append(projected, projectWorkerListRow(workers[i], views))
	}
	httputil.WriteJSON(w, http.StatusOK, workerListProjection{Workers: projected, Total: len(workers)})
}

// listWithETag applies the ETag middleware only when ?fields= resolves to
// the spec view (58 §1.3: ETag 仅 list fields=spec); every other view is
// served bare.
func listWithETag(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := r.URL.Query().Get("fields")
		if raw != "" {
			if views, err := parseWorkerListFields(raw); err == nil && views == workerFieldsSpec {
				httputil.ETagMiddleware(next).ServeHTTP(w, r)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// --- GET /api/v1/workers/{name} ---

// GetWorker mirrors the controller's GetWorker plus the D110 lazy refresh
// (58 §1.5): spec_hash mismatch → refresh from the controller's execution
// view (generation+1); upstream 404 → soft-delete; upstream down → serve
// the DB row.
func (h *Handler) GetWorker(w http.ResponseWriter, r *http.Request) {
	const action = "get worker"
	ctx := r.Context()
	caller := auth.IdentityFromContext(ctx)
	name := r.PathValue("name")
	if name == "" {
		h.deny(w, r, action, http.StatusBadRequest, httputil.CodeInvalidRequest, "worker name is required")
		return
	}

	row, err := h.Store.Get(ctx, name)
	switch {
	case err == nil:
		if fresh := h.lazyRefresh(ctx, name, row); fresh == nil {
			h.deny(w, r, action, http.StatusNotFound, httputil.CodeNotFound, "get worker: not found")
			return
		} else if fresh != row {
			row = fresh
		}
		h.serveWorker(w, r, action, caller, row)
	case errors.Is(err, ErrNotFound):
		// Row missing: ask the controller before 404-ing (D110).
		h.getMissingRow(w, r, action, caller, name)
	default:
		h.deny(w, r, action, http.StatusInternalServerError, httputil.CodeInternal, "get worker: "+err.Error())
	}
}

// serveWorker applies the read-side pipeline (env trim, W8 scope 404, L3
// scrub) and writes the 200 body.
func (h *Handler) serveWorker(w http.ResponseWriter, r *http.Request, action string, caller *auth.Identity, row *WorkerRow) {
	resp := row.ToResponse()
	if !caller.CanManageWorkerEnv() {
		resp.Env = nil
		resp.EnvEditable = false
	}
	if caller != nil &&
		(caller.Role == auth.RoleTeamLeader || caller.Role == auth.RoleHuman) &&
		!caller.WorkerReadable(resp.Team, resp.Name) {
		// W8: 404 (not 403) so scoped callers cannot probe existence.
		h.deny(w, r, action, http.StatusNotFound, httputil.CodeNotFound, "get worker: not found")
		return
	}
	if caller != nil && caller.IsWorkerScoped() {
		sanitizeWorkerResponseForL3(&resp)
	}
	httputil.WriteJSON(w, http.StatusOK, resp)
}

// getMissingRow handles the row-less get: the controller's execution view
// is the fallback source (D110).
func (h *Handler) getMissingRow(w http.ResponseWriter, r *http.Request, action string, caller *auth.Identity, name string) {
	ctx := r.Context()
	exec, aerr := h.execution(ctx, name)
	if aerr != nil || !exec.Found {
		// Upstream 404 or unreachable and no local row: not found.
		h.deny(w, r, action, http.StatusNotFound, httputil.CodeNotFound, "get worker: not found")
		return
	}
	if exec.Spec != nil {
		if err := h.Store.InsertFromSpec(ctx, name, exec.Spec, exec.SpecHash); err != nil {
			h.Log.Warn("best-effort insert from execution failed", "worker", name, "err", err)
		}
	}
	row, err := h.Store.Get(ctx, name)
	if err != nil {
		h.deny(w, r, action, http.StatusNotFound, httputil.CodeNotFound, "get worker: not found")
		return
	}
	h.serveWorker(w, r, action, caller, row)
}

// execution calls the controller's execution view; a nil *Execution means
// the upstream was unreachable (aerr non-nil) or the worker is unknown.
func (h *Handler) execution(ctx context.Context, name string) (exec *adapter.Execution, aerr error) {
	if h.Adapter == nil {
		return nil, errors.New("no adapter")
	}
	return h.Adapter.Execution(ctx, name)
}

// lazyRefresh re-reads the spec from the controller when the stored
// spec_hash no longer matches (write-through lag). It returns the row to
// serve: nil when the worker is gone upstream (soft-deleted), the original
// row when the upstream is unreachable, a refreshed row otherwise.
func (h *Handler) lazyRefresh(ctx context.Context, name string, row *WorkerRow) *WorkerRow {
	exec, err := h.execution(ctx, name)
	switch {
	case errors.Is(err, adapter.ErrNotFound):
		// Upstream 404: the row is stale → soft-delete (kept for audit /
		// idempotency).
		if err := h.Store.SoftDelete(ctx, name); err != nil {
			h.Log.Warn("soft-delete on upstream 404 failed", "worker", name, "err", err)
		}
		return nil
	case err != nil:
		// Unreachable: serve the DB row as-is (stale but available).
		return row
	case !exec.Found:
		if err := h.Store.SoftDelete(ctx, name); err != nil {
			h.Log.Warn("soft-delete on found=false failed", "worker", name, "err", err)
		}
		return nil
	}
	if exec.Spec == nil || exec.SpecHash == "" || exec.SpecHash == row.SpecHash {
		return row
	}
	if err := h.Store.RefreshSpec(ctx, name, exec.Spec, exec.SpecHash); err != nil {
		h.Log.Warn("lazy refresh failed", "worker", name, "err", err)
		return row
	}
	if fresh, err := h.Store.Get(ctx, name); err == nil {
		return fresh
	}
	return row
}

// sanitizeWorkerResponseForL3 / sanitizeMCPURLForL3 are VERBATIM mirrors of
// the controller's (resource_handler.go): an L3 reader never sees MCP
// endpoint credentials — query, fragment and userinfo are dropped
// wholesale; an unparseable/relative/hostless URL is omitted entirely.
func sanitizeWorkerResponseForL3(resp *WorkerResponse) {
	for i := range resp.McpServers {
		resp.McpServers[i].URL = sanitizeMCPURLForL3(resp.McpServers[i].URL)
	}
}

func sanitizeMCPURLForL3(raw string) string {
	if raw == "" {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil || !u.IsAbs() || u.Host == "" {
		return ""
	}
	if u.User == nil && u.RawQuery == "" && u.Fragment == "" {
		return raw
	}
	u.User = nil
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	return u.String()
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
