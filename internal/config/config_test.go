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
