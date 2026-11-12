package adapter

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
)

// Errors surfaced by the controller adapter (58 §5).
var (
	// ErrUnauthenticated: token-review answered 401 (invalid/expired token).
	// The service maps it to the public 401 `unauthenticated` as-is.
	ErrUnauthenticated = errors.New("adapter: token not authenticated")
	// ErrNotFound: GET execution answered 404 — the controller does not
	// know this worker (get-by-name then soft-deletes the stale row).
	ErrNotFound = errors.New("adapter: upstream not found")
)

// Claims is the identity payload of POST /internal/v1/token-review —
// the 42 号 claims structure (sub / role / teams / accessibleTeams /
// accessibleWorkers / capabilities / token_jti). Username carries the
// canonical caller name (the service derives Identity.Username from it,
// falling back to sub).
type Claims struct {
	Sub               string   `json:"sub"`
	Username          string   `json:"username,omitempty"`
	Role              string   `json:"role"`
	Teams             []string `json:"teams,omitempty"`
	AccessibleTeams   []string `json:"accessibleTeams,omitempty"`
	AccessibleWorkers []string `json:"accessibleWorkers,omitempty"`
	Capabilities      []string `json:"capabilities,omitempty"`
	TokenJTI          string   `json:"token_jti,omitempty"`
}

// SpecSnapshot is the canonical worker spec serialization: the exact field
// set and order hashed into res.workers.spec_hash (58 §4.1: "sha256(spec
// 序列化)"). It doubles as the payload sent to the controller on provision
// and the refresh source on lazy-read (58 §1.3/§5).
type SpecSnapshot struct {
	Env                          map[string]string          `json:"env,omitempty"`
	WorkerName                   string                     `json:"workerName,omitempty"`
	Model                        string                     `json:"model,omitempty"`
	ModelProvider                string                     `json:"modelProvider,omitempty"`
	SubagentModel                string                     `json:"subagentModel,omitempty"`
	LlmStreamFirstContentTimeout string                     `json:"llmStreamFirstContentTimeout,omitempty"`
	LlmStreamIdleTimeout         string                     `json:"llmStreamIdleTimeout,omitempty"`
	LlmMaxRetries                string                     `json:"llmMaxRetries,omitempty"`
	LlmBackoffBase               string                     `json:"llmBackoffBase,omitempty"`
	LlmBackoffCap                string                     `json:"llmBackoffCap,omitempty"`
	LlmMaxConcurrent             string                     `json:"llmMaxConcurrent,omitempty"`
	LlmMaxQpm                    string                     `json:"llmMaxQpm,omitempty"`
	LlmRateLimitPause            string                     `json:"llmRateLimitPause,omitempty"`
	LlmRateLimitJitter           string                     `json:"llmRateLimitJitter,omitempty"`
	LlmAcquireTimeout            string                     `json:"llmAcquireTimeout,omitempty"`
	Runtime                      string                     `json:"runtime,omitempty"`
	Image                        string                     `json:"image,omitempty"`
	Identity                     string                     `json:"identity,omitempty"`
	Soul                         string                     `json:"soul,omitempty"`
	Agents                       string                     `json:"agents,omitempty"`
	Skills                       []string                   `json:"skills,omitempty"`
	RemoteSkills                 []RemoteSkillSource        `json:"remoteSkills,omitempty"`
	McpServers                   []MCPServer                `json:"mcpServers,omitempty"`
	Package                      string                     `json:"package,omitempty"`
	Expose                       []ExposePort               `json:"expose,omitempty"`
	ChannelPolicy                *ChannelPolicySpec         `json:"channelPolicy,omitempty"`
	Resources                    *AgentResourceRequirements `json:"resources,omitempty"`
	ContainerManaged             bool                       `json:"containerManaged"`
	State                        string                     `json:"state,omitempty"`
}

// Hash is the canonical spec_hash: sha256 of the JSON serialization, hex.
func (s SpecSnapshot) Hash() string {
	b, err := json.Marshal(s)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// RemoteSkillSource mirrors agentteams-controller api/v1beta1 (same JSON
// tags) so payload bytes stay comparable across the wire.
type RemoteSkillSource struct {
	Source   string        `json:"source"`
	AuthType string        `json:"authType,omitempty"`
	Skills   []RemoteSkill `json:"skills"`
}

// RemoteSkill mirrors api/v1beta1.RemoteSkill.
type RemoteSkill struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	Label   string `json:"label,omitempty"`
}

