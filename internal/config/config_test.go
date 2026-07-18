package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/anYuJia/agentbridge/internal/config"
)

func TestLoadRejectsUnknownFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("unknown: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(path); err == nil {
		t.Fatal("Load succeeded with an unknown field")
	}
}

func TestDefaultIsValid(t *testing.T) {
	if err := config.Default().Validate(); err != nil {
		t.Fatalf("default config: %v", err)
	}
}

func TestConfigRejectsEmptyAllowedRoot(t *testing.T) {
	cfg := config.Default()
	cfg.Security.AllowedRoots = []string{""}
	if err := cfg.Validate(); err == nil {
		t.Fatal("empty allowed root was accepted")
	}
}

func TestConfigRequiresPlanWhenShellIsDisabled(t *testing.T) {
	cfg := config.Default()
	cfg.Adapters.Antigravity.Mode = "accept-edits"
	if err := cfg.Validate(); err == nil {
		t.Fatal("accept-edits was allowed while shell access is disabled")
	}
}

func TestDangerousPermissionsRequireShellAndSandbox(t *testing.T) {
	cfg := config.Default()
	cfg.Adapters.Antigravity.DangerouslySkipPermissions = true
	if err := cfg.Validate(); err == nil {
		t.Fatal("dangerous permission bypass was allowed while shell access is disabled")
	}

	cfg.Security.AllowShell = true
	cfg.Adapters.Antigravity.Sandbox = false
	if err := cfg.Validate(); err == nil {
		t.Fatal("dangerous permission bypass was allowed without the sandbox")
	}

	cfg.Adapters.Antigravity.Sandbox = true
	if err := cfg.Validate(); err != nil {
		t.Fatalf("explicit sandboxed permission bypass was rejected: %v", err)
	}
}

func TestConfigNormalizesAntigravityToAgyInWeights(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	yamlContent := `
adapters:
  antigravity:
    enabled: true
    binary: agy
    mode: plan
    sandbox: true
    print_timeout: 5m
    environment: {}

routing:
  weights:
    antigravity: 50
    claude: 100
`
	if err := os.WriteFile(path, []byte(yamlContent), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load with antigravity weight: %v", err)
	}
	// "antigravity" should be normalized to "agy"
	w, ok := cfg.Routing.Weights["agy"]
	if !ok {
		t.Fatal("normalized weight key 'agy' not found; antigravity was silently ignored")
	}
	if w != 50 {
		t.Errorf("expected weight 50 for agy, got %d", w)
	}
	// The original "antigravity" key should be removed
	if _, exists := cfg.Routing.Weights["antigravity"]; exists {
		t.Error("original 'antigravity' key still present after normalization")
	}
	if _, exists := cfg.Routing.Weights["claude"]; !exists {
		t.Error("claude weight was removed by normalization")
	}
}

func TestConfigRejectsUnknownAdapterInWeights(t *testing.T) {
	cfg := config.Default()
	cfg.Routing.Weights["unknown_adapter"] = 10
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected validation error for unknown adapter in weights")
	}
}

func TestConfigCodexDefaultDisabled(t *testing.T) {
	cfg := config.Default()
	if cfg.Adapters.Codex.Enabled {
		t.Error("codex adapter should be disabled by default")
	}
	if cfg.Adapters.Codex.Binary != "codex" {
		t.Errorf("expected default binary 'codex', got %q", cfg.Adapters.Codex.Binary)
	}
	if cfg.Adapters.Codex.SandboxMode != "read-only" {
		t.Errorf("expected default sandbox_mode 'read-only', got %q", cfg.Adapters.Codex.SandboxMode)
	}
}

func TestConfigCodexRequiresBinaryWhenEnabled(t *testing.T) {
	cfg := config.Default()
	cfg.Adapters.Codex.Enabled = true
	cfg.Adapters.Codex.Binary = ""
	if err := cfg.Validate(); err == nil || !contains(err.Error(), "binary must not be empty") {
		t.Fatalf("expected empty binary error, got: %v", err)
	}
}

func TestConfigCodexRejectsInvalidSandboxMode(t *testing.T) {
	cfg := config.Default()
	cfg.Adapters.Codex.Enabled = true
	cfg.Adapters.Codex.SandboxMode = "invalid_mode"
	if err := cfg.Validate(); err == nil || !contains(err.Error(), "unsupported Codex sandbox_mode") {
		t.Fatalf("expected unsupported sandbox_mode error, got: %v", err)
	}
}

func TestConfigCodexDangerFullAccessRequiresAllowShell(t *testing.T) {
	cfg := config.Default()
	cfg.Adapters.Codex.Enabled = true
	cfg.Adapters.Codex.SandboxMode = "danger-full-access"
	cfg.Security.AllowShell = false
	if err := cfg.Validate(); err == nil || !contains(err.Error(), "danger-full-access") {
		t.Fatalf("expected danger-full-access requires allow_shell, got: %v", err)
	}
}

func TestConfigCodexWorkspaceWriteRequiresAllowShell(t *testing.T) {
	cfg := config.Default()
	cfg.Adapters.Codex.Enabled = true
	cfg.Adapters.Codex.SandboxMode = "workspace-write"
	cfg.Security.AllowShell = false
	if err := cfg.Validate(); err == nil || !contains(err.Error(), "workspace-write") {
		t.Fatalf("expected workspace-write requires allow_shell, got: %v", err)
	}
}

