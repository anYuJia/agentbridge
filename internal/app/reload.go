package app

import (
	"fmt"

	"github.com/anYuJia/agentbridge/internal/config"
)

// ReloadResult summarises what a SIGHUP reload applied or skipped.
type ReloadResult struct {
	Applied  bool
	Messages []string
	Warnings []string
}

// DiffAndApply compares old and new configs, applies only low-risk changes,
// and records warnings for fields that cannot be hot-reloaded.
//
// Hot-reloadable in v0.4:
//   - routing.weights
//   - routing.default_strategy
//
// NOT hot-reloadable (logged as warning):
//   - adapters.*
//   - storage.path
//   - security.*
//   - runtime.max_concurrent (would require resizing the worker pool)
//   - session.*
//   - operations.*
func DiffAndApply(old, new *config.Config) (ReloadResult, error) {
	if err := new.Validate(); err != nil {
		return ReloadResult{}, fmt.Errorf("validate reloaded config: %w", err)
	}
	result := ReloadResult{}

	// --- Non-hot-reloadable fields: warn if changed ---
	if old.Storage.Path != new.Storage.Path {
		result.Warnings = append(result.Warnings,
			fmt.Sprintf("storage.path change ignored (requires restart): %q → %q", old.Storage.Path, new.Storage.Path))
	}
	if old.Runtime.MaxConcurrent != new.Runtime.MaxConcurrent {
		result.Warnings = append(result.Warnings,
			fmt.Sprintf("runtime.max_concurrent change ignored (requires restart): %d → %d",
				old.Runtime.MaxConcurrent, new.Runtime.MaxConcurrent))
	}
	if old.Runtime.AgentTimeout != new.Runtime.AgentTimeout {
		result.Warnings = append(result.Warnings,
			fmt.Sprintf("runtime.agent_timeout change ignored (requires restart): %s → %s",
				old.Runtime.AgentTimeout, new.Runtime.AgentTimeout))
	}
	if old.Security.AllowShell != new.Security.AllowShell ||
		old.Security.WorkspaceOnly != new.Security.WorkspaceOnly {
		result.Warnings = append(result.Warnings,
			"security settings change ignored (requires restart)")
	}
	if adaptersChanged(old.Adapters, new.Adapters) {
		result.Warnings = append(result.Warnings,
			"adapters.* change ignored (requires restart)")
	}
	if old.Session.HistoryMessages != new.Session.HistoryMessages ||
		old.Session.HistoryChars != new.Session.HistoryChars {
		result.Warnings = append(result.Warnings,
			"session history settings change ignored (requires restart)")
	}
	if old.Operations != new.Operations {
		result.Warnings = append(result.Warnings,
			"operations settings change ignored (requires restart)")
	}

	// --- Hot-reloadable: routing weights ---
	if !weightsEqual(old.Routing.Weights, new.Routing.Weights) {
		old.Routing.Weights = copyWeights(new.Routing.Weights)
		result.Applied = true
		result.Messages = append(result.Messages, "routing.weights reloaded")
	}
	if old.Routing.DefaultStrategy != new.Routing.DefaultStrategy {
		old.Routing.DefaultStrategy = new.Routing.DefaultStrategy
		result.Applied = true
		result.Messages = append(result.Messages,
			fmt.Sprintf("routing.default_strategy reloaded: %q", new.Routing.DefaultStrategy))
	}

	return result, nil
}

func adaptersChanged(a, b config.AdaptersConfig) bool {
	return antigravityConfigChanged(a.Antigravity, b.Antigravity) ||
		claudeConfigChanged(a.Claude, b.Claude) ||
		codexConfigChanged(a.Codex, b.Codex)
}

func antigravityConfigChanged(a, b config.AntigravityConfig) bool {
	if a.Enabled != b.Enabled || a.Binary != b.Binary || a.Model != b.Model ||
		a.Agent != b.Agent || a.Mode != b.Mode || a.Sandbox != b.Sandbox ||
		a.DangerouslySkipPermissions != b.DangerouslySkipPermissions ||
		a.PrintTimeout != b.PrintTimeout {
		return true
	}
	if len(a.Environment) != len(b.Environment) {
		return true
	}
	for k, v := range a.Environment {
		if b.Environment[k] != v {
			return true
		}
	}
	return false
}

func claudeConfigChanged(a, b config.ClaudeConfig) bool {
	if a.Enabled != b.Enabled || a.Binary != b.Binary || a.Model != b.Model ||
		a.PermissionMode != b.PermissionMode ||
		a.DangerouslySkipPermissions != b.DangerouslySkipPermissions ||
		a.MaxBudgetUSD != b.MaxBudgetUSD {
		return true
	}
	if len(a.Environment) != len(b.Environment) {
		return true
	}
	for k, v := range a.Environment {
		if b.Environment[k] != v {
			return true
		}
	}
	return false
}

func codexConfigChanged(a, b config.CodexConfig) bool {
	if a.Enabled != b.Enabled || a.Binary != b.Binary || a.Model != b.Model ||
		a.SandboxMode != b.SandboxMode || a.ApprovalPolicy != b.ApprovalPolicy ||
		a.FullAuto != b.FullAuto {
		return true
	}
	if len(a.Environment) != len(b.Environment) {
		return true
	}
	for k, v := range a.Environment {
		if b.Environment[k] != v {
			return true
		}
	}
	return false
}

func weightsEqual(a, b map[string]int) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func copyWeights(m map[string]int) map[string]int {
	out := make(map[string]int, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}
