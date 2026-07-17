package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/anYuJia/agentbridge/internal/adapter"
	"github.com/anYuJia/agentbridge/internal/adapter/antigravity"
	"github.com/anYuJia/agentbridge/internal/adapter/claude"
	"github.com/anYuJia/agentbridge/internal/adapter/codex"
	"github.com/anYuJia/agentbridge/internal/agent"
	"github.com/anYuJia/agentbridge/internal/bridge"
	"github.com/anYuJia/agentbridge/internal/config"
	mcpserver "github.com/anYuJia/agentbridge/internal/mcp"
	"github.com/anYuJia/agentbridge/internal/operations"
	"github.com/anYuJia/agentbridge/internal/router"
	"github.com/anYuJia/agentbridge/internal/session"
	bridgesqlite "github.com/anYuJia/agentbridge/internal/storage/sqlite"
	"github.com/anYuJia/agentbridge/internal/workspace"
	"go.uber.org/zap"
)

// builtinFactories returns the set of built-in adapter constructors.
func builtinFactories() []adapter.BuiltinFactory {
	return []adapter.BuiltinFactory{
		func(cfg config.Config) (adapter.Descriptor, error) {
			a := antigravity.New(cfg.Adapters.Antigravity)
			return adapter.Descriptor{
				Name:         a.Name(),
				Enabled:      cfg.Adapters.Antigravity.Enabled,
				Weight:       cfg.Routing.Weights[a.Name()],
				Capabilities: a.Capabilities(),
				Adapter:      a,
			}, nil
		},
		func(cfg config.Config) (adapter.Descriptor, error) {
			a := claude.New(cfg.Adapters.Claude)
			return adapter.Descriptor{
				Name:         a.Name(),
				Enabled:      cfg.Adapters.Claude.Enabled,
				Weight:       cfg.Routing.Weights[a.Name()],
				Capabilities: a.Capabilities(),
				Adapter:      a,
			}, nil
		},
		func(cfg config.Config) (adapter.Descriptor, error) {
			a := codex.New(cfg.Adapters.Codex)
			return adapter.Descriptor{
				Name:         a.Name(),
				Enabled:      cfg.Adapters.Codex.Enabled,
				Weight:       cfg.Routing.Weights[a.Name()],
				Capabilities: a.Capabilities(),
				Adapter:      a,
			}, nil
		},
	}
}

// RunServer starts the MCP server and optional operations HTTP server.
// It blocks until ctx is cancelled (SIGINT/SIGTERM). On cancellation it
// drains the bridge service and shuts down the ops server gracefully.
func RunServer(ctx context.Context, cfg config.Config, version string, logger *zap.Logger) error {
	return RunServerWithConfigPath(ctx, cfg, "", version, logger)
}

