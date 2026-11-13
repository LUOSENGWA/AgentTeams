// Command taskforge-api serves the R3-3 draft task HTTP surface. It is an
// internal backend (Controller proxies to it); team/role authorization stays
// upstream. -internal-token optionally gates every route.
package main

import (
	"context"
	"database/sql"
	"flag"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	_ "github.com/go-sql-driver/mysql"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/modules/taskforge"
)

func main() {
	workDSN := flag.String("work-dsn", os.Getenv("AGENTTEAMS_TASKFORGE_WORK_DSN"), "work schema DSN")
	listen := flag.String("listen", "127.0.0.1:8099", "listen address")
	token := flag.String("internal-token", os.Getenv("AGENTTEAMS_TASKFORGE_INTERNAL_TOKEN"), "optional bearer token")
	flag.Parse()
	if *workDSN == "" {
		log.Fatal("taskforge-api: -work-dsn or AGENTTEAMS_TASKFORGE_WORK_DSN is required")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	db, err := sql.Open("mysql", *workDSN)
	if err != nil {
		log.Fatalf("taskforge-api: open work: %v", err)
	}
	defer db.Close()
	if err := db.PingContext(ctx); err != nil {
		log.Fatalf("taskforge-api: ping work: %v", err)
	}
	lg := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if err := taskforge.Apply(ctx, db, lg); err != nil {
		log.Fatalf("taskforge-api: migrate: %v", err)
	}
	api := &taskforge.API{Store: taskforge.NewStore(db), Token: *token, Log: lg}
	server := &http.Server{
		Addr: *listen, Handler: api.Handler(),
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second,
	}
	go func() {
		lg.Info("taskforge api listening", "addr", *listen)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("taskforge-api: serve: %v", err)
		}
	}()
	<-ctx.Done()
	shutdown, cancelShutdown := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelShutdown()
	_ = server.Shutdown(shutdown)
}
