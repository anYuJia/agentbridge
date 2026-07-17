package router

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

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
	config  config.RoutingConfig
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

func (r *Router) Route(ctx context.Context, req RouteRequest) (agent.Adapter, error) {
	strategy := req.Strategy
	if strategy == "" {
		strategy = Strategy(r.config.DefaultStrategy)
	}

	// 1. Explicit agent
	if req.Agent != "" || strategy == Manual {
		agentName := req.Agent
		if agentName == "" {
			return nil, fmt.Errorf("agent name must be specified for manual strategy")
		}
		if strings.ToLower(agentName) == "antigravity" {
			agentName = "agy"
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

	// Sort candidates by priority:
	// 4. Configured weight (descending)
	// 5. Stable name sorting as tie-breaker (ascending)
	sort.Slice(candidates, func(i, j int) bool {
		wI := r.config.Weights[strings.ToLower(candidates[i].Name())]
		wJ := r.config.Weights[strings.ToLower(candidates[j].Name())]
		if wI != wJ {
			return wI > wJ
		}
		return strings.ToLower(candidates[i].Name()) < strings.ToLower(candidates[j].Name())
	})

	return candidates[0], nil
}
