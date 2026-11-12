// Package resources is the R1 resources module (29 号): the res.workers
// repository and the five public worker routes (58 §1).
//
// Response shapes below are VERBATIM mirrors of agentteams-controller
// internal/server/types.go (WorkerResponse, the ?fields= views and their
// projection methods, parseWorkerListFields) so the native list/get/create
// bodies stay byte-comparable with the controller's (G1, 58 §6). R1
// response gaps (frozen 47-column DDL has no storage): role,
// backendRuntime and exposedPorts are always omitted from service rows;
// team/matrixUserID/roomID arrive via the status callback.
package resources

import (
	"fmt"
	"strings"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/adapter"
)

// ExposedPortInfo mirrors the controller's type (port/domain).
type ExposedPortInfo = adapter.ExposedPort

// WorkerResponse mirrors agentteams-controller internal/server
// WorkerResponse field-for-field (43 fields, same order, same tags).
type WorkerResponse struct {
	EnvEditable                  bool              `json:"envEditable"`
	Env                          map[string]string `json:"env,omitempty"`
	Name                         string            `json:"name"`
	WorkerName                   string            `json:"workerName,omitempty"`
	Phase                        string            `json:"phase"`
	ContainerManaged             bool              `json:"containerManaged"`
	State                        string            `json:"state,omitempty"` // desired lifecycle state
	Model                        string            `json:"model,omitempty"`
	ModelProvider                string            `json:"modelProvider,omitempty"`
	SubagentModel                string            `json:"subagentModel,omitempty"`
	LlmStreamFirstContentTimeout string            `json:"llmStreamFirstContentTimeout,omitempty"`
	LlmStreamIdleTimeout         string            `json:"llmStreamIdleTimeout,omitempty"`
	LlmMaxRetries                string            `json:"llmMaxRetries,omitempty"`
	LlmBackoffBase               string            `json:"llmBackoffBase,omitempty"`
	LlmBackoffCap                string            `json:"llmBackoffCap,omitempty"`
	LlmMaxConcurrent             string            `json:"llmMaxConcurrent,omitempty"`
	LlmMaxQpm                    string            `json:"llmMaxQpm,omitempty"`
	LlmRateLimitPause            string            `json:"llmRateLimitPause,omitempty"`
	LlmRateLimitJitter           string            `json:"llmRateLimitJitter,omitempty"`
	LlmAcquireTimeout            string            `json:"llmAcquireTimeout,omitempty"`
	Runtime                      string            `json:"runtime,omitempty"`
	// RuntimeDeprecated marks legacy runtimes that are upgrade-compat
	// only (CoPaw): new creation is rejected; migrate to QwenPaw.
	RuntimeDeprecated bool                `json:"runtimeDeprecated,omitempty"`
	Image             string              `json:"image,omitempty"`
	Identity          string              `json:"identity,omitempty"`
	Soul              string              `json:"soul,omitempty"`
	Agents            string              `json:"agents,omitempty"`
	Skills            []string            `json:"skills,omitempty"`
	McpServers        []adapter.MCPServer `json:"mcpServers,omitempty"`
	Package           string              `json:"package,omitempty"`
	// BackendRuntime has no R1 storage column and is always omitted.
	BackendRuntime string                     `json:"backendRuntime,omitempty"`
	ChannelPolicy  *adapter.ChannelPolicySpec `json:"channelPolicy,omitempty"`
	ContainerState string                     `json:"containerState,omitempty"`
	MatrixUserID   string                     `json:"matrixUserID,omitempty"`
	RoomID         string                     `json:"roomID,omitempty"`
	Message        string                     `json:"message,omitempty"`
	LastActiveAt   string                     `json:"lastActiveAt,omitempty"`
	// AgentStatus is the runtime task-level state reported by the worker
	// heartbeat: "idle" / "running" / "disabled"; empty = not reported.
	AgentStatus      string `json:"agentStatus,omitempty"`
	RunningTaskCount *int   `json:"runningTaskCount,omitempty"`
	LastRunAt        string `json:"lastRunAt,omitempty"`
	LastFinishAt     string `json:"lastFinishAt,omitempty"`
	// ExposedPorts has no R1 storage column and is always omitted.
	ExposedPorts []ExposedPortInfo `json:"exposedPorts,omitempty"`
	Team         string            `json:"team,omitempty"`
	// Role has no R1 storage column and is always omitted.
	Role string `json:"role,omitempty"`
}

// WorkerListResponse is the GET /api/v1/workers default (fields=all) body.
type WorkerListResponse struct {
	Workers []WorkerResponse `json:"workers"`
	Total   int              `json:"total"`
}

// workerListProjection is the GET /api/v1/workers envelope for a ?fields=
// projection: the same workers/total wrapping, each row reduced to the
// requested view.
type workerListProjection struct {
	Workers []any `json:"workers"`
	Total   int   `json:"total"`
}

