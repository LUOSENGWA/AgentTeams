// Command agentteams-service is the R1 service kernel (58 号): the
// res.workers mirror, the five public worker routes and the internal
// status face.
//
// G1 dual mode (58 §6): with --enabled=false (the default) the process
// validates its configuration, touches neither database nor controller,
// and exits 0 — the controller keeps serving the API byte-for-byte.
// Enabled, it migrates the res/ops schemas (forward-only, leased), opens
// the pools, starts the module registry (outbox dispatcher, token-review
// cache) and serves the service face on the same public contract.
//
// Exit codes: 2 for configuration errors, 1 for runtime errors, 0 for a
// clean shutdown (and for G1 disabled mode, which boots nothing).
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/adapter"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/audit"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/auth"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/config"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/db"
	khttp "github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/http"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/httputil"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/idem"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/modules"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/outbox"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/modules/resources"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

// run is the testable entrypoint.
func run(args []string) int {
	cfg, err := config.Load(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "agentteams-service:", err)
		return 2
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintln(os.Stderr, "agentteams-service:", err)
		return 2
	}
	lg := newLogger(cfg.LogLevel)

	// G1 mode 1 (58 §6): disabled = the controller's current state.
	if !cfg.Enabled {
		lg.Info("agentteams-service disabled (G1 mode 1): the controller keeps serving the API; nothing to do")
		return 0
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Forward-only migrations under the kernel:upgrade lease (58 §4).
	if err := db.Migrate(ctx, cfg.ResDSN, cfg.OpsDSN, cfg.ServiceID, lg); err != nil {
		lg.Error("migration failed", "err", err)
		return 1
	}
	pools, err := db.OpenAll(ctx, cfg.ResDSN, cfg.OpsDSN)
	if err != nil {
		lg.Error("open database pools failed", "err", err)
		return 1
	}
	defer pools.Close()

	adapterClient := adapter.New(cfg.ControllerURL, cfg.InternalToken, nil)
	reviewer := auth.NewReviewer(adapterClient.TokenReview)
	deps := &modules.Deps{
		Config:     cfg,
		Log:        lg,
		Res:        pools.Res,
		Ops:        pools.Ops,
		Adapter:    adapterClient,
		Reviewer:   reviewer,
		Authorizer: auth.NewAuthorizer(),
		Audit:      audit.NewMySQLSink(pools.Ops, lg),
		Idem:       idem.NewMySQL(pools.Ops),
		Outbox:     outbox.NewMySQL(pools.Ops),
	}

	registry := modules.NewRegistry()
	if err := registry.Register(resources.New(deps)); err != nil {
		lg.Error("module registration failed", "err", err)
		return 1
	}
	host := khttp.NewHost(deps)
	if err := registry.InitAll(ctx, host); err != nil {
		lg.Error("module init failed", "err", err)
		return 1
	}
	if err := registry.StartAll(ctx); err != nil {
		lg.Error("module start failed", "err", err)
		return 1
	}
	go reviewer.StartCleanup(ctx)

	// Kernel route: the module manifest (29 §0 "模块清单 + 状态").
	host.InternalMux().Handle("GET /internal/v1/modules", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httputil.WriteJSON(w, http.StatusOK, struct {
			Modules []modules.Info `json:"modules"`
		}{Modules: registry.List()})
	}))

	server := khttp.NewServer(host, lg)
	server.Ready = pools.Health

	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	errCh := make(chan error, 1)
	go func() {
		lg.Info("agentteams-service listening", "addr", cfg.ListenAddr, "uds", cfg.UDS)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
		lg.Info("shutdown signal received", "timeout", cfg.ShutdownTimeout)
	case err := <-errCh:
		lg.Error("http server failed", "err", err)
	}

	// Graceful shutdown: drain HTTP first (bounded by ShutdownTimeout),
	// then stop modules in reverse registration order, then the pools
	// (deferred).
	sctx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		lg.Warn("http drain timed out", "err", err)
	}
	registry.StopAll(context.Background())
	lg.Info("agentteams-service stopped")
	return 0
}

func newLogger(level string) *slog.Logger {
	var lvl slog.Level
	switch level {
	case "debug":
		lvl = slog.LevelDebug
	case "warn":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lvl}))
}
