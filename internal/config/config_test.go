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
