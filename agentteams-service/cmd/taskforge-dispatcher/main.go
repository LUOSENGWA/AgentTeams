// Command taskforge-dispatcher polls work.outbox and publishes through an
// HTTP endpoint. It is the R3-2 standalone runtime: point -endpoint at a
// Matrix bridge or the Controller event receiver.
package main

import (
	"context"
	"flag"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"database/sql"

	_ "github.com/go-sql-driver/mysql"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/modules/taskforge"
)

func main() {
	workDSN := flag.String("work-dsn", os.Getenv("AGENTTEAMS_TASKFORGE_WORK_DSN"), "work schema DSN")
	endpoint := flag.String("endpoint", os.Getenv("AGENTTEAMS_TASKFORGE_OUTBOX_ENDPOINT"), "publish endpoint URL")
	token := flag.String("token", os.Getenv("AGENTTEAMS_TASKFORGE_OUTBOX_TOKEN"), "optional bearer token")
	interval := flag.Duration("interval", 2*time.Second, "poll interval")
	once := flag.Bool("once", false, "run one batch and exit")
	flag.Parse()
	if *workDSN == "" || *endpoint == "" {
		log.Fatal("taskforge-dispatcher: -work-dsn and -endpoint are required")
	}
	db, err := sql.Open("mysql", *workDSN)
	if err != nil {
		log.Fatalf("taskforge-dispatcher: open work: %v", err)
	}
	defer db.Close()
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	if err := db.PingContext(ctx); err != nil {
		log.Fatalf("taskforge-dispatcher: ping work: %v", err)
	}
	lg := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	dispatcher := &taskforge.Dispatcher{
		DB: db, Publisher: &taskforge.HTTPPublisher{URL: *endpoint, Token: *token},
	}
	for {
		result, err := dispatcher.RunOnce(ctx)
		if err != nil {
			lg.Warn("taskforge dispatcher run failed", "err", err)
		} else if result.Claimed > 0 {
			lg.Info("taskforge outbox batch", "claimed", result.Claimed,
				"published", result.Published, "failed", result.Failed, "dead", result.Dead)
		}
		if *once {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(*interval):
		}
	}
}
