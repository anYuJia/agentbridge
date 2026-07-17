package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Server     ServerConfig     `yaml:"server"`
	Runtime    RuntimeConfig    `yaml:"runtime"`
	Storage    StorageConfig    `yaml:"storage"`
	Session    SessionConfig    `yaml:"session"`
	Security   SecurityConfig   `yaml:"security"`
	Adapters   AdaptersConfig   `yaml:"adapters"`
	Routing    RoutingConfig    `yaml:"routing"`
	Operations OperationsConfig `yaml:"operations"`
}

type ServerConfig struct {
	Name string `yaml:"name"`
}

type RuntimeConfig struct {
	MaxConcurrent int           `yaml:"max_concurrent"`
	AgentTimeout  time.Duration `yaml:"agent_timeout"`
}

type StorageConfig struct {
	Path string `yaml:"path"`
}

type SessionConfig struct {
	HistoryMessages int `yaml:"history_messages"`
	HistoryChars    int `yaml:"history_chars"`
}

type SecurityConfig struct {
	WorkspaceOnly bool     `yaml:"workspace_only"`
	AllowShell    bool     `yaml:"allow_shell"`
	AllowedRoots  []string `yaml:"allowed_roots"`
}

type AdaptersConfig struct {
	Antigravity AntigravityConfig `yaml:"antigravity"`
	Claude      ClaudeConfig      `yaml:"claude"`
	Codex       CodexConfig       `yaml:"codex"`
}

type AntigravityConfig struct {
	Enabled                    bool              `yaml:"enabled"`
	Binary                     string            `yaml:"binary"`
	Model                      string            `yaml:"model"`
	Agent                      string            `yaml:"agent"`
	Mode                       string            `yaml:"mode"`
	Sandbox                    bool              `yaml:"sandbox"`
	DangerouslySkipPermissions bool              `yaml:"dangerously_skip_permissions"`
	PrintTimeout               time.Duration     `yaml:"print_timeout"`
	Environment                map[string]string `yaml:"environment"`
}

type ClaudeConfig struct {
	Enabled                    bool              `yaml:"enabled"`
	Binary                     string            `yaml:"binary"`
	Model                      string            `yaml:"model"`
	PermissionMode             string            `yaml:"permission_mode"`
	DangerouslySkipPermissions bool              `yaml:"dangerously_skip_permissions"`
	MaxBudgetUSD               float64           `yaml:"max_budget_usd"`
	Environment                map[string]string `yaml:"environment"`
}

type CodexConfig struct {
	Enabled        bool              `yaml:"enabled"`
	Binary         string            `yaml:"binary"`
	Model          string            `yaml:"model"`
	SandboxMode    string            `yaml:"sandbox_mode"`
	ApprovalPolicy string            `yaml:"approval_policy"`
	FullAuto       bool              `yaml:"full_auto"`
	Environment    map[string]string `yaml:"environment"`
}

type RoutingConfig struct {
	DefaultStrategy string         `yaml:"default_strategy"`
	Weights         map[string]int `yaml:"weights"`
}

func Default() Config {
	return Config{
		Server:  ServerConfig{Name: "agentbridge"},
		Runtime: RuntimeConfig{MaxConcurrent: 16, AgentTimeout: 10 * time.Minute},
		Storage: StorageConfig{Path: ".agentbridge/agentbridge.db"},
		Session: SessionConfig{HistoryMessages: 20, HistoryChars: 32 * 1024},
		Security: SecurityConfig{
			WorkspaceOnly: true,
			AllowShell:    false,
			AllowedRoots:  []string{"."},
		},
		Adapters: AdaptersConfig{
			Antigravity: AntigravityConfig{
				Enabled:      true,
				Binary:       "agy",
				Mode:         "plan",
				Sandbox:      true,
				PrintTimeout: 5 * time.Minute,
				Environment:  map[string]string{},
			},
			Claude: ClaudeConfig{
				Enabled:                    false,
				Binary:                     "claude",
				PermissionMode:             "plan",
				DangerouslySkipPermissions: false,
				MaxBudgetUSD:               0,
				Environment:                map[string]string{},
			},
			Codex: CodexConfig{
				Enabled:        false,
				Binary:         "codex",
				Model:          "",
				SandboxMode:    "read-only",
				ApprovalPolicy: "",
				FullAuto:       false,
				Environment:    map[string]string{},
			},
		},
		Routing: RoutingConfig{
			DefaultStrategy: "auto",
			Weights: map[string]int{
				"agy":    100,
				"claude": 90,
				"codex":  80,
			},
		},
		Operations: DefaultOperations(),
	}
}