func TestConfigCodexReadOnlyAllowedWithoutShell(t *testing.T) {
	cfg := config.Default()
	cfg.Adapters.Codex.Enabled = true
	cfg.Adapters.Codex.SandboxMode = "read-only"
	cfg.Security.AllowShell = false
	if err := cfg.Validate(); err != nil {
		t.Fatalf("read-only sandbox should be allowed without shell: %v", err)
	}
}

func TestConfigCodexFullAutoRequiresAllowShell(t *testing.T) {
	cfg := config.Default()
	cfg.Adapters.Codex.Enabled = true
	cfg.Adapters.Codex.FullAuto = true
	cfg.Security.AllowShell = false
	if err := cfg.Validate(); err == nil || !contains(err.Error(), "full_auto") {
		t.Fatalf("expected full_auto requires allow_shell, got: %v", err)
	}
}

func TestConfigCodexRejectsInvalidApprovalPolicy(t *testing.T) {
	cfg := config.Default()
	cfg.Adapters.Codex.Enabled = true
	cfg.Adapters.Codex.ApprovalPolicy = "invalid_policy"
	if err := cfg.Validate(); err == nil || !contains(err.Error(), "unsupported Codex approval_policy") {
		t.Fatalf("expected unsupported approval_policy error, got: %v", err)
	}
}

func TestConfigCodexApprovalNeverRequiresAllowShell(t *testing.T) {
	cfg := config.Default()
	cfg.Adapters.Codex.Enabled = true
	cfg.Adapters.Codex.ApprovalPolicy = "never"
	cfg.Security.AllowShell = false
	if err := cfg.Validate(); err == nil || !contains(err.Error(), "never") {
		t.Fatalf("expected 'never' approval requires allow_shell, got: %v", err)
	}
}

func TestConfigCodexApprovalUntrustedAllowedWithoutShell(t *testing.T) {
	cfg := config.Default()
	cfg.Adapters.Codex.Enabled = true
	cfg.Adapters.Codex.ApprovalPolicy = "untrusted"
	cfg.Adapters.Codex.SandboxMode = "read-only"
	cfg.Security.AllowShell = false
	if err := cfg.Validate(); err != nil {
		t.Fatalf("untrusted approval with read-only should be allowed: %v", err)
	}
}

func TestConfigCodexDangerFullAccessAndNeverValidWithShell(t *testing.T) {
	cfg := config.Default()
	cfg.Security.AllowShell = true
	cfg.Adapters.Codex.Enabled = true
	cfg.Adapters.Codex.SandboxMode = "danger-full-access"
	cfg.Adapters.Codex.ApprovalPolicy = "never"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("danger-full-access+never with allow_shell should be valid: %v", err)
	}
}

func TestConfigWeightsSupportsCodex(t *testing.T) {
	cfg := config.Default()
	cfg.Routing.Weights["codex"] = 50
	if err := cfg.Validate(); err != nil {
		t.Fatalf("codex in routing weights should be valid: %v", err)
	}
}

func TestOperationsDefaultsDisabled(t *testing.T) {
	cfg := config.Default()
	if cfg.Operations.Enabled {
		t.Fatal("operations server must be disabled by default")
	}
	if cfg.Operations.Listen != "127.0.0.1:9090" {
		t.Fatalf("operations listen = %q", cfg.Operations.Listen)
	}
	if cfg.Operations.DashboardPath != "/" {
		t.Fatalf("operations dashboard path = %q", cfg.Operations.DashboardPath)
	}
}

func TestLoadOperationsConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	data := []byte("operations:\n  enabled: true\n  listen: 127.0.0.1:9191\n  dashboard_path: /console\n  health_path: /live\n  readiness_path: /ready\n  metrics_path: /metrics\n")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Operations.Enabled || cfg.Operations.DashboardPath != "/console" || cfg.Operations.HealthPath != "/live" {
		t.Fatalf("operations config not loaded: %+v", cfg.Operations)
	}
}

func TestOperationsRejectsInvalidAndDuplicatePaths(t *testing.T) {
	for _, test := range []struct {
		name string
		edit func(*config.Config)
	}{
		{name: "relative", edit: func(cfg *config.Config) { cfg.Operations.HealthPath = "healthz" }},
		{name: "relative dashboard", edit: func(cfg *config.Config) { cfg.Operations.DashboardPath = "console" }},
		{name: "duplicate", edit: func(cfg *config.Config) { cfg.Operations.HealthPath = cfg.Operations.ReadinessPath }},
	} {
		t.Run(test.name, func(t *testing.T) {
			cfg := config.Default()
			test.edit(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatal("invalid operations paths were accepted")
			}
		})
	}
}

func TestLoadRejectsUnknownOperationsField(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("operations:\n  enabled: false\n  typo_path: /bad\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(path); err == nil {
		t.Fatal("unknown operations field was accepted")
	}
}

// contains is a helper to avoid importing strings in test helpers
func contains(s, substr string) bool {
	return len(s) >= len(substr) && containsInternal(s, substr)
}

// containsInternal is a simple true O(n*m) contains
func containsInternal(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}
