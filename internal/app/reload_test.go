package app

import (
	"strings"
	"testing"
	"time"

	"github.com/anYuJia/agentbridge/internal/config"
)

func TestDiffAndApplyHotReloadsRoutingWeights(t *testing.T) {
	old := config.Default()
	newCfg := config.Default()
	newCfg.Routing.Weights = map[string]int{"agy": 50, "claude": 40, "codex": 30}
	newCfg.Routing.DefaultStrategy = "weighted"

	result, err := DiffAndApply(&old, &newCfg)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Applied {
		t.Fatal("routing reload did not report applied changes")
	}
	if old.Routing.Weights["agy"] != 50 {
		t.Fatalf("weights not reloaded: %v", old.Routing.Weights)
	}
	if old.Routing.DefaultStrategy != "weighted" {
		t.Fatalf("strategy not reloaded: %q", old.Routing.DefaultStrategy)
	}
	joined := strings.Join(result.Messages, " ")
	if !strings.Contains(joined, "routing.weights reloaded") {
		t.Fatalf("missing weights message: %v", result.Messages)
	}
	if !strings.Contains(joined, "routing.default_strategy reloaded") {
		t.Fatalf("missing strategy message: %v", result.Messages)
	}
}

func TestDiffAndApplyWarnsOnNonHotReloadableFields(t *testing.T) {
	old := config.Default()
	newCfg := config.Default()
	newCfg.Storage.Path = "/tmp/other.db"
	newCfg.Runtime.MaxConcurrent = 32
	newCfg.Runtime.AgentTimeout = 30 * time.Minute
	newCfg.Security.AllowShell = true
	newCfg.Adapters.Antigravity.Binary = "agy-other"
	newCfg.Session.HistoryMessages = 50

	result, err := DiffAndApply(&old, &newCfg)
	if err != nil {
		t.Fatal(err)
	}
	if result.Applied {
		t.Fatal("non-hot reload reported applied changes")
	}

	// Non-hot fields must remain unchanged on the live config.
	if old.Storage.Path == "/tmp/other.db" {
		t.Fatal("storage.path was mutated; should only warn")
	}
	if old.Runtime.MaxConcurrent == 32 {
		t.Fatal("max_concurrent was mutated; should only warn")
	}
	if old.Adapters.Antigravity.Binary == "agy-other" {
		t.Fatal("adapters binary was mutated; should only warn")
	}

	warns := strings.Join(result.Warnings, "\n")
	for _, want := range []string{
		"storage.path change ignored",
		"runtime.max_concurrent change ignored",
		"runtime.agent_timeout change ignored",
		"security settings change ignored",
		"adapters.* change ignored",
		"session history settings change ignored",
	} {
		if !strings.Contains(warns, want) {
			t.Errorf("missing warning %q in:\n%s", want, warns)
		}
	}
}

func TestDiffAndApplyOperationsConfig(t *testing.T) {
	old := config.Default()
	newCfg := config.Default()
	newCfg.Operations.Enabled = true
	newCfg.Operations.Listen = "127.0.0.1:9191"
	newCfg.Operations.MetricsPath = "/custom/metrics"

	result, err := DiffAndApply(&old, &newCfg)
	if err != nil {
		t.Fatal(err)
	}
	if old.Operations.Enabled || old.Operations.Listen == "127.0.0.1:9191" {
		t.Fatal("operations config changed even though restart is required")
	}
	warns := strings.Join(result.Warnings, " ")
	if !strings.Contains(warns, "operations settings change ignored") {
		t.Fatalf("expected restart warning for listen/enabled: %v", result.Warnings)
	}
	second, err := DiffAndApply(&old, &newCfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(second.Warnings, " "), "operations settings change ignored") {
		t.Fatal("repeated unapplied operations change did not warn")
	}
}

func TestDiffAndApplyNoChange(t *testing.T) {
	old := config.Default()
	newCfg := config.Default()
	result, err := DiffAndApply(&old, &newCfg)
	if err != nil {
		t.Fatal(err)
	}
	if result.Applied {
		t.Fatal("no-op reload reported applied changes")
	}
	if len(result.Warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", result.Warnings)
	}
	if len(result.Messages) != 0 {
		t.Fatalf("unexpected messages: %v", result.Messages)
	}
}

func TestDiffAndApplyRejectsInvalidConfigAtomically(t *testing.T) {
	old := config.Default()
	newCfg := config.Default()
	newCfg.Routing.DefaultStrategy = "invalid"
	newCfg.Routing.Weights["agy"] = 1

	if _, err := DiffAndApply(&old, &newCfg); err == nil {
		t.Fatal("invalid reload was accepted")
	}
	if old.Routing.DefaultStrategy != "auto" || old.Routing.Weights["agy"] != 100 {
		t.Fatalf("live config mutated after invalid reload: %+v", old.Routing)
	}
}