// Load reads a strict YAML config. An empty path returns secure defaults.
func Load(path string) (Config, error) {
	cfg := Default()
	if path == "" {
		return cfg, cfg.Validate()
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config: %w", err)
	}
	data = []byte(os.ExpandEnv(string(data)))
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("decode config: %w", err)
	}
	if err := cfg.resolvePaths(path); err != nil {
		return Config{}, err
	}
	cfg.normalizeWeights()
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (c *Config) resolvePaths(configPath string) error {
	absConfig, err := filepath.Abs(configPath)
	if err != nil {
		return fmt.Errorf("resolve config path: %w", err)
	}
	base := filepath.Dir(absConfig)
	if !filepath.IsAbs(c.Storage.Path) {
		c.Storage.Path = filepath.Join(base, c.Storage.Path)
	}
	for i, root := range c.Security.AllowedRoots {
		if !filepath.IsAbs(root) {
			c.Security.AllowedRoots[i] = filepath.Join(base, root)
		}
	}
	return nil
}

// normalizeWeights normalizes adapter name aliases in routing weights.
// "antigravity" is aliased to "agy" so that a weight entry for "antigravity"
// actually applies to the "agy" adapter.
func (c *Config) normalizeWeights() {
	for name := range c.Routing.Weights {
		normalized := strings.ToLower(strings.TrimSpace(name))
		if normalized == "antigravity" {
			c.Routing.Weights["agy"] = c.Routing.Weights[name]
			delete(c.Routing.Weights, name)
		}
	}
}

