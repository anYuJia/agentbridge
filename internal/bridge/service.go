package bridge

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anYuJia/agentbridge/internal/agent"
	"github.com/anYuJia/agentbridge/internal/config"
	"github.com/anYuJia/agentbridge/internal/router"
	"github.com/anYuJia/agentbridge/internal/session"
	"github.com/anYuJia/agentbridge/internal/workspace"
)

type AskRequest struct {
	Agent     string
	Strategy  string
	TaskType  string
	Prompt    string
	Workspace string
	SessionID string
}

type AgentInfo struct {
	Name             string             `json:"name"`
	Enabled          bool               `json:"enabled"`
	Healthy          bool               `json:"healthy"`
	Capabilities     agent.Capabilities `json:"capabilities"`
	ConfiguredWeight int                `json:"configured_weight"`
	HealthError      string             `json:"health_error,omitempty"`
}

type Service struct {
	agents    *agent.Manager
	sessions  *session.Manager
	workspace *workspace.Validator
	timeout   time.Duration
	router    *router.Router
	cfg       config.Config
}

func NewService(agents *agent.Manager, sessions *session.Manager, workspace *workspace.Validator, timeout time.Duration, router *router.Router, cfg config.Config) *Service {
	return &Service{agents: agents, sessions: sessions, workspace: workspace, timeout: timeout, router: router, cfg: cfg}
}

func (s *Service) ListAgents(ctx context.Context) []AgentInfo {
	var list []AgentInfo
	names := []string{"agy", "claude"}
	for _, name := range s.agents.Names() {
		found := false
		for _, n := range names {
			if n == name {
				found = true
				break
			}
		}
		if !found {
			names = append(names, name)
		}
	}
	for _, name := range names {
		var info AgentInfo
		info.Name = name
		info.ConfiguredWeight = s.cfg.Routing.Weights[name]

		enabled := false
		if name == "agy" {
			enabled = s.cfg.Adapters.Antigravity.Enabled
		} else if name == "claude" {
			enabled = s.cfg.Adapters.Claude.Enabled
		} else {
			_, err := s.agents.Adapter(name)
			enabled = (err == nil)
		}
		info.Enabled = enabled

		if enabled {
			adapter, err := s.agents.Adapter(name)
			if err == nil {
				info.Capabilities = adapter.Capabilities()
				healthErr := adapter.HealthCheck(ctx)
				if healthErr != nil {
					info.Healthy = false
					info.HealthError = healthErr.Error()
				} else {
					info.Healthy = true
				}
			} else {
				info.Enabled = false
			}
		}
		list = append(list, info)
	}
	return list
}

// Ask validates, executes, streams, and persists one agent turn.
func (s *Service) Ask(ctx context.Context, request AskRequest, onEvent func(agent.Event)) (agent.Response, error) {
	adapter, err := s.router.Route(ctx, router.RouteRequest{
		Agent:    request.Agent,
		Strategy: router.Strategy(request.Strategy),
		TaskType: router.TaskType(request.TaskType),
	})
	if err != nil {
		return agent.Response{}, err
	}
	agentName := adapter.Name()
	canonicalWorkspace, err := s.workspace.Validate(request.Workspace)
	if err != nil {
		return agent.Response{}, err
	}
	prepared, err := s.sessions.Prepare(ctx, request.SessionID, agentName, canonicalWorkspace, request.Prompt)
	if err != nil {
		return agent.Response{}, err
	}

	runCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	started := time.Now()
	stream, err := s.agents.Stream(runCtx, agentName, agent.Request{
		SessionID: prepared.Session.ID,
		Prompt:    prepared.AdapterPrompt,
		Workspace: canonicalWorkspace,
	})
	if err != nil {
		return agent.Response{}, err
	}
	var content strings.Builder
	for stream.Events != nil || stream.Err != nil {
		select {
		case event, ok := <-stream.Events:
			if !ok {
				stream.Events = nil
				continue
			}
			if event.Type == agent.EventText {
				content.WriteString(event.Message)
			}
			if onEvent != nil {
				onEvent(event)
			}
		case streamErr, ok := <-stream.Err:
			if !ok {
				stream.Err = nil
				continue
			}
			if streamErr != nil {
				if errors.Is(streamErr, context.DeadlineExceeded) {
					return agent.Response{}, fmt.Errorf("agent timed out after %s: %w", s.timeout, streamErr)
				}
				return agent.Response{}, streamErr
			}
		case <-runCtx.Done():
			if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
				return agent.Response{}, fmt.Errorf("agent timed out after %s: %w", s.timeout, runCtx.Err())
			}
			return agent.Response{}, runCtx.Err()
		}
	}

	response := agent.Response{
		SessionID: prepared.Session.ID,
		Agent:     agentName,
		Content:   content.String(),
		StartedAt: started,
		Duration:  time.Since(started),
	}
	if err := s.sessions.Commit(ctx, prepared, response.Content); err != nil {
		return agent.Response{}, err
	}
	return response, nil
}