// --- Worker list projection views (GET /api/v1/workers?fields=...) ---
//
// Verbatim mirrors of the controller's view structs (same fields, same
// order, same tags) so projected bodies stay byte-stable (issue #1475
// contract).

// WorkerSpecView is the fields=spec projection of a worker.
type WorkerSpecView struct {
	Name                         string            `json:"name"`
	WorkerName                   string            `json:"workerName,omitempty"`
	ContainerManaged             bool              `json:"containerManaged"`
	State                        string            `json:"state,omitempty"`
	Model                        string            `json:"model,omitempty"`
	SubagentModel                string            `json:"subagentModel,omitempty"`
	LlmStreamFirstContentTimeout string            `json:"llmStreamFirstContentTimeout,omitempty"`
	LlmStreamIdleTimeout         string            `json:"llmStreamIdleTimeout,omitempty"`
	LlmMaxRetries                string            `json:"llmMaxRetries,omitempty"`
	LlmBackoffBase               string            `json:"llmBackoffBase,omitempty"`
	LlmBackoffCap                string            `json:"llmBackoffCap,omitempty"`
	LlmMaxConcurrent             string            `json:"llmMaxConcurrent,omitempty"`
	LlmMaxQpm                    string            `json:"llmMaxQpm,omitempty"`
	LlmRateLimitPause            string            `json:"llmRateLimitPause,omitempty"`
	LlmRateLimitJitter           string            `json:"llmRateLimitJitter,omitempty"`
	LlmAcquireTimeout            string            `json:"llmAcquireTimeout,omitempty"`
	Runtime                      string            `json:"runtime,omitempty"`
	RuntimeDeprecated            bool              `json:"runtimeDeprecated,omitempty"`
	Image                        string            `json:"image,omitempty"`
	Identity                     string            `json:"identity,omitempty"`
	Package                      string            `json:"package,omitempty"`
	BackendRuntime               string            `json:"backendRuntime,omitempty"`
	MatrixUserID                 string            `json:"matrixUserID,omitempty"`
	RoomID                       string            `json:"roomID,omitempty"`
	ExposedPorts                 []ExposedPortInfo `json:"exposedPorts,omitempty"`
	Team                         string            `json:"team,omitempty"`
	Role                         string            `json:"role,omitempty"`
}

// WorkerStatusView is the fields=status projection of a worker.
type WorkerStatusView struct {
	Name             string `json:"name"`
	WorkerName       string `json:"workerName,omitempty"`
	Phase            string `json:"phase"`
	ContainerState   string `json:"containerState,omitempty"`
	Message          string `json:"message,omitempty"`
	LastActiveAt     string `json:"lastActiveAt,omitempty"`
	AgentStatus      string `json:"agentStatus,omitempty"`
	RunningTaskCount *int   `json:"runningTaskCount,omitempty"`
	LastRunAt        string `json:"lastRunAt,omitempty"`
	LastFinishAt     string `json:"lastFinishAt,omitempty"`
	Team             string `json:"team,omitempty"`
	Role             string `json:"role,omitempty"`
}

// WorkerSpecStatusView is the fields=spec,status projection: the union of
// WorkerSpecView and WorkerStatusView in WorkerResponse field order.
type WorkerSpecStatusView struct {
	Name                         string            `json:"name"`
	WorkerName                   string            `json:"workerName,omitempty"`
	Phase                        string            `json:"phase"`
	ContainerManaged             bool              `json:"containerManaged"`
	State                        string            `json:"state,omitempty"`
	Model                        string            `json:"model,omitempty"`
	SubagentModel                string            `json:"subagentModel,omitempty"`
	LlmStreamFirstContentTimeout string            `json:"llmStreamFirstContentTimeout,omitempty"`
	LlmStreamIdleTimeout         string            `json:"llmStreamIdleTimeout,omitempty"`
	LlmMaxRetries                string            `json:"llmMaxRetries,omitempty"`
	LlmBackoffBase               string            `json:"llmBackoffBase,omitempty"`
	LlmBackoffCap                string            `json:"llmBackoffCap,omitempty"`
	LlmMaxConcurrent             string            `json:"llmMaxConcurrent,omitempty"`
	LlmMaxQpm                    string            `json:"llmMaxQpm,omitempty"`
	LlmRateLimitPause            string            `json:"llmRateLimitPause,omitempty"`
	LlmRateLimitJitter           string            `json:"llmRateLimitJitter,omitempty"`
	LlmAcquireTimeout            string            `json:"llmAcquireTimeout,omitempty"`
	Runtime                      string            `json:"runtime,omitempty"`
	RuntimeDeprecated            bool              `json:"runtimeDeprecated,omitempty"`
	Image                        string            `json:"image,omitempty"`
	Identity                     string            `json:"identity,omitempty"`
	Package                      string            `json:"package,omitempty"`
	BackendRuntime               string            `json:"backendRuntime,omitempty"`
	ContainerState               string            `json:"containerState,omitempty"`
	MatrixUserID                 string            `json:"matrixUserID,omitempty"`
	RoomID                       string            `json:"roomID,omitempty"`
	Message                      string            `json:"message,omitempty"`
	LastActiveAt                 string            `json:"lastActiveAt,omitempty"`
	AgentStatus                  string            `json:"agentStatus,omitempty"`
	RunningTaskCount             *int              `json:"runningTaskCount,omitempty"`
	LastRunAt                    string            `json:"lastRunAt,omitempty"`
	LastFinishAt                 string            `json:"lastFinishAt,omitempty"`
	ExposedPorts                 []ExposedPortInfo `json:"exposedPorts,omitempty"`
	Team                         string            `json:"team,omitempty"`
	Role                         string            `json:"role,omitempty"`
}