func (c Config) Validate() error {
	if c.Server.Name == "" {
		return errors.New("server.name must not be empty")
	}
	if c.Runtime.MaxConcurrent < 1 {
		return errors.New("runtime.max_concurrent must be positive")
	}
	if c.Runtime.AgentTimeout <= 0 {
		return errors.New("runtime.agent_timeout must be positive")
	}
	if c.Storage.Path == "" {
		return errors.New("storage.path must not be empty")
	}
	if c.Session.HistoryMessages < 0 || c.Session.HistoryChars < 0 {
		return errors.New("session history limits must not be negative")
	}
	if c.Security.WorkspaceOnly && len(c.Security.AllowedRoots) == 0 {
		return errors.New("security.allowed_roots is required when workspace_only is true")
	}
	for _, root := range c.Security.AllowedRoots {
		if strings.TrimSpace(root) == "" {
			return errors.New("security.allowed_roots must not contain an empty path")
		}
	}
	if c.Adapters.Antigravity.Enabled {
		if c.Adapters.Antigravity.Binary == "" {
			return errors.New("adapters.antigravity.binary must not be empty")
		}
		switch c.Adapters.Antigravity.Mode {
		case "plan", "accept-edits":
		default:
			return fmt.Errorf("unsupported Antigravity mode %q", c.Adapters.Antigravity.Mode)
		}
		if !c.Security.AllowShell && c.Adapters.Antigravity.Mode != "plan" {
			return errors.New("Antigravity mode must be plan when security.allow_shell is false")
		}
		if c.Adapters.Antigravity.DangerouslySkipPermissions {
			if !c.Security.AllowShell {
				return errors.New("dangerously_skip_permissions requires security.allow_shell to be true")
			}
			if !c.Adapters.Antigravity.Sandbox {
				return errors.New("dangerously_skip_permissions requires the Antigravity sandbox")
			}
		}
		if c.Adapters.Antigravity.PrintTimeout <= 0 {
			return errors.New("adapters.antigravity.print_timeout must be positive")
		}
	}
	if c.Adapters.Claude.Enabled {
		if c.Adapters.Claude.Binary == "" {
			return errors.New("adapters.claude.binary must not be empty")
		}
		switch c.Adapters.Claude.PermissionMode {
		case "acceptEdits", "auto", "bypassPermissions", "manual", "dontAsk", "plan":
		default:
			return fmt.Errorf("unsupported Claude permission mode %q", c.Adapters.Claude.PermissionMode)
		}
		if !c.Security.AllowShell && c.Adapters.Claude.PermissionMode != "plan" {
			return errors.New("Claude permission mode must be plan when security.allow_shell is false")
		}
		if c.Adapters.Claude.DangerouslySkipPermissions {
			if !c.Security.AllowShell {
				return errors.New("dangerously_skip_permissions requires security.allow_shell to be true")
			}
		}
	}
	if c.Adapters.Codex.Enabled {
		if c.Adapters.Codex.Binary == "" {
			return errors.New("adapters.codex.binary must not be empty")
		}
		// Validate sandbox_mode
		switch c.Adapters.Codex.SandboxMode {
		case "", "read-only", "workspace-write", "danger-full-access":
		default:
			return fmt.Errorf("unsupported Codex sandbox_mode %q", c.Adapters.Codex.SandboxMode)
		}
		// When allow_shell is false, only read-only sandbox_mode is allowed.
		if !c.Security.AllowShell && c.Adapters.Codex.SandboxMode == "danger-full-access" {
			return errors.New("Codex sandbox_mode danger-full-access requires security.allow_shell to be true")
		}
		if !c.Security.AllowShell && c.Adapters.Codex.SandboxMode == "workspace-write" {
			return errors.New("Codex sandbox_mode workspace-write requires security.allow_shell to be true")
		}
		// full_auto (deprecated) gates: requires allow_shell.
		if c.Adapters.Codex.FullAuto && !c.Security.AllowShell {
			return errors.New("Codex full_auto requires security.allow_shell to be true")
		}
		// Validate approval_policy (maps to --ask-for-approval).
		if c.Adapters.Codex.ApprovalPolicy != "" {
			allowedPolicies := map[string]bool{
				"untrusted": true, "on-request": true, "never": true,
			}
			if !allowedPolicies[c.Adapters.Codex.ApprovalPolicy] {
				return fmt.Errorf("unsupported Codex approval_policy %q (valid: untrusted, on-request, never)", c.Adapters.Codex.ApprovalPolicy)
			}
			// "never" is the most permissive — skips user approval for file edits and commands.
			if !c.Security.AllowShell && c.Adapters.Codex.ApprovalPolicy == "never" {
				return errors.New("Codex approval_policy never requires security.allow_shell to be true")
			}
		}
	}

	switch c.Routing.DefaultStrategy {
	case "manual", "auto", "weighted", "":
	default:
		return fmt.Errorf("unsupported default routing strategy %q", c.Routing.DefaultStrategy)
	}

	for adapterName, weight := range c.Routing.Weights {
		if weight < 0 {
			return fmt.Errorf("routing weight for %q must not be negative: %d", adapterName, weight)
		}
		normalized := strings.ToLower(strings.TrimSpace(adapterName))
		if normalized != "agy" && normalized != "antigravity" && normalized != "claude" && normalized != "codex" {
			return fmt.Errorf("unknown adapter %q in routing weights", adapterName)
		}
	}

	if err := c.Operations.Validate(); err != nil {
		return err
	}

	return nil
}
