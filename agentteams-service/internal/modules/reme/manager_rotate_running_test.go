package reme

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// fakeReMeBin is a stand-in for the ReMe venv CLI: it serves /openapi.json
// on the service.port= argument, answering 200 only for the exact
// REME_API_TOKEN it was spawned with (401 + ReMe challenge otherwise),
// mirroring the readiness signal Manager.spawn probes for.
const fakeReMeBin = `#!/usr/bin/env python3
import os, sys
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

port = None
for arg in sys.argv[1:]:
    if arg.startswith("service.port="):
        port = int(arg.split("=", 1)[1])
if port is None:
    sys.exit(2)

class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/openapi.json" and self.headers.get("X-ReMe-API-Token") == os.environ.get("REME_API_TOKEN"):
            self.send_response(200)
            self.end_headers()
            self.wfile.write(b"{}")
        elif self.path == "/openapi.json":
            self.send_response(401)
            self.send_header("WWW-Authenticate", 'ReMe realm="ReMe"')
            self.end_headers()
        else:
            self.send_response(404)
            self.end_headers()
    def log_message(self, *args):
        pass

ThreadingHTTPServer(("127.0.0.1", port), Handler).serve_forever()
`

// RotateToken on a RUNNING agent must stop the old process and re-Activate
// under the new token: the durable row is CAS-updated first, the old pid is
// gone, and the respawned process answers only to the new token.
func TestRotateTokenRunningAgentRestartsProcess(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available for fake ReMe binary")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	root := t.TempDir()
	binPath := filepath.Join(root, "fake-reme")
	if err := os.WriteFile(binPath, []byte(fakeReMeBin), 0o755); err != nil {
		t.Fatal(err)
	}
	row := &AgentConfig{
		AgentID:      "agent-a",
		WorkspaceDir: filepath.Join(root, "agent-a"),
		Endpoint:     "/internal/v1/reme/agent-a",
		ReMePort:     port,
		APIToken:     "old-token",
		Status:       StatusProvisioned,
		Version:      1,
	}
	store := newFakeStore(row)
	m := NewManager(store, Config{
		VenvBin:       binPath,
		WorkspaceRoot: root,
		BasePort:      port,
		MaxAgents:     2,
		ReadyTimeout:  5 * time.Second,
		MaxRestarts:   0,
	}, nil)
	t.Cleanup(func() { _ = m.Reclaim(context.Background(), "agent-a") })

	if err := m.Activate(context.Background(), "agent-a"); err != nil {
		t.Fatalf("Activate: %v", err)
	}
	state, firstPID, _ := m.GetProcessState("agent-a")
	if state != "running" || firstPID == 0 {
		t.Fatalf("state after Activate = %s pid=%d, want running with a pid", state, firstPID)
	}
	if status := openapiStatus(t, port, "old-token"); status != http.StatusOK {
		t.Fatalf("openapi.json with old token before rotation = %d, want 200", status)
	}

	newToken, err := m.RotateToken(context.Background(), "agent-a")
	if err != nil {
		t.Fatalf("RotateToken: %v", err)
	}
	if newToken == "" || newToken == "old-token" {
		t.Fatalf("rotated token = %q, want a fresh value", newToken)
	}
	cfg, err := store.Get(context.Background(), "agent-a")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.APIToken != newToken {
		t.Fatalf("stored token = %q, want rotated %q", cfg.APIToken, newToken)
	}
	if cfg.Status != StatusRunning {
		t.Fatalf("stored status = %q, want running after restart", cfg.Status)
	}
	state, secondPID, _ := m.GetProcessState("agent-a")
	if state != "running" || secondPID == 0 || secondPID == firstPID {
		t.Fatalf("state after rotation = %s pid=%d (first %d), want a new running pid", state, secondPID, firstPID)
	}
	if status := openapiStatus(t, port, "old-token"); status != http.StatusUnauthorized {
		t.Fatalf("openapi.json with old token after rotation = %d, want 401", status)
	}
	if status := openapiStatus(t, port, newToken); status != http.StatusOK {
		t.Fatalf("openapi.json with new token after rotation = %d, want 200", status)
	}
}

// openapiStatus GETs /openapi.json with the token and returns the status
// code. Manager.probe deliberately treats a 401+challenge as ready, so it
// cannot tell which token the running process accepts; the test needs the
// raw status.
func openapiStatus(t *testing.T, port int, token string) int {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/openapi.json", port), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-ReMe-API-Token", token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /openapi.json: %v", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}
