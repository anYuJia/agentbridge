package router

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/anYuJia/agentbridge/internal/agent"
	"github.com/anYuJia/agentbridge/internal/config"
)

type Strategy string

const (
	Manual   Strategy = "manual"
	Auto     Strategy = "auto"
	Weighted Strategy = "weighted"
)

type TaskType string

const (
	General            TaskType = "general"
	CodeReview         TaskType = "code_review"
	ArchitectureReview TaskType = "architecture_review"
	Research           TaskType = "research"
)

var (
	ErrNoSuitableAgent = errors.New("no suitable agent found")
)

type RouteRequest struct {
	Agent    string
	Strategy Strategy
	TaskType TaskType
}

type Router struct {
	manager *agent.Manager
	mu      sync.RWMutex
	config  config.RoutingConfig
	counter uint64
}

func New(manager *agent.Manager, cfg config.RoutingConfig) *Router {
	if cfg.DefaultStrategy == "" {
		cfg.DefaultStrategy = "auto"
	}
	return &Router{
		manager: manager,
		config:  cfg,
	}
}

// UpdateConfig replaces the routing configuration used for future Route calls.
// Safe for SIGHUP reload of weights and default_strategy.
func (r *Router) UpdateConfig(cfg config.RoutingConfig) {
	if cfg.DefaultStrategy == "" {
		cfg.DefaultStrategy = "auto"
	}
	// Copy weights map so callers cannot mutate router state after update.
	if cfg.Weights != nil {
		copied := make(map[string]int, len(cfg.Weights))
		for k, v := range cfg.Weights {
			copied[k] = v
		}
		cfg.Weights = copied
	}
	r.mu.Lock()
	r.config = cfg
	r.mu.Unlock()
}

// Config returns a snapshot of the current routing configuration.
func (r *Router) Config() config.RoutingConfig {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := r.config
	if out.Weights != nil {
		copied := make(map[string]int, len(out.Weights))
		for k, v := range out.Weights {
			copied[k] = v
		}
		out.Weights = copied
	}
	return out
}

// routingConfig returns a copy of the live routing config for Route decisions.
func (r *Router) routingConfig() config.RoutingConfig {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.config
}

func isValidStrategy(s Strategy) bool {
	switch s {
	case Manual, Auto, Weighted:
		return true
	case "":
		return true
	default:
		return false
	}
}

func isValidTaskType(t TaskType) bool {
	switch t {
	case General, CodeReview, ArchitectureReview, Research:
		return true
	case "":
		return true
	default:
		return false
	}
}

func (r *Router) Route(ctx context.Context, req RouteRequest) (agent.Adapter, error) {
	if !isValidStrategy(req.Strategy) {
		return nil, fmt.Errorf("unknown routing strategy: %q", req.Strategy)
	}
	if !isValidTaskType(req.TaskType) {
		return nil, fmt.Errorf("unknown task type: %q", req.TaskType)
	}

	cfg := r.routingConfig()
	var strategy Strategy
	if req.Strategy == "" {
		strategy = Strategy(cfg.DefaultStrategy)
	} else {
		strategy = req.Strategy
	}

	// 1. Explicit agent / manual strategy
	if req.Agent != "" || strategy == Manual {
		agentName := req.Agent
		if agentName == "" {
			return nil, fmt.Errorf("agent name must be specified for manual strategy")
		}
		if strings.ToLower(agentName) == "antigravity" {
			agentName = "agy"
		}
		if !r.manager.IsEnabled(agentName) {
			return nil, fmt.Errorf("explicitly selected agent %q is disabled", agentName)
		}
		adapter, err := r.manager.Adapter(agentName)
		if err != nil {
			return nil, err
		}
		if err := adapter.HealthCheck(ctx); err != nil {
			return nil, fmt.Errorf("explicitly selected agent %q is unhealthy: %w", adapter.Name(), err)
		}
		return adapter, nil
	}

	var reqCodeReview, reqArchReview, reqResearch bool
	switch req.TaskType {
	case CodeReview:
		reqCodeReview = true
	case ArchitectureReview:
		reqArchReview = true
	case Research:
		reqResearch = true
	}

	var candidates []agent.Adapter
	for _, name := range r.manager.Names() {
		if !r.manager.IsEnabled(name) {
			continue
		}
		adapter, err := r.manager.Adapter(name)
		if err != nil {
			continue
		}
		caps := adapter.Capabilities()
		if reqCodeReview && !caps.CodeReview {
			continue
		}
		if reqArchReview && !caps.ArchitectureReview {
			continue
		}
		if reqResearch && !caps.Research {
			continue
		}

		if err := adapter.HealthCheck(ctx); err != nil {
			continue
		}

		candidates = append(candidates, adapter)
	}

	if len(candidates) == 0 {
		return nil, ErrNoSuitableAgent
	}

	if strategy == Weighted {
		// Stably sort candidates by name
		sort.Slice(candidates, func(i, j int) bool {
			return strings.ToLower(candidates[i].Name()) < strings.ToLower(candidates[j].Name())
		})

		var totalWeight int
		for _, c := range candidates {
			w := cfg.Weights[strings.ToLower(c.Name())]
			if w < 0 {
				w = 0
			}
			totalWeight += w
		}

		if totalWeight > 0 {
			count := atomic.AddUint64(&r.counter, 1) - 1
			val := int(count % uint64(totalWeight))
			for _, c := range candidates {
				w := cfg.Weights[strings.ToLower(c.Name())]
				if w < 0 {
					w = 0
				}
				if val < w {
					return c, nil
				}
				val -= w
			}
		}

		// Fallback to round-robin if total weight is 0
		count := atomic.AddUint64(&r.counter, 1) - 1
		idx := int(count % uint64(len(candidates)))
		return candidates[idx], nil
	}

	// Auto Strategy: deterministically sort by configured weight (descending) and then name (ascending)
	sort.Slice(candidates, func(i, j int) bool {
		wI := cfg.Weights[strings.ToLower(candidates[i].Name())]
		wJ := cfg.Weights[strings.ToLower(candidates[j].Name())]
		if wI != wJ {
			return wI > wJ
		}
		return strings.ToLower(candidates[i].Name()) < strings.ToLower(candidates[j].Name())
	})

	return candidates[0], nil
}
