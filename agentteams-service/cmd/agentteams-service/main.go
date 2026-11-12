// Command agentteams-service is the service entrypoint (任务书 §2.8):
// config → log → db → migrate → module registry (R1-2a: one noop module
// proving the chain) → httpapi + uds health faces → wait for signal →
// graceful shutdown (HTTP first, then modules in reverse, then DB).
//
// Exit codes: 2 for configuration errors, 1 for runtime errors, 0 for a
// clean shutdown (and for G1 disabled mode, which boots nothing).
package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/config"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/db"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/httpapi"
	klog "github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/log"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/module"
	"github.com/agentscope-ai/AgentTeams/agentteams-service/internal/kernel/uds"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

// run is the testable entrypoint.
func run(args []string) int {
	cfg, err := config.Load(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "config:", err)
		return 2
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	lg, err := klog.New(cfg.LogLevel, os.Stdout)
	if err != nil {
		fmt.Fprintln(os.Stderr, "log:", err)
		return 2
	}

	if !cfg.Enabled {
		lg.Info("service disabled (G1 dual mode); nothing to do",
			"hint", "set "+config.EnvEnabled+"=true to serve the worker API")
		return 0
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pools, err := db.OpenAll(ctx, cfg.ResDSN, cfg.OpsDSN)
	if err != nil {
		lg.Error("open database pools", "err", err)
		return 1
	}
	defer pools.Close()

	if err := db.Migrate(ctx, cfg.ResDSN, cfg.OpsDSN, cfg.ServiceID, lg); err != nil {
		lg.Error("run migrations", "err", err)
		return 1
	}

	reg := module.NewRegistry()
	if err := reg.Register(&noopModule{id: "kernel-noop"}); err != nil {
		lg.Error("register noop module", "err", err)
		return 1
	}
	if err := reg.InitAll(ctx); err != nil {
		lg.Error("init modules", "err", err)
		return 1
	}
	if err := reg.StartAll(ctx); err != nil {
		lg.Error("start modules", "err", err)
		return 1
	}

	api := httpapi.New(lg.With("component", "http"))
	api.AddReadyCheck("db", func(ctx context.Context) module.Health {
		if err := pools.Health(ctx); err != nil {
			return module.Health{Status: module.StatusDown, Detail: err.Error()}
		}
		return module.Health{Status: module.StatusOK}
	})
	api.AddReadyCheck("modules", reg.HealthAll)

	tcpSrv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           api.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	var udsSrv *uds.Server
	if cfg.UDS != "" {
		udsSrv = uds.New(cfg.UDS, api.Handler(), lg.With("component", "uds"))
		if err := udsSrv.Listen(); err != nil {
			lg.Error("uds listen", "err", err)
			return 1
		}
		go udsSrv.Serve()
	}

	listenErr := make(chan error, 1)
	go func() {
		if err := tcpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			listenErr <- err
		}
	}()

	lg.Info("service started",
		"service_id", cfg.ServiceID,
		"listen", cfg.ListenAddr,
		"uds", cfg.UDS)

	// Graceful shutdown: HTTP faces first, then modules in reverse,
	// then the DB pools (deferred). Bounded by ShutdownTimeout.
	shutdown := func() {
		sctx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
		defer cancel()
		if err := tcpSrv.Shutdown(sctx); err != nil {
			lg.Warn("http shutdown incomplete (forced)", "err", err)
		}
		if udsSrv != nil {
			if err := udsSrv.Shutdown(sctx); err != nil {
				lg.Warn("uds shutdown incomplete (forced)", "err", err)
			}
		}
		if err := reg.StopAll(sctx); err != nil {
			lg.Warn("module stop", "err", err)
		}
	}

	code := 0
	select {
	case <-ctx.Done():
		lg.Info("shutdown signal received", "timeout", cfg.ShutdownTimeout)
	case err := <-listenErr:
		lg.Error("http server failed", "err", err)
		code = 1
	}
	shutdown()
	lg.Info("service stopped")
	return code
}

// noopModule proves the module lifecycle chain end-to-end (任务书 §2.8:
// "R1-2a 先注册一个 noop 模块证明链路").
type noopModule struct{ id string }

func (m *noopModule) ID() string                      { return m.id }
func (m *noopModule) Init(ctx context.Context) error  { return nil }
func (m *noopModule) Start(ctx context.Context) error { return nil }
func (m *noopModule) Stop(ctx context.Context) error  { return nil }
func (m *noopModule) Health(ctx context.Context) module.Health {
	return module.Health{Status: module.StatusOK}
}
