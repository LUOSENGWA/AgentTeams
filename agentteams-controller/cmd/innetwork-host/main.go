// Command innetwork-host is the Phase 3 (T-06) host process for an
// in-network external agent: it polls the agent's own Matrix
// homeserver outbound (using the agent's own access token, never a
// controller/admin token) and starts a local turn for each task-room
// message addressed to the agent. Configuration is by environment
// variables (see innetwork.ConfigFromEnv); the default turn handler
// journals selected turns as JSON lines. Hosts with a real agent loop
// use innetwork.RunHost with their own handler instead of this binary.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/agentscope-ai/AgentTeams/agentteams-controller/internal/innetwork"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg, err := innetwork.ConfigFromEnv(os.Getenv)
	if err != nil {
		fmt.Fprintf(os.Stderr, "innetwork-host: %v\n", err)
		os.Exit(2)
	}
	if err := innetwork.RunHost(ctx, cfg, nil); err != nil {
		fmt.Fprintf(os.Stderr, "innetwork-host: %v\n", err)
		os.Exit(1)
	}
	log.Println("innetwork-host: stopped")
}
