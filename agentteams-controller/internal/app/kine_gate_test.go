package app

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/config"
)

// TestStartEmbeddedKineOffFailsBeforeStartingKine pins the T-68 gate:
// with AGENTTEAMS_KINE=off (KineEnabled=false), startEmbedded must fail
// fast without calling store.StartKine (no 2379 listener is bound).
func TestStartEmbeddedKineOffFailsBeforeStartingKine(t *testing.T) {
	a := &App{cfg: &config.Config{KubeMode: "embedded", KineEnabled: false, DataDir: t.TempDir()}}
	_, err := a.startEmbedded(context.Background())
	if err == nil {
		t.Fatal("startEmbedded with KineEnabled=false = nil error, want AGENTTEAMS_KINE=off error")
	}
	if !strings.Contains(err.Error(), "AGENTTEAMS_KINE=off") {
		t.Fatalf("error = %q, want it to name AGENTTEAMS_KINE=off", err.Error())
	}
	if a.mgr != nil {
		t.Fatal("a.mgr was created despite KineEnabled=false")
	}
}

// TestStartEmbeddedKineOffBindsNoListeners pins the no-CRD-write half of
// the T-68 G2 gate: with KineEnabled=false the gate fires before
// store.StartKine and before apiserver.Start, so neither the kine
// etcd endpoint (2379) nor the kube-apiserver (6443) is ever bound —
// and registerCRDs, which only runs inside apiserver.Start, cannot
// write a CRD. Both ports must still be bindable after the call.
func TestStartEmbeddedKineOffBindsNoListeners(t *testing.T) {
	a := &App{cfg: &config.Config{KubeMode: "embedded", KineEnabled: false, DataDir: t.TempDir()}}
	if _, err := a.startEmbedded(context.Background()); err == nil {
		t.Fatal("startEmbedded with KineEnabled=false = nil error, want gate error")
	}
	for _, port := range []string{"2379", "6443"} {
		ln, err := net.Listen("tcp", "127.0.0.1:"+port)
		if err != nil {
			t.Fatalf("127.0.0.1:%s still bound after KINE=off gate (err=%v): kine/apiserver may have started", port, err)
		}
		ln.Close()
	}
}

// TestStartEmbeddedKineOffDoesNotTouchCRDDir pins that the gate fires
// before any CRD handling: the configured CRDDir is never read, so no
// CRD registration (or any other CRD write) can occur under
// AGENTTEAMS_KINE=off.
func TestStartEmbeddedKineOffDoesNotTouchCRDDir(t *testing.T) {
	crdDir := t.TempDir()
	sentinel := filepath.Join(crdDir, "workers.agentteams.io.yaml")
	if err := os.WriteFile(sentinel, []byte("sentinel"), 0600); err != nil {
		t.Fatal(err)
	}
	a := &App{cfg: &config.Config{KubeMode: "embedded", KineEnabled: false, DataDir: t.TempDir(), CRDDir: crdDir}}
	if _, err := a.startEmbedded(context.Background()); err == nil {
		t.Fatal("startEmbedded with KineEnabled=false = nil error, want gate error")
	}
	entries, err := os.ReadDir(crdDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "workers.agentteams.io.yaml" {
		t.Fatalf("CRDDir entries = %v, want only the untouched sentinel", entries)
	}
	if got, _ := os.ReadFile(sentinel); string(got) != "sentinel" {
		t.Fatalf("sentinel content = %q, want unchanged", got)
	}
}
