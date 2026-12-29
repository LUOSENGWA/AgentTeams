package app

import (
	"context"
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
