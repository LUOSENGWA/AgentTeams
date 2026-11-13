// Command taskforge-migrate applies the embedded TaskForge work-schema
// migrations to AGENTTEAMS_TASKFORGE_WORK_DSN (or -work-dsn). It is the R3-1
// standalone entry point; the taskforge runtime process will call the same
// Apply function once its process shape is frozen.
package main

import (
	"context"
	"database/sql"
	"flag"
	"log"
	"log/slog"
	"os"
	"time"

	_ "github.com/go-sql-driver/mysql"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/modules/taskforge"
)

func main() {
	dsn := flag.String("work-dsn", os.Getenv("AGENTTEAMS_TASKFORGE_WORK_DSN"), "work schema DSN (default env AGENTTEAMS_TASKFORGE_WORK_DSN)")
	flag.Parse()
	if *dsn == "" {
		log.Fatal("taskforge-migrate: -work-dsn or AGENTTEAMS_TASKFORGE_WORK_DSN is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	db, err := sql.Open("mysql", *dsn)
	if err != nil {
		log.Fatalf("taskforge-migrate: open work: %v", err)
	}
	defer db.Close()
	if err := db.PingContext(ctx); err != nil {
		log.Fatalf("taskforge-migrate: ping work: %v", err)
	}
	lg := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if err := taskforge.Apply(ctx, db, lg); err != nil {
		log.Fatalf("taskforge-migrate: %v", err)
	}
}