// SpecView projects a full worker response down to its stable
// configuration fields (GET /api/v1/workers?fields=spec).
func (r WorkerResponse) SpecView() WorkerSpecView {
	return WorkerSpecView{
		Name:                         r.Name,
		WorkerName:                   r.WorkerName,
		ContainerManaged:             r.ContainerManaged,
		State:                        r.State,
		Model:                        r.Model,
		SubagentModel:                r.SubagentModel,
		LlmStreamFirstContentTimeout: r.LlmStreamFirstContentTimeout,
		LlmStreamIdleTimeout:         r.LlmStreamIdleTimeout,
		LlmMaxRetries:                r.LlmMaxRetries,
		LlmBackoffBase:               r.LlmBackoffBase,
		LlmBackoffCap:                r.LlmBackoffCap,
		LlmMaxConcurrent:             r.LlmMaxConcurrent,
		LlmMaxQpm:                    r.LlmMaxQpm,
		LlmRateLimitPause:            r.LlmRateLimitPause,
		LlmRateLimitJitter:           r.LlmRateLimitJitter,
		LlmAcquireTimeout:            r.LlmAcquireTimeout,
		Runtime:                      r.Runtime,
		RuntimeDeprecated:            r.RuntimeDeprecated,
		Image:                        r.Image,
		Identity:                     r.Identity,
		Package:                      r.Package,
		BackendRuntime:               r.BackendRuntime,
		MatrixUserID:                 r.MatrixUserID,
		RoomID:                       r.RoomID,
		ExposedPorts:                 r.ExposedPorts,
		Team:                         r.Team,
		Role:                         r.Role,
	}
}

// StatusView projects a full worker response down to its volatile runtime
// fields (GET /api/v1/workers?fields=status).
func (r WorkerResponse) StatusView() WorkerStatusView {
	return WorkerStatusView{
		Name:             r.Name,
		WorkerName:       r.WorkerName,
		Phase:            r.Phase,
		ContainerState:   r.ContainerState,
		Message:          r.Message,
		LastActiveAt:     r.LastActiveAt,
		AgentStatus:      r.AgentStatus,
		RunningTaskCount: r.RunningTaskCount,
		LastRunAt:        r.LastRunAt,
		LastFinishAt:     r.LastFinishAt,
		Team:             r.Team,
		Role:             r.Role,
	}
}

// SpecStatusView projects a full worker response down to the spec+status
// union (GET /api/v1/workers?fields=spec,status).
func (r WorkerResponse) SpecStatusView() WorkerSpecStatusView {
	return WorkerSpecStatusView{
		Name:                         r.Name,
		WorkerName:                   r.WorkerName,
		Phase:                        r.Phase,
		ContainerManaged:             r.ContainerManaged,
		State:                        r.State,
		Model:                        r.Model,
		SubagentModel:                r.SubagentModel,
		LlmStreamFirstContentTimeout: r.LlmStreamFirstContentTimeout,
		LlmStreamIdleTimeout:         r.LlmStreamIdleTimeout,
		LlmMaxRetries:                r.LlmMaxRetries,
		LlmBackoffBase:               r.LlmBackoffBase,
		LlmBackoffCap:                r.LlmBackoffCap,
		LlmMaxConcurrent:             r.LlmMaxConcurrent,
		LlmMaxQpm:                    r.LlmMaxQpm,
		LlmRateLimitPause:            r.LlmRateLimitPause,
		LlmRateLimitJitter:           r.LlmRateLimitJitter,
		LlmAcquireTimeout:            r.LlmAcquireTimeout,
		Runtime:                      r.Runtime,
		RuntimeDeprecated:            r.RuntimeDeprecated,
		Image:                        r.Image,
		Identity:                     r.Identity,
		Package:                      r.Package,
		BackendRuntime:               r.BackendRuntime,
		ContainerState:               r.ContainerState,
		MatrixUserID:                 r.MatrixUserID,
		RoomID:                       r.RoomID,
		Message:                      r.Message,
		LastActiveAt:                 r.LastActiveAt,
		AgentStatus:                  r.AgentStatus,
		RunningTaskCount:             r.RunningTaskCount,
		LastRunAt:                    r.LastRunAt,
		LastFinishAt:                 r.LastFinishAt,
		ExposedPorts:                 r.ExposedPorts,
		Team:                         r.Team,
		Role:                         r.Role,
	}
}

