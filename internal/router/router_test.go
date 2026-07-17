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

	manager, err := agent.NewManager(1, a1, a2)
	if err != nil {
		t.Fatal(err)
	}

	r := router.New(manager, config.RoutingConfig{})

	// 1. Explicit selection of a healthy adapter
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

	manager, err := agent.NewManager(1, a1, a2, a3)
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

	// 2. Auto routing with capability that matches both, but with tie-breaker
	// Let's set weights to be equal and test tie-breaker (stable name sorting: "agy" < "claude")
	r2 := router.New(manager, config.RoutingConfig{
		Weights: map[string]int{
			"agy":    100,
			"claude": 100,
		},
	})
	res2, err := r2.Route(context.Background(), router.RouteRequest{
		Strategy: router.Auto,
		TaskType: router.CodeReview,
	})
	if err != nil {
		t.Fatal(err)
	}
	if res2.Name() != "agy" {
		t.Errorf("expected agy (due to name tie-breaker), got %s", res2.Name())
	}
}

func TestRouterNoSuitableAgent(t *testing.T) {
	a1 := &mockAdapter{name: "agy", caps: agent.Capabilities{Research: false}, healthy: true}
	manager, err := agent.NewManager(1, a1)
	if err != nil {
		t.Fatal(err)
	}
	r := router.New(manager, config.RoutingConfig{})

	_, err = r.Route(context.Background(), router.RouteRequest{
		Strategy: router.Auto,
		TaskType: router.Research,
	})
	if err != router.ErrNoSuitableAgent {
		t.Errorf("expected ErrNoSuitableAgent, got %v", err)
	}
}
