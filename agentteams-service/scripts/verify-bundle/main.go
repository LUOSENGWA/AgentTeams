// Command verify-bundle checks a module bundle manifest against its files.
// usage: go run ./scripts/verify-bundle <manifest.json> <bundle-dir>
package main

import (
	"fmt"
	"os"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/module"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: verify-bundle <manifest.json> <bundle-dir>")
		os.Exit(2)
	}
	m, err := module.LoadManifest(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, "verify-bundle:", err)
		os.Exit(1)
	}
	if err := m.Verify(os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, "verify-bundle:", err)
		os.Exit(1)
	}
	fmt.Printf("ok %s %s (%d files)\n", m.Module, m.Version, len(m.Files))
}
