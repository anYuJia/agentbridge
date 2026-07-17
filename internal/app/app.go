package app

import (
	"context"
	"fmt"

	"github.com/anYuJia/agentbridge/internal/adapter"
	"github.com/anYuJia/agentbridge/internal/adapter/antigravity"
	"github.com/anYuJia/agentbridge/internal/adapter/claude"
	"github.com/anYuJia/agentbridge/internal/agent"
	"github.com/anYuJia/agentbridge/internal/bridge"
	"github.com/anYuJia/agentbridge/internal/config"
	mcpserver "github.com/anYuJia/agentbridge/internal/mcp"
	"github.com/anYuJia/agentbridge/internal/router"
	"github.com/anYuJia/agentbridge/internal/session"
	bridgesqlite "github.com/anYuJia/agentbridge/internal/storage/sqlite"
	"github.com/anYuJia/agentbridge/internal/workspace"
	"go.uber.org/zap"
)

func RunServer(ctx context.Context, cfg config.Config, version string, logger *zap.Logger) error {
	store, err := bridgesqlite.Open(ctx, cfg.Storage.Path)
	if err != nil {
		return err
	}
	defer store.Close()

	validator, err := workspace.NewValidator(cfg.Security.WorkspaceOnly, cfg.Security.AllowedRoots)
	if err != nil {
		return err
	}
	var adapters []adapter.Adapter
	if cfg.Adapters.Antigravity.Enabled {
		agyAdapter := antigravity.New(cfg.Adapters.Antigravity)
		if err := agyAdapter.HealthCheck(ctx); err != nil {
			logger.Warn("adapter health check failed; server will still start", zap.String("adapter", agyAdapter.Name()), zap.Error(err))
		}
		adapters = append(adapters, agyAdapter)
	}
	if cfg.Adapters.Claude.Enabled {
		claudeAdapter := claude.New(cfg.Adapters.Claude)
		if err := claudeAdapter.HealthCheck(ctx); err != nil {
			logger.Warn("adapter health check failed; server will still start", zap.String("adapter", claudeAdapter.Name()), zap.Error(err))
		}
		adapters = append(adapters, claudeAdapter)
	}
	if len(adapters) == 0 {
		return fmt.Errorf("no adapters are enabled")
	}
	agents, err := agent.NewManager(cfg.Runtime.MaxConcurrent, adapters...)
	if err != nil {
		return err
	}
	sessions := session.NewManager(store, cfg.Session.HistoryMessages, cfg.Session.HistoryChars)
	r := router.New(agents, cfg.Routing)
	service := bridge.NewService(agents, sessions, validator, cfg.Runtime.AgentTimeout, r, cfg)
	server := mcpserver.New(cfg.Server.Name, version, service)
	logger.Info("AgentBridge MCP server starting",
		zap.String("transport", "stdio"),
		zap.Strings("adapters", agents.Names()),
		zap.Int("max_concurrent", cfg.Runtime.MaxConcurrent),
	)
	if err := server.Run(ctx); err != nil {
		return fmt.Errorf("run MCP server: %w", err)
	}
	return nil
}
