package app

import (
	"context"
	"fmt"

	"github.com/anYuJia/agentbridge/internal/adapter"
	"github.com/anYuJia/agentbridge/internal/adapter/antigravity"
	"github.com/anYuJia/agentbridge/internal/adapter/claude"
	"github.com/anYuJia/agentbridge/internal/adapter/codex"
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

// builtinFactories returns the set of built-in adapter constructors.
// Adding a new built-in adapter means appending one factory here;
// app.go does not otherwise hardcode adapter names.
func builtinFactories() []adapter.BuiltinFactory {
	return []adapter.BuiltinFactory{
		// Antigravity CLI (agy)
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
		// Claude Code CLI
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
		// OpenAI Codex CLI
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

	// Build the adapter registry from built-in factories.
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
