package router_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/anYuJia/agentbridge/internal/agent"
	"github.com/anYuJia/agentbridge/internal/config"
	"github.com/anYuJia/agentbridge/internal/router"
)

type mockAdapter struct {
	name    string
	caps    agent.Capabilities
	healthy bool
}

func (m *mockAdapter) Name() string                     { return m.name }
func (m *mockAdapter) Capabilities() agent.Capabilities { return m.caps }
func (m *mockAdapter) HealthCheck(ctx context.Context) error {
	if !m.healthy {
		return errors.New("unhealthy adapter")
	}
	return nil
}
func (m *mockAdapter) Execute(ctx context.Context, req agent.Request) (agent.Response, error) {
	return agent.Response{}, nil
}
func (m *mockAdapter) Stream(ctx context.Context, req agent.Request) agent.Stream {
	return agent.Stream{}
}

func TestRouterManual(t *testing.T) {
	a1 := &mockAdapter{name: "agy", healthy: true}
	a2 := &mockAdapter{name: "claude", healthy: false}
	a3 := &mockAdapter{name: "disabled_agent", healthy: true}

	manager, err := agent.NewManager(1, []agent.AgentStatus{
		{Adapter: a1, Enabled: true},
		{Adapter: a2, Enabled: true},
		{Adapter: a3, Enabled: false},
	})
	if err != nil {
		t.Fatal(err)
	}

	r := router.New(manager, config.RoutingConfig{})

	// 1. Explicit selection of a healthy, enabled adapter
	res, err := r.Route(context.Background(), router.RouteRequest{
		Agent:    "agy",
		Strategy: router.Manual,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Name() != "agy" {
		t.Errorf("expected agy, got %s", res.Name())
	}

	// 2. Explicit selection of an unhealthy adapter returns clear error
	_, err = r.Route(context.Background(), router.RouteRequest{
		Agent:    "claude",
		Strategy: router.Manual,
	})
	if err == nil || !strings.Contains(err.Error(), "explicitly selected agent \"claude\" is unhealthy") {
		t.Errorf("expected clear error for unhealthy agent, got: %v", err)
	}

	// 3. Explicit selection of a disabled adapter returns clear error
	_, err = r.Route(context.Background(), router.RouteRequest{
		Agent:    "disabled_agent",
		Strategy: router.Manual,
	})
	if err == nil || !strings.Contains(err.Error(), "is disabled") {
		t.Errorf("expected clear error for disabled agent, got: %v", err)
	}
}

func TestRouterAutoAndWeighted(t *testing.T) {
	// a1 matches CodeReview, healthy, weight 50
	a1 := &mockAdapter{
		name:    "agy",
		caps:    agent.Capabilities{CodeReview: true},
		healthy: true,
	}
	// a2 matches CodeReview, healthy, weight 100
	a2 := &mockAdapter{
		name:    "claude",
		caps:    agent.Capabilities{CodeReview: true},
		healthy: true,
	}
	// a3 matches CodeReview but unhealthy
	a3 := &mockAdapter{
		name:    "unhealthy_agy",
		caps:    agent.Capabilities{CodeReview: true},
		healthy: false,
	}

	manager, err := agent.NewManager(1, []agent.AgentStatus{
		{Adapter: a1, Enabled: true},
		{Adapter: a2, Enabled: true},
		{Adapter: a3, Enabled: true},
	})
	if err != nil {
		t.Fatal(err)
	}

	routingCfg := config.RoutingConfig{
		Weights: map[string]int{
			"agy":    50,
			"claude": 100,
		},
	}

	r := router.New(manager, routingCfg)

	// 1. Auto routing with required capability: should pick healthy claude (weight 100 > weight 50)
	res, err := r.Route(context.Background(), router.RouteRequest{
		Strategy: router.Auto,
		TaskType: router.CodeReview,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Name() != "claude" {
		t.Errorf("expected claude, got %s", res.Name())
	}

	// 2. Weighted routing: deterministic weighted round-robin
	rWeighted := router.New(manager, config.RoutingConfig{
		Weights: map[string]int{
			"agy":    1,
			"claude": 2,
		},
	})
	// With total weight = 3 (agy weight 1, claude weight 2)
	// count=0 -> val=0 -> val < 1 -> picks agy
	resW1, err := rWeighted.Route(context.Background(), router.RouteRequest{
		Strategy: router.Weighted,
		TaskType: router.CodeReview,
	})
	if err != nil {
		t.Fatal(err)
	}
	if resW1.Name() != "agy" {
		t.Errorf("expected agy, got %s", resW1.Name())
	}

	// count=1 -> val=1 -> val (1) >= 1 -> val becomes 0 -> val < 2 -> picks claude
	resW2, err := rWeighted.Route(context.Background(), router.RouteRequest{
		Strategy: router.Weighted,
		TaskType: router.CodeReview,
	})
	if err != nil {
		t.Fatal(err)
	}
	if resW2.Name() != "claude" {
		t.Errorf("expected claude, got %s", resW2.Name())
	}
}

func TestRouterNoSuitableAgent(t *testing.T) {
	a1 := &mockAdapter{name: "agy", caps: agent.Capabilities{Research: false}, healthy: true}
	manager, err := agent.NewManager(1, []agent.AgentStatus{{Adapter: a1, Enabled: true}})
	if err != nil {
		t.Fatal(err)
	}
	r := router.New(manager, config.RoutingConfig{})

	_, err = r.Route(context.Background(), router.RouteRequest{
		Strategy: router.Auto,
		TaskType: router.Research,
	})
	if !errors.Is(err, router.ErrNoSuitableAgent) {
		t.Errorf("expected ErrNoSuitableAgent, got %v", err)
	}
}

func TestRouterInvalidInputs(t *testing.T) {
	a1 := &mockAdapter{name: "agy", healthy: true}
	manager, err := agent.NewManager(1, []agent.AgentStatus{{Adapter: a1, Enabled: true}})
	if err != nil {
		t.Fatal(err)
	}
	r := router.New(manager, config.RoutingConfig{})

	_, err = r.Route(context.Background(), router.RouteRequest{
		Strategy: "unknown_strategy",
	})
	if err == nil || !strings.Contains(err.Error(), "unknown routing strategy") {
		t.Errorf("expected unknown strategy error, got %v", err)
	}

	_, err = r.Route(context.Background(), router.RouteRequest{
		TaskType: "unknown_task_type",
	})
	if err == nil || !strings.Contains(err.Error(), "unknown task type") {
		t.Errorf("expected unknown task type error, got %v", err)
	}
}

func TestRouterManualCodex(t *testing.T) {
	a1 := &mockAdapter{name: "agy", healthy: true, caps: agent.Capabilities{CodeReview: true}}
	a2 := &mockAdapter{name: "codex", healthy: true, caps: agent.Capabilities{CodeReview: true, Research: true}}
	manager, err := agent.NewManager(1, []agent.AgentStatus{
		{Adapter: a1, Enabled: true},
		{Adapter: a2, Enabled: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	r := router.New(manager, config.RoutingConfig{})

	res, err := r.Route(context.Background(), router.RouteRequest{
		Agent:    "codex",
		Strategy: router.Manual,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Name() != "codex" {
		t.Errorf("expected codex, got %s", res.Name())
	}
}

func TestRouterAutoPrefersCodexByWeight(t *testing.T) {
	a1 := &mockAdapter{name: "agy", healthy: true, caps: agent.Capabilities{CodeReview: true}}
	a2 := &mockAdapter{name: "codex", healthy: true, caps: agent.Capabilities{CodeReview: true}}
	manager, err := agent.NewManager(1, []agent.AgentStatus{
		{Adapter: a1, Enabled: true},
		{Adapter: a2, Enabled: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	// codex weight higher than agy → auto should pick codex
	r := router.New(manager, config.RoutingConfig{
		Weights: map[string]int{
			"agy":   10,
			"codex": 100,
		},
	})
	res, err := r.Route(context.Background(), router.RouteRequest{
		Strategy: router.Auto,
		TaskType: router.CodeReview,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Name() != "codex" {
		t.Errorf("expected codex (higher weight), got %s", res.Name())
	}
}

func TestRouterWeightedIncludesCodex(t *testing.T) {
	a1 := &mockAdapter{name: "agy", healthy: true, caps: agent.Capabilities{CodeReview: true}}
	a2 := &mockAdapter{name: "codex", healthy: true, caps: agent.Capabilities{CodeReview: true}}
	manager, err := agent.NewManager(1, []agent.AgentStatus{
		{Adapter: a1, Enabled: true},
		{Adapter: a2, Enabled: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	// weights: agy=1, codex=2 → total=3
	// count=0 → val=0 < 1 → agy
	// count=1 → val=1 >= 1 → val=0 < 2 → codex
	r := router.New(manager, config.RoutingConfig{
		Weights: map[string]int{
			"agy":   1,
			"codex": 2,
		},
	})
	// First call: agy (sorted by name: agy first)
	res1, err := r.Route(context.Background(), router.RouteRequest{
		Strategy: router.Weighted,
		TaskType: router.CodeReview,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res1.Name() != "agy" {
		t.Errorf("first weighted pick expected agy, got %s", res1.Name())
	}
	// Second call: codex
	res2, err := r.Route(context.Background(), router.RouteRequest{
		Strategy: router.Weighted,
		TaskType: router.CodeReview,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res2.Name() != "codex" {
		t.Errorf("second weighted pick expected codex, got %s", res2.Name())
	}
}

func TestRouterDisabledCodexNotSelected(t *testing.T) {
	a1 := &mockAdapter{name: "agy", healthy: true, caps: agent.Capabilities{CodeReview: true}}
	a2 := &mockAdapter{name: "codex", healthy: true, caps: agent.Capabilities{CodeReview: true}}
	manager, err := agent.NewManager(1, []agent.AgentStatus{
		{Adapter: a1, Enabled: true},
		{Adapter: a2, Enabled: false}, // codex disabled
	})
	if err != nil {
		t.Fatal(err)
	}
	r := router.New(manager, config.RoutingConfig{
		Weights: map[string]int{"agy": 10, "codex": 100},
	})
	// Auto should skip disabled codex even though it has higher weight
	res, err := r.Route(context.Background(), router.RouteRequest{
		Strategy: router.Auto,
		TaskType: router.CodeReview,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Name() != "agy" {
		t.Errorf("expected agy (codex disabled), got %s", res.Name())
	}
	// Manual should refuse disabled codex
	_, err = r.Route(context.Background(), router.RouteRequest{
		Agent:    "codex",
		Strategy: router.Manual,
	})
	if err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Errorf("expected disabled error for codex, got: %v", err)
	}
}
