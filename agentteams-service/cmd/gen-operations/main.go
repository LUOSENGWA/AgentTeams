// Command gen-operations regenerates the task-module operation Skill from
// the single-source catalog manifest.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/operations"
)

func main() {
	out := flag.String("out", filepath.Join("skills", "task-operations", "SKILL.md"), "generated skill path")
	check := flag.Bool("check", false, "compare without writing (exit 1 on drift)")
	flag.Parse()

	catalog, err := operations.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	rendered := catalog.SkillMarkdown()
	if *check {
		existing, err := os.ReadFile(*out)
		if err != nil {
			fmt.Fprintf(os.Stderr, "gen-operations: %v\n", err)
			os.Exit(1)
		}
		if !bytes.Equal(existing, rendered) {
			fmt.Fprintf(os.Stderr, "gen-operations: %s is stale; run go run ./cmd/gen-operations\n", *out)
			os.Exit(1)
		}
		fmt.Printf("gen-operations: %s is up to date\n", *out)
		return
	}
	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.WriteFile(*out, rendered, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("gen-operations: wrote %s (%d operations)\n", *out, len(catalog.Operations))
}