// --- ?fields= parsing (verbatim mirror of the controller) ---

type workerFields int

const (
	workerFieldsAll workerFields = iota
	workerFieldsSpec
	workerFieldsStatus
	workerFieldsSpecStatus
)

// parseWorkerListFields mirrors agentteams-controller
// resource_handler.go parseWorkerListFields: fail-closed on unknown
// tokens; empty tokens are ignored; "all" cannot be combined.
func parseWorkerListFields(raw string) (workerFields, error) {
	const valid = "spec, status, all"
	spec, status, all := false, false, false
	for _, token := range strings.Split(raw, ",") {
		token = strings.TrimSpace(token)
		switch token {
		case "":
		case "spec":
			spec = true
		case "status":
			status = true
		case "all":
			all = true
		default:
			return 0, fmt.Errorf("invalid fields value %q: valid values are %s", token, valid)
		}
	}
	if all && (spec || status) {
		return 0, fmt.Errorf("invalid fields value: %q cannot be combined with other values; valid values are %s", "all", valid)
	}
	switch {
	case spec && status:
		return workerFieldsSpecStatus, nil
	case spec:
		return workerFieldsSpec, nil
	case status:
		return workerFieldsStatus, nil
	default:
		return workerFieldsAll, nil
	}
}

// projectWorkerListRow reduces one list row to the requested view.
func projectWorkerListRow(resp WorkerResponse, views workerFields) any {
	switch views {
	case workerFieldsSpec:
		return resp.SpecView()
	case workerFieldsStatus:
		return resp.StatusView()
	default: // workerFieldsSpecStatus
		return resp.SpecStatusView()
	}
}

// CreateWorkerRequest mirrors the controller's create body (same field set
// and tags) so a client can POST the same payload to either service.
type CreateWorkerRequest struct {
	Env                          map[string]string                  `json:"env,omitempty"`
	Name                         string                             `json:"name"`
	WorkerName                   string                             `json:"workerName,omitempty"`
	Model                        string                             `json:"model,omitempty"`
	SubagentModel                string                             `json:"subagentModel,omitempty"`
	LlmStreamFirstContentTimeout string                             `json:"llmStreamFirstContentTimeout,omitempty"`
	LlmStreamIdleTimeout         string                             `json:"llmStreamIdleTimeout,omitempty"`
	ModelProvider                string                             `json:"modelProvider,omitempty"`
	Runtime                      string                             `json:"runtime,omitempty"`
	Image                        string                             `json:"image,omitempty"`
	Identity                     string                             `json:"identity,omitempty"`
	Soul                         string                             `json:"soul,omitempty"`
	Agents                       string                             `json:"agents,omitempty"`
	Skills                       []string                           `json:"skills,omitempty"`
	RemoteSkills                 []adapter.RemoteSkillSource        `json:"remoteSkills,omitempty"`
	McpServers                   []adapter.MCPServer                `json:"mcpServers,omitempty"`
	Package                      string                             `json:"package,omitempty"`
	Expose                       []adapter.ExposePort               `json:"expose,omitempty"`
	ChannelPolicy                *adapter.ChannelPolicySpec         `json:"channelPolicy,omitempty"`
	Resources                    *adapter.AgentResourceRequirements `json:"resources,omitempty"`
	LlmMaxRetries                string                             `json:"llmMaxRetries,omitempty"`
	LlmBackoffBase               string                             `json:"llmBackoffBase,omitempty"`
	LlmBackoffCap                string                             `json:"llmBackoffCap,omitempty"`
	LlmMaxConcurrent             string                             `json:"llmMaxConcurrent,omitempty"`
	LlmMaxQpm                    string                             `json:"llmMaxQpm,omitempty"`
	LlmRateLimitPause            string                             `json:"llmRateLimitPause,omitempty"`
	LlmRateLimitJitter           string                             `json:"llmRateLimitJitter,omitempty"`
	LlmAcquireTimeout            string                             `json:"llmAcquireTimeout,omitempty"`
	ContainerManaged             *bool                              `json:"containerManaged,omitempty"`
	State                        *string                            `json:"state,omitempty"` // desired lifecycle state: Running, Sleeping, Stopped
}

// Inbound status report — re-exported for handler use (58 §5).
type StatusReport = adapter.StatusReport
