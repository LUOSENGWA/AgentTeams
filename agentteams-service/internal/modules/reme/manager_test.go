package reme

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"
)

// The running cap is enforced at Activate (design doc 10 §6): with
// REME_MAX_AGENTS ready processes, another activation fails closed.
func TestActivateFailsClosedAtCapacity(t *testing.T) {
	rows := []*AgentConfig{
		{AgentID: "agent-a", Status: StatusRunning, Version: 1},
		{AgentID: "agent-b", Status: StatusProvisioned, Version: 1},
	}
	m := NewManager(newFakeStore(rows...), Config{MaxAgents: 1}, nil)
	// A ready process: Activate only counts "running" with a live cmd.
	m.procs["agent-a"] = &proc{cfg: rows[0], state: "running", cmd: &exec.Cmd{Process: &os.Process{Pid: 1}}}
	if err := m.Activate(context.Background(), "agent-b"); !errors.Is(err, ErrAtCapacity) {
		t.Fatalf("Activate at capacity = %v, want ErrAtCapacity", err)
	}
}

// RotateToken on a stopped agent only rewrites the durable row (no
// process restart); the next Activate spawns with the new token.
func TestRotateTokenStoppedAgent(t *testing.T) {
	row := &AgentConfig{AgentID: "agent-a", APIToken: "old-token", Status: StatusProvisioned, Version: 1}
	m := NewManager(newFakeStore(row), Config{}, nil)
	token, err := m.RotateToken(context.Background(), "agent-a")
	if err != nil {
		t.Fatalf("RotateToken: %v", err)
	}
	if token == "" || token == "old-token" {
		t.Fatalf("rotated token = %q, want a fresh value", token)
	}
	if len(token) != 32 {
		t.Fatalf("rotated token length = %d, want 32 hex chars", len(token))
	}
	cfg, err := m.store.Get(context.Background(), "agent-a")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.APIToken != token || cfg.Version != 2 || cfg.Status != StatusProvisioned {
		t.Fatalf("row after rotation = %+v, want token=%q version=2 status unchanged", cfg, token)
	}
	// Unknown agent: ErrNotFound.
	if _, err := m.RotateToken(context.Background(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RotateToken(missing) err = %v, want ErrNotFound", err)
	}
	// Invalid id.
	if _, err := m.RotateToken(context.Background(), "bad/id"); err == nil {
		t.Fatal("RotateToken(bad/id): want error")
	}
}

// Activation locks are per agent: holding one agent's lock must not block a
// different agent's Activate (the old manager-wide mutex did).
func TestActivateLocksArePerAgent(t *testing.T) {
	rows := []*AgentConfig{
		{AgentID: "agent-a", Status: StatusProvisioned, Version: 1},
		{AgentID: "agent-b", Status: StatusProvisioned, Version: 1},
	}
	m := NewManager(newFakeStore(rows...), Config{MaxAgents: 8}, nil)
	m.activateLock("agent-a").Lock()
	defer m.activateLock("agent-a").Unlock()

	done := make(chan error, 1)
	go func() { done <- m.Activate(context.Background(), "agent-b") }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Activate without a configured VenvBin must fail")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Activate(agent-b) blocked on agent-a's activation lock")
	}
}

// Explicit LLM_* config replaces (never duplicates) inherited values in
// the spawn environment; unset fields keep the inherited behaviour.
func TestSpawnEnvExplicitLLMOverridesInherited(t *testing.T) {
	t.Setenv("LLM_BACKEND", "stale-backend")
	t.Setenv("LLM_MODEL_NAME", "stale-model")
	t.Setenv("LLM_API_KEY", "stale-key")
	t.Setenv("LLM_BASE_URL", "http://stale.invalid/v1")
	t.Setenv("REME_API_TOKEN", "stale-token")
	t.Setenv("UNRELATED_KEEP", "yes")

	m := NewManager(nil, Config{
		LLMBackend:   "openai",
		LLMModelName: "qwen3.5-4b-q8",
		LLMAPIKey:    "explicit-key",
		LLMBaseURL:   "http://192.168.54.107:6867/v1",
	}, nil)
	env := m.spawnEnv("dsh-lab-lead", "agent-token")

	count := func(key string) (int, string) {
		n, val := 0, ""
		for _, kv := range env {
			if k, v, ok := cutEnv(kv); ok && k == key {
				n++
				val = v
			}
		}
		return n, val
	}
	for key, want := range map[string]string{
		"LLM_BACKEND":    "openai",
		"LLM_MODEL_NAME": "qwen3.5-4b-q8",
		"LLM_API_KEY":    "explicit-key",
		"LLM_BASE_URL":   "http://192.168.54.107:6867/v1",
		"REME_API_TOKEN": "agent-token",
		"APP_NAME":       "ReMe-dsh-lab-lead",
		"UNRELATED_KEEP": "yes",
	} {
		if n, got := count(key); n != 1 || got != want {
			t.Fatalf("%s: %d occurrence(s) value=%q, want exactly 1 x %q", key, n, got, want)
		}
	}
}

func TestSpawnEnvNoExplicitLLMInherits(t *testing.T) {
	t.Setenv("LLM_BACKEND", "inherited-backend")
	m := NewManager(nil, Config{}, nil)
	found := false
	for _, kv := range m.spawnEnv("agent-a", "tok") {
		if kv == "LLM_BACKEND=inherited-backend" {
			found = true
		}
		if kv == "LLM_BACKEND=" || kv == "LLM_API_KEY=" {
			t.Fatalf("empty explicit pair injected: %q", kv)
		}
	}
	if !found {
		t.Fatal("inherited LLM_BACKEND dropped when no explicit config set")
	}
}

func TestLLMConfigCompleteness(t *testing.T) {
	if (Config{}).llmConfigured() {
		t.Fatal("empty config reported complete")
	}
	if !(Config{LLMBackend: "b", LLMModelName: "m", LLMAPIKey: "k", LLMBaseURL: "u"}).llmConfigured() {
		t.Fatal("all four set not reported complete")
	}
	if got := (Config{LLMBackend: "b"}).llmEnvPairs(); len(got) != 1 || got[0] != [2]string{"LLM_BACKEND", "b"} {
		t.Fatalf("partial llmEnvPairs = %v", got)
	}
	if got := (Config{}).llmEnvPairs(); len(got) != 0 {
		t.Fatalf("empty llmEnvPairs = %v", got)
	}
}

func cutEnv(kv string) (string, string, bool) {
	for i := 0; i < len(kv); i++ {
		if kv[i] == '=' {
			return kv[:i], kv[i+1:], true
		}
	}
	return "", "", false
}
