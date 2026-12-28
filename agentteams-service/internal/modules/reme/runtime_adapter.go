package reme

// runtime_adapter.go is the W3 runtime adapter (T-09, map §2.2 item 22).
//
// The agent's ReMe workspace is runtime-neutral: one canonical
// workspace_dir per agent ("/data/reme/<agent>"), holding memory/ and
// digest/ only. A runtime switch changes only which adapter points at
// that workspace — stop the old runtime, start the new one with the
// same workspace_dir. There is no export/import on a normal switch, and
// only one runtime may write the workspace at a time (single-writer).
// This file owns that pointer discipline; it does not spawn processes
// (manager.go does) and does not touch the canonical layout.
//
// Transport follows the W3 layout: QwenPaw is embedded (in-process
// ReMe), Hermes / OpenClaw / DeepSeek-Harness reach ReMe over HTTP.
// All adapters map daily notes to memory/ (daily_dir=memory) and
// digests to digest/ (digest_dir=digest), matching manager.spawn.

import (
	"errors"
	"fmt"
	"strings"
)

// RuntimeKind is one of the worker runtimes that can point at an agent
// workspace.
type RuntimeKind string

const (
	RuntimeQwenPaw         RuntimeKind = "qwenpaw"
	RuntimeHermes          RuntimeKind = "hermes"
	RuntimeOpenClaw        RuntimeKind = "openclaw"
	RuntimeDeepSeekHarness RuntimeKind = "deepseek-harness"
)

// RuntimeTransport is how a runtime reaches its ReMe workspace.
type RuntimeTransport string

const (
	TransportEmbedded RuntimeTransport = "embedded" // in-process ReMe (QwenPaw)
	TransportHTTP     RuntimeTransport = "http"     // ReMe over HTTP (others)
)

// RuntimeAdapterSpec is the resolved pointer for one runtime: the
// canonical workspace plus the transport and directory mapping. The
// workspace_dir is identical for every runtime of the same agent.
type RuntimeAdapterSpec struct {
	Kind         RuntimeKind
	Transport    RuntimeTransport
	WorkspaceDir string
	DailyDir     string // always "memory" (W3 canonical layout)
	DigestDir    string // always "digest"
}

// IsKnownRuntimeKind reports whether kind is a supported runtime.
func IsKnownRuntimeKind(kind RuntimeKind) bool {
	switch kind {
	case RuntimeQwenPaw, RuntimeHermes, RuntimeOpenClaw, RuntimeDeepSeekHarness:
		return true
	}
	return false
}

// ResolveRuntimeAdapter resolves the adapter pointer for agentID under
// kind. The workspace_dir depends only on the agent identity, never on
// the runtime, so switching runtimes keeps the same pointer target.
func ResolveRuntimeAdapter(agentID string, kind RuntimeKind) (*RuntimeAdapterSpec, error) {
	if strings.TrimSpace(agentID) == "" {
		return nil, errors.New("reme: runtime adapter: agent id is empty")
	}
	if strings.ContainsAny(agentID, "/\\") || strings.Contains(agentID, "..") {
		return nil, fmt.Errorf("reme: runtime adapter: invalid agent id %q", agentID)
	}
	if !IsKnownRuntimeKind(kind) {
		return nil, fmt.Errorf("reme: runtime adapter: unknown runtime %q", kind)
	}
	transport := TransportHTTP
	if kind == RuntimeQwenPaw {
		transport = TransportEmbedded
	}
	return &RuntimeAdapterSpec{
		Kind:         kind,
		Transport:    transport,
		WorkspaceDir: "/data/reme/" + agentID,
		DailyDir:     "memory",
		DigestDir:    "digest",
	}, nil
}

// RuntimeSwitchPlan is a pointer-only runtime switch: the old runtime
// stops, the new runtime starts on the same workspace_dir. No data is
// exported or imported.
type RuntimeSwitchPlan struct {
	FromRuntime  RuntimeKind
	ToRuntime    RuntimeKind
	WorkspaceDir string
	Steps        []string
}

// PlanRuntimeSwitch plans switching agent's runtime from -> to on
// workspaceDir. active is the runtime currently writing the workspace
// ("" if none): a switch is allowed only when active is empty or is
// `from`, so the single-writer rule is never violated by a plan.
func PlanRuntimeSwitch(from, to RuntimeKind, workspaceDir string, active RuntimeKind) (*RuntimeSwitchPlan, error) {
	if !IsKnownRuntimeKind(from) {
		return nil, fmt.Errorf("reme: runtime switch: unknown source runtime %q", from)
	}
	if !IsKnownRuntimeKind(to) {
		return nil, fmt.Errorf("reme: runtime switch: unknown target runtime %q", to)
	}
	if from == to {
		return nil, fmt.Errorf("reme: runtime switch: %q to %q is a no-op", from, to)
	}
	if strings.TrimSpace(workspaceDir) == "" {
		return nil, errors.New("reme: runtime switch: workspace_dir is empty")
	}
	if active != "" && active != from {
		return nil, fmt.Errorf("reme: runtime switch: single-writer violation: %q is writing the workspace, not %q", active, from)
	}
	return &RuntimeSwitchPlan{
		FromRuntime:  from,
		ToRuntime:    to,
		WorkspaceDir: workspaceDir,
		Steps: []string{
			"stop runtime " + string(from),
			"start runtime " + string(to) + " with workspace_dir=" + workspaceDir,
			"no export/import: the canonical workspace is shared by pointer",
		},
	}, nil
}
