package adapter_test

import (
	"context"
	"testing"

	"github.com/anYuJia/agentbridge/internal/adapter"
	"github.com/anYuJia/agentbridge/internal/agent"
	"github.com/anYuJia/agentbridge/internal/config"
	"go.uber.org/zap"
)

type stubAdapter struct {
	name string
	caps agent.Capabilities
}

func (s *stubAdapter) Name() string                      { return s.name }
func (s *stubAdapter) Capabilities() agent.Capabilities  { return s.caps }
func (s *stubAdapter) HealthCheck(context.Context) error { return nil }
func (s *stubAdapter) Execute(context.Context, agent.Request) (agent.Response, error) {
	return agent.Response{}, nil
}
func (s *stubAdapter) Stream(context.Context, agent.Request) agent.Stream {
	events := make(chan agent.Event)
	errs := make(chan error)
	close(events)
	close(errs)
	return agent.Stream{Events: events, Err: errs}
}

func TestRegistryRegisterAndList(t *testing.T) {
	r := adapter.NewRegistry()
	if err := r.Register(adapter.Descriptor{
		Name:    "agy",
		Enabled: true,
		Weight:  100,
		Adapter: &stubAdapter{name: "agy"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(adapter.Descriptor{
		Name:    "claude",
		Enabled: false,
		Weight:  90,
		Adapter: &stubAdapter{name: "claude"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(adapter.Descriptor{
		Name:    "codex",
		Enabled: true,
		Weight:  80,
		Adapter: &stubAdapter{name: "codex"},
	}); err != nil {
		t.Fatal(err)
	}

	names := r.Names()
	if len(names) != 3 {
		t.Fatalf("expected 3 names, got %d: %v", len(names), names)
	}
	// Names should include all three without hardcoding order assumptions
	// beyond registration order.
	found := map[string]bool{}
	for _, n := range names {
		found[n] = true
	}
	for _, want := range []string{"agy", "claude", "codex"} {
		if !found[want] {
			t.Errorf("missing adapter %q in registry names", want)
		}
	}

	if !r.HasEnabled() {
		t.Error("expected HasEnabled=true")
	}

	statuses := r.Statuses()
	if len(statuses) != 3 {
		t.Fatalf("expected 3 statuses, got %d", len(statuses))
	}
	// Verify dynamic list — no hardcoding of agent names in assertions beyond
	// what we registered.
	enabledCount := 0
	for _, s := range statuses {
		if s.Enabled {
			enabledCount++
		}
	}
	if enabledCount != 2 {
		t.Errorf("expected 2 enabled adapters, got %d", enabledCount)
	}
}

func TestRegistryRejectsDuplicate(t *testing.T) {
	r := adapter.NewRegistry()
	_ = r.Register(adapter.Descriptor{Name: "agy", Adapter: &stubAdapter{name: "agy"}})
	if err := r.Register(adapter.Descriptor{Name: "agy", Adapter: &stubAdapter{name: "agy"}}); err == nil {
		t.Fatal("expected duplicate error")
	}
}

func TestRegistryRegisterBuiltins(t *testing.T) {
	r := adapter.NewRegistry()
	cfg := config.Default()
	factories := []adapter.BuiltinFactory{
		func(c config.Config) (adapter.Descriptor, error) {
			return adapter.Descriptor{
				Name:    "agy",
				Enabled: c.Adapters.Antigravity.Enabled,
				Weight:  c.Routing.Weights["agy"],
				Adapter: &stubAdapter{name: "agy"},
			}, nil
		},
		func(c config.Config) (adapter.Descriptor, error) {
			return adapter.Descriptor{
				Name:    "claude",
				Enabled: c.Adapters.Claude.Enabled,
				Weight:  c.Routing.Weights["claude"],
				Adapter: &stubAdapter{name: "claude"},
			}, nil
		},
		func(c config.Config) (adapter.Descriptor, error) {
			return adapter.Descriptor{
				Name:    "codex",
				Enabled: c.Adapters.Codex.Enabled,
				Weight:  c.Routing.Weights["codex"],
				Adapter: &stubAdapter{name: "codex"},
			}, nil
		},
	}
	if err := r.RegisterBuiltins(cfg, factories, zap.NewNop()); err != nil {
		t.Fatal(err)
	}
	// Default config enables only agy; claude and codex are disabled by default.
	// All three should still be registered so list_agents can show them.
	if len(r.Names()) != 3 {
		t.Fatalf("expected 3 registered adapters, got %d: %v", len(r.Names()), r.Names())
	}
	if !r.HasEnabled() {
		t.Error("expected at least one enabled adapter")
	}
}

func TestRegistryEmptyHasEnabledFalse(t *testing.T) {
	r := adapter.NewRegistry()
	if r.HasEnabled() {
		t.Error("empty registry should not have enabled adapters")
	}
}
