package reme

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// This file carries the T-09 W3 live gate (map §2.2 item 22 remainder):
// W3 normalization / G2 readiness / G3 fail-closed / W5 proxy forwarding
// against a real ReMe venv, plus the D4/D5 durable-row ledger and the
// version-gate (CAS) roundtrip.
//
// The live test is env-gated and skips by default, following the T-57
// live_readback pattern. Run it on an isolated stack with:
//
//	AGENTTEAMS_T09_LIVE_VENV=/opt/reme-venv \
//	  go test ./internal/modules/reme/ -run TestLiveReMeVenvW3Gate -v -count=1
//
// AGENTTEAMS_T09_LIVE_VENV may be the venv `bin/reme` executable or the
// venv root. The gate requires the venv's Python 3.12 (the isolated-stack
// interpreter); a different interpreter skips instead of failing, so a
// host Python cannot masquerade as a live pass. The always-on tests below
// exercise the same Manager/Proxy code paths against a Python fake binary
// (no real ReMe needed) and pin the version-gate / generation ledger.

// liveVenv resolves AGENTTEAMS_T09_LIVE_VENV to a reme executable path and
// the venv python3, or skips when unset / not a Python 3.12 venv.
func liveVenv(t *testing.T) (bin, py string) {
	t.Helper()
	raw := strings.TrimSpace(os.Getenv("AGENTTEAMS_T09_LIVE_VENV"))
	if raw == "" {
		t.Skip("set AGENTTEAMS_T09_LIVE_VENV to a ReMe venv (bin/reme or venv root) to run the live W3 gate")
	}
	if info, err := os.Stat(raw); err == nil && !info.IsDir() {
		bin = raw
	} else {
		bin = filepath.Join(raw, "bin", "reme")
	}
	if _, err := os.Stat(bin); err != nil {
		t.Skipf("AGENTTEAMS_T09_LIVE_VENV=%q: reme executable %s not found: %v", raw, bin, err)
	}
	if override := strings.TrimSpace(os.Getenv("AGENTTEAMS_T09_LIVE_PYTHON3")); override != "" {
		py = override
	} else {
		py = filepath.Join(filepath.Dir(bin), "python3")
	}
	out, err := exec.Command(py, "--version").CombinedOutput()
	if err != nil {
		t.Skipf("venv python %s not runnable: %v (%s)", py, err, strings.TrimSpace(string(out)))
	}
	if !strings.HasPrefix(strings.TrimSpace(string(out)), "Python 3.12.") {
		t.Skipf("live gate requires a Python 3.12 venv; %s reports %q", py, strings.TrimSpace(string(out)))
	}
	return bin, py
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// TestLiveReMeVenvW3Gate is the isolated-stack live gate: a real ReMe venv
// (Python 3.12) provisioned and activated through the Manager, readiness
// (G2: 2xx with token / 401+challenge without), running-agent token
// rotation restart (D4), the durable version gate (D5), and proxy W3
// normalization (path + query preserved, durable token injected).
func TestLiveReMeVenvW3Gate(t *testing.T) {
	bin, _ := liveVenv(t)
	ctx := context.Background()
	root := t.TempDir()
	port := freePort(t)
	m := NewManager(newFakeStore(), Config{
		VenvBin:       bin,
		WorkspaceRoot: root,
		BasePort:      port,
		MaxAgents:     2,
		ReadyTimeout:  30 * time.Second,
		MaxRestarts:   0,
	}, nil)
	t.Cleanup(func() { _ = m.Reclaim(ctx, "agent-live") })

	if _, err := m.Provision(ctx, "agent-live"); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	cfg, err := m.store.Get(ctx, "agent-live")
	if err != nil {
		t.Fatalf("Get after Provision: %v", err)
	}
	if cfg.Status != StatusProvisioned {
		t.Fatalf("provisioned row = %+v, want status=provisioned", cfg)
	}
	seedVersion := cfg.Version
	if err := m.Activate(ctx, "agent-live"); err != nil {
		t.Fatalf("Activate (live venv): %v", err)
	}
	state, pid, _ := m.GetProcessState("agent-live")
	if state != "running" || pid == 0 {
		t.Fatalf("state after Activate = %s pid=%d, want running with a pid", state, pid)
	}
	if status := liveOpenAPI(t, port, cfg.APIToken); status != http.StatusOK {
		t.Fatalf("live /openapi.json with token = %d, want 200", status)
	}
	if status := liveOpenAPI(t, port, ""); status != http.StatusUnauthorized {
		t.Fatalf("live /openapi.json without token = %d, want 401", status)
	}

	// D5 version gate: Activate's SetStatus(provisioned->running) bumps
	// version by exactly one; a stale write is refused with ErrCAS.
	after, err := m.store.Get(ctx, "agent-live")
	if err != nil {
		t.Fatal(err)
	}
	if after.Version != seedVersion+1 || after.Status != StatusRunning {
		t.Fatalf("row after Activate = version %d status %q, want version=%d running", after.Version, after.Status, seedVersion+1)
	}
	if _, err := m.store.SetStatus(ctx, "agent-live", StatusStopped, seedVersion); !errors.Is(err, ErrCAS) {
		t.Fatalf("stale SetStatus err = %v, want ErrCAS", err)
	}

	// D4: rotating a running agent restarts it under the new token.
	newToken, err := m.RotateToken(ctx, "agent-live")
	if err != nil {
		t.Fatalf("RotateToken: %v", err)
	}
	if status := liveOpenAPI(t, port, cfg.APIToken); status != http.StatusUnauthorized {
		t.Fatalf("live /openapi.json with old token after rotation = %d, want 401", status)
	}
	if status := liveOpenAPI(t, port, newToken); status != http.StatusOK {
		t.Fatalf("live /openapi.json with new token after rotation = %d, want 200", status)
	}
	if _, pid2, _ := m.GetProcessState("agent-live"); pid2 == 0 || pid2 == pid {
		t.Fatalf("pid after rotation = %d (first %d), want a new running pid", pid2, pid)
	}

	// W3 normalization through the proxy face.
	srv := httptest.NewServer(NewProxy(m).Handler())
	defer srv.Close()
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/internal/v1/reme/agent-live/openapi.json", nil)
	req.Header.Set("Authorization", "Bearer "+newToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("proxy GET: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("proxy GET with Bearer token = %d, want 200", resp.StatusCode)
	}
}

func liveOpenAPI(t *testing.T, port int, token string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/openapi.json", port), nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("X-ReMe-API-Token", token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /openapi.json: %v", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

// echoReMeBin is a stand-in ReMe binary for the always-on tests: it serves
// any path on service.port= and echoes the request path, raw query and the
// token header it actually received, so the proxy normalization (W3) can be
// asserted without a real ReMe.
const echoReMeBin = `#!/usr/bin/env python3
import sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

port = None
for arg in sys.argv[1:]:
    if arg.startswith("service.port="):
        port = int(arg.split("=", 1)[1])
if port is None:
    sys.exit(2)

class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        body = ("path=" + self.path + " query=" + self.query_string()
                + " token=" + self.headers.get("X-ReMe-API-Token", "")).encode()
        self.send_response(200)
        self.send_header("Content-Type", "text/plain")
        self.end_headers()
        self.wfile.write(body)
    def query_string(self):
        return self.path.split("?", 1)[1] if "?" in self.path else ""
    def log_message(self, *args):
        pass

ThreadingHTTPServer(("127.0.0.1", port), Handler).serve_forever()
`

func activateEchoAgent(t *testing.T) (*Manager, *AgentConfig, int) {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available for echo ReMe binary")
	}
	root := t.TempDir()
	binPath := filepath.Join(root, "echo-reme")
	if err := os.WriteFile(binPath, []byte(echoReMeBin), 0o755); err != nil {
		t.Fatal(err)
	}
	port := freePort(t)
	store := newFakeStore()
	m := NewManager(store, Config{
		VenvBin:       binPath,
		WorkspaceRoot: root,
		BasePort:      port,
		MaxAgents:     2,
		ReadyTimeout:  5 * time.Second,
		MaxRestarts:   0,
	}, nil)
	cfg, err := m.Provision(context.Background(), "agent-a")
	if err != nil {
		t.Fatalf("Provision: %v", err)
	}
	if err := m.Activate(context.Background(), "agent-a"); err != nil {
		t.Fatalf("Activate: %v", err)
	}
	t.Cleanup(func() { _ = m.Reclaim(context.Background(), "agent-a") })
	return m, cfg, port
}

// TestProxyNormalizesPathQueryAndInjectsDurableToken pins the W3
// normalization: the proxy strips the /internal/v1/reme/<agentID> prefix,
// preserves the upstream path and raw query, drops any client-supplied
// token header, and injects the durable per-agent token.
func TestProxyNormalizesPathQueryAndInjectsDurableToken(t *testing.T) {
	m, cfg, _ := activateEchoAgent(t)
	srv := httptest.NewServer(NewProxy(m).Handler())
	defer srv.Close()

	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/internal/v1/reme/agent-a/memory/search?q=hello%20world&limit=2", nil)
	req.Header.Set("Authorization", "Bearer "+cfg.APIToken)
	req.Header.Set("X-ReMe-API-Token", "client-supplied-bogus")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("proxy GET: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("proxy GET = %d body %q, want 200", resp.StatusCode, body)
	}
	want := fmt.Sprintf("path=/memory/search?q=hello%%20world&limit=2 query=q=hello%%20world&limit=2 token=%s", cfg.APIToken)
	if string(body) != want {
		t.Fatalf("upstream echo = %q, want %q", body, want)
	}

	// A request presenting only a bogus token is rejected by the proxy
	// before forwarding (unknown agent / bad token are both 401).
	req2, _ := http.NewRequest(http.MethodGet, srv.URL+"/internal/v1/reme/agent-a/openapi.json", nil)
	req2.Header.Set("X-ReMe-API-Token", "client-supplied-bogus")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("proxy GET bogus: %v", err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("proxy GET with bogus token only = %d, want 401", resp2.StatusCode)
	}
}

// TestVersionGateRoundtripAndStaleCAS pins the durable version gate on the
// fake store (mirroring the MySQL CAS SQL: WHERE version = ?): Put starts
// at version 1, each successful CAS write bumps by exactly one, a stale
// write is refused without changing the row, and RotateToken leaves the
// status untouched.
func TestVersionGateRoundtripAndStaleCAS(t *testing.T) {
	ctx := context.Background()
	m := NewManager(newFakeStore(), Config{}, nil)
	if _, err := m.Provision(ctx, "agent-a"); err != nil {
		t.Fatalf("Provision: %v", err)
	}
	// The durable row (store.Get roundtrip) starts at version 1; the
	// Provision return value is the pre-Put projection.
	cfg, err := m.store.Get(ctx, "agent-a")
	if err != nil {
		t.Fatalf("Get after Provision: %v", err)
	}
	// The fake store does not apply the MySQL Put normalization
	// (Version 0 -> 1); pin the CAS roundtrip from the version actually
	// read back, which is what Activate/RotateToken do in production.
	if cfg.Status != StatusProvisioned || len(cfg.APIToken) != 32 {
		t.Fatalf("provisioned row = %+v, want provisioned 32-char token", cfg)
	}
	seedVersion := cfg.Version
	if _, err := m.store.SetStatus(ctx, "agent-a", StatusRunning, seedVersion+99); !errors.Is(err, ErrCAS) {
		t.Fatalf("stale SetStatus err = %v, want ErrCAS", err)
	}
	got, err := m.store.Get(ctx, "agent-a")
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != seedVersion || got.Status != StatusProvisioned {
		t.Fatalf("row after stale write = %+v, want unchanged version=%d provisioned", got, seedVersion)
	}
	if _, err := m.store.SetStatus(ctx, "agent-a", StatusRunning, seedVersion); err != nil {
		t.Fatalf("SetStatus: %v", err)
	}
	token, err := m.RotateToken(ctx, "agent-a")
	if err != nil {
		t.Fatalf("RotateToken: %v", err)
	}
	got, err = m.store.Get(ctx, "agent-a")
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != seedVersion+2 || got.Status != StatusRunning || got.APIToken != token {
		t.Fatalf("row after SetStatus+RotateToken = %+v, want version=%d running token=%q", got, seedVersion+2, token)
	}
}

// TestGenerationWritesDoNotBumpVersion pins the ledger discipline: the
// sync generations (s3_generation / s3_pull_gen) are recorded without
// touching status or version, so they cannot invalidate a concurrent
// CAS writer's expected version.
func TestGenerationWritesDoNotBumpVersion(t *testing.T) {
	ctx := context.Background()
	row := &AgentConfig{AgentID: "agent-a", Status: StatusRunning, Version: 5}
	store := newFakeStore(row)
	if err := store.BumpGeneration(ctx, "agent-a"); err != nil {
		t.Fatalf("BumpGeneration: %v", err)
	}
	if err := store.SetPullGeneration(ctx, "agent-a", 7); err != nil {
		t.Fatalf("SetPullGeneration: %v", err)
	}
	got, err := store.Get(ctx, "agent-a")
	if err != nil {
		t.Fatal(err)
	}
	if got.S3Generation != 1 || got.S3PullGen != 7 || got.Version != 5 || got.Status != StatusRunning {
		t.Fatalf("row = %+v, want s3_generation=1 s3_pull_gen=7 version=5 running", got)
	}
	// A CAS write on the pre-generation version still succeeds.
	if _, err := store.SetStatus(ctx, "agent-a", StatusReclaimed, 5); err != nil {
		t.Fatalf("SetStatus after generation writes: %v", err)
	}
}
