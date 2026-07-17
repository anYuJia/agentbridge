package command

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/anYuJia/agentbridge/internal/app"
	"github.com/anYuJia/agentbridge/internal/config"
	"github.com/spf13/cobra"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

func NewRoot(version string) *cobra.Command {
	var configPath string
	var logLevel string
	root := &cobra.Command{
		Use:           "agentbridge",
		Short:         "Universal runtime bridge for CLI AI agents",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.PersistentFlags().StringVar(&configPath, "config", os.Getenv("AGENTBRIDGE_CONFIG"), "YAML configuration file")
	root.PersistentFlags().StringVar(&logLevel, "log-level", "info", "debug, info, warn, or error")

	root.AddCommand(&cobra.Command{
		Use:   "server",
		Short: "Run the MCP server over stdio",
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := config.Load(configPath)
			if err != nil {
				return err
			}
			logger, err := newLogger(logLevel)
			if err != nil {
				return err
			}
			defer logger.Sync()
			return app.RunServerWithConfigPath(cmd.Context(), cfg, configPath, version, logger)
		},
	})
	root.AddCommand(&cobra.Command{
		Use:   "version",
		Short: "Print the AgentBridge version",
		Run: func(cmd *cobra.Command, _ []string) {
			fmt.Fprintln(cmd.OutOrStdout(), version)
		},
	})
	return root
}

func Execute(ctx context.Context, version string) error {
	root := NewRoot(version)
	root.SetContext(ctx)
	return root.Execute()
}

func newLogger(level string) (*zap.Logger, error) {
	var parsed zapcore.Level
	if err := parsed.UnmarshalText([]byte(strings.ToLower(level))); err != nil {
		return nil, fmt.Errorf("invalid log level %q: %w", level, err)
	}
	config := zap.NewProductionConfig()
	config.Level = zap.NewAtomicLevelAt(parsed)
	config.OutputPaths = []string{"stderr"}
	config.ErrorOutputPaths = []string{"stderr"}
	return config.Build()
}