// RunServerWithConfigPath is like RunServer but also accepts a config path
// for SIGHUP-based reload.
func RunServerWithConfigPath(ctx context.Context, cfg config.Config, configPath, version string, logger *zap.Logger) error {
	store, err := bridgesqlite.Open(ctx, cfg.Storage.Path)
	if err != nil {
		return err
	}
	defer store.Close()

	validator, err := workspace.NewValidator(cfg.Security.WorkspaceOnly, cfg.Security.AllowedRoots)
	if err != nil {
		return err
	}

	reg := adapter.NewRegistry()
	if err := reg.RegisterBuiltins(cfg, builtinFactories(), logger); err != nil {
		return fmt.Errorf("register adapters: %w", err)
	}
	if !reg.HasEnabled() {
		return fmt.Errorf("no adapters are enabled")
	}

	agents, err := agent.NewManager(cfg.Runtime.MaxConcurrent, reg.Statuses())
	if err != nil {
		return err
	}
	sessions := session.NewManager(store, cfg.Session.HistoryMessages, cfg.Session.HistoryChars)
	r := router.New(agents, cfg.Routing)
	service := bridge.NewService(agents, sessions, validator, cfg.Runtime.AgentTimeout, r, cfg)

	metrics := operations.NewMetrics()
	service.SetMetrics(metrics)

	serveCtx, cancelServe := context.WithCancel(context.Background())
	defer cancelServe()

	var opsServer *operations.Server
	var opsDone <-chan error
	var cancelOps context.CancelFunc
	if cfg.Operations.Enabled {
		if err := cfg.Operations.Validate(); err != nil {
			return fmt.Errorf("operations config: %w", err)
		}
		opsServer = operations.New(cfg.Operations, service, metrics, logger, operations.WithStorage(store))
		opsCtx, cancel := context.WithCancel(context.Background())
		cancelOps = cancel
		done := make(chan error, 1)
		opsDone = done
		go func() {
			done <- opsServer.Start(opsCtx)
		}()
		select {
		case <-opsServer.Ready():
		case err := <-opsDone:
			cancelOps()
			return fmt.Errorf("start operations server: %w", err)
		case <-ctx.Done():
			cancelOps()
			waitForOperations(opsDone, logger)
			return nil
		}
	}

	// SIGHUP reload skeleton: re-read config, apply low-risk fields,
	// log warnings for non-hot-reloadable changes.
	if configPath != "" {
		go watchSIGHUP(ctx, configPath, &cfg, service, logger)
	}

	server := mcpserver.New(cfg.Server.Name, version, service)
	logger.Info("AgentBridge MCP server starting",
		zap.String("transport", "stdio"),
		zap.Strings("adapters", agents.Names()),
		zap.Int("max_concurrent", cfg.Runtime.MaxConcurrent),
		zap.Bool("operations_enabled", cfg.Operations.Enabled),
	)

	mcpDone := make(chan error, 1)
	go func() {
		mcpDone <- server.Run(serveCtx)
	}()

	select {
	case <-ctx.Done():
		logger.Info("shutdown signal received; draining")
		service.Drain()
		if opsServer != nil {
			opsServer.Drain()
		}
		drainCtx, cancelDrain := context.WithTimeout(context.Background(), cfg.Runtime.AgentTimeout)
		drainErr := service.WaitForDrain(drainCtx)
		cancelDrain()
		if drainErr != nil {
			logger.Warn("drain timed out; cancelling active agent requests", zap.Error(drainErr))
			service.ForceCancel()
		}
		cancelServe()
		if cancelOps != nil {
			cancelOps()
		}
		waitForShutdown(mcpDone, opsDone, logger)
		return nil
	case err := <-mcpDone:
		service.Drain()
		service.ForceCancel()
		if cancelOps != nil {
			cancelOps()
		}
		waitForOperations(opsDone, logger)
		if err != nil {
			return fmt.Errorf("run MCP server: %w", err)
		}
		return nil
	case err := <-opsDone:
		service.Drain()
		service.ForceCancel()
		cancelServe()
		if err == nil {
			return errors.New("operations server stopped unexpectedly")
		}
		return fmt.Errorf("operations server: %w", err)
	}
}

func waitForShutdown(mcpDone, opsDone <-chan error, logger *zap.Logger) {
	select {
	case err := <-mcpDone:
		if err != nil && err != context.Canceled {
			logger.Warn("MCP server shutdown error", zap.Error(err))
		}
	case <-time.After(5 * time.Second):
		logger.Warn("MCP server shutdown timed out")
	}
	waitForOperations(opsDone, logger)
}

func waitForOperations(opsDone <-chan error, logger *zap.Logger) {
	if opsDone == nil {
		return
	}
	select {
	case err := <-opsDone:
		if err != nil && err != context.Canceled {
			logger.Warn("operations server shutdown error", zap.Error(err))
		}
	case <-time.After(6 * time.Second):
		logger.Warn("operations server shutdown timed out")
	}
}

// watchSIGHUP listens for SIGHUP and reloads low-risk configuration.
func watchSIGHUP(ctx context.Context, configPath string, current *config.Config, service *bridge.Service, logger *zap.Logger) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGHUP)
	defer signal.Stop(ch)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ch:
			logger.Info("SIGHUP received; reloading configuration")
			newCfg, err := config.Load(configPath)
			if err != nil {
				logger.Error("config reload failed", zap.Error(err))
				continue
			}
			result, err := DiffAndApply(current, &newCfg)
			if err != nil {
				logger.Error("config reload rejected", zap.Error(err))
				continue
			}
			if result.Applied && service != nil {
				service.UpdateRouting(current.Routing)
			}
			for _, w := range result.Warnings {
				logger.Warn("config reload: " + w)
			}
			for _, m := range result.Messages {
				logger.Info("config reload: " + m)
			}
		}
	}
}