// MCPServer mirrors api/v1beta1.MCPServer.
type MCPServer struct {
	Name      string `json:"name"`
	URL       string `json:"url"`
	Transport string `json:"transport,omitempty"`
}

// ExposePort mirrors api/v1beta1.ExposePort.
type ExposePort struct {
	Port     int    `json:"port"`
	Protocol string `json:"protocol,omitempty"`
}

// ChannelPolicySpec mirrors api/v1beta1.ChannelPolicySpec.
type ChannelPolicySpec struct {
	GroupAllowExtra []string `json:"groupAllowExtra,omitempty"`
	GroupDenyExtra  []string `json:"groupDenyExtra,omitempty"`
	DmAllowExtra    []string `json:"dmAllowExtra,omitempty"`
	DmDenyExtra     []string `json:"dmDenyExtra,omitempty"`
}

// AgentResourceRequirements mirrors api/v1beta1.AgentResourceRequirements.
type AgentResourceRequirements struct {
	Requests AgentResourceValues `json:"requests,omitempty"`
	Limits   AgentResourceValues `json:"limits,omitempty"`
}

// AgentResourceValues mirrors api/v1beta1.AgentResourceValues.
type AgentResourceValues struct {
	CPU    string `json:"cpu,omitempty"`
	Memory string `json:"memory,omitempty"`
}

// ProvisionPayload is the POST /internal/v1/workers/{name}/provision body.
// The controller is idempotent on (name, generation): a repeat delivery
// with the same pair is a direct success (58 §5).
type ProvisionPayload struct {
	Name       string       `json:"name"`
	Generation int64        `json:"generation"`
	SpecHash   string       `json:"specHash"`
	Spec       SpecSnapshot `json:"spec"`
}

// DeprovisionPayload is the POST /internal/v1/workers/{name}/deprovision
// body. Idempotency contract as provision.
type DeprovisionPayload struct {
	Name       string `json:"name"`
	Generation int64  `json:"generation"`
}

// ExposedPort mirrors api/v1beta1.ExposedPortStatus.
type ExposedPort struct {
	Port   int    `json:"port"`
	Domain string `json:"domain"`
}

// Execution is the GET /internal/v1/workers/{name}/execution response —
// used for outbox retry decisions and get-by-name lazy refresh (58 §1.3/§5).
// The controller-side implementation is the counterparty of this frozen
// client contract (R1-2 defines the shape; the controller implements it
// without any public API change).
type Execution struct {
	Found            bool          `json:"found"`
	Name             string        `json:"name"`
	Generation       int64         `json:"generation,omitempty"`
	SpecHash         string        `json:"specHash,omitempty"`
	Spec             *SpecSnapshot `json:"spec,omitempty"`
	Phase            string        `json:"phase,omitempty"`
	ContainerState   string        `json:"containerState,omitempty"`
	MatrixUserID     string        `json:"matrixUserId,omitempty"`
	RoomID           string        `json:"roomId,omitempty"`
	LastActiveAt     string        `json:"lastActiveAt,omitempty"`
	AgentStatus      string        `json:"agentStatus,omitempty"`
	RunningTaskCount *int          `json:"runningTaskCount,omitempty"`
	LastRunAt        string        `json:"lastRunAt,omitempty"`
	LastFinishAt     string        `json:"lastFinishAt,omitempty"`
	Message          string        `json:"message,omitempty"`
	ExposedPorts     []ExposedPort `json:"exposedPorts,omitempty"`
	BackendRuntime   string        `json:"backendRuntime,omitempty"`
	// TeamSlug is the first-hit team membership (C3 cache refresh).
	TeamSlug string `json:"teamSlug,omitempty"`
}

// StatusReport is the POST /internal/v1/workers/status body pushed by the
// controller (observed-state write-back, 58 §5). `generation` below the
// stored value is dropped (out-of-order guard).
type StatusReport struct {
	Name             string `json:"name"`
	Generation       int64  `json:"generation"`
	Phase            string `json:"phase,omitempty"`
	ContainerState   string `json:"containerState,omitempty"`
	MatrixUserID     string `json:"matrixUserId,omitempty"`
	RoomID           string `json:"roomId,omitempty"`
	LastActiveAt     string `json:"lastActiveAt,omitempty"`
	AgentStatus      string `json:"agentStatus,omitempty"`
	RunningTaskCount *int   `json:"runningTaskCount,omitempty"`
	LastRunAt        string `json:"lastRunAt,omitempty"`
	LastFinishAt     string `json:"lastFinishAt,omitempty"`
	Message          string `json:"message,omitempty"`
	TeamSlug         string `json:"teamSlug,omitempty"`
}
