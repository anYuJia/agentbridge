package bridge

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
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

// MetricsRecorder is the optional metrics interface used by Service.
// Implemented by operations.Metrics. Kept here as a small interface to avoid
// a hard import cycle between bridge and operations packages.
type MetricsRecorder interface {
	IncRequest(agent, taskType, status string)
	RecordDuration(agent, taskType string, seconds float64)
	IncStreamEvent(agent, eventType string)
	IncActiveRequests()
	DecActiveRequests()
}

type Service struct {
	agents     *agent.Manager
	sessions   *session.Manager
	workspace  *workspace.Validator
	timeout    time.Duration
	router     *router.Router
	routingMu  sync.RWMutex
	routing    config.RoutingConfig
	metrics    MetricsRecorder
	stateMu    sync.Mutex
	draining   bool
	inflight   sync.WaitGroup
	workCtx    context.Context
	cancelWork context.CancelFunc
}

func NewService(agents *agent.Manager, sessions *session.Manager, workspace *workspace.Validator, timeout time.Duration, router *router.Router, cfg config.Config) *Service {
	workCtx, cancelWork := context.WithCancel(context.Background())
	return &Service{
		agents: agents, sessions: sessions, workspace: workspace, timeout: timeout,
		router: router, routing: copyRouting(cfg.Routing), workCtx: workCtx, cancelWork: cancelWork,
	}
}

// SetMetrics attaches a metrics recorder. Safe to call before serving.
func (s *Service) SetMetrics(m MetricsRecorder) {
	s.metrics = m
}

// Drain stops accepting new agent work.
func (s *Service) Drain() {
	s.stateMu.Lock()
	s.draining = true
	s.stateMu.Unlock()
}

// IsDraining reports whether the service is draining.
func (s *Service) IsDraining() bool {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.draining
}

// WaitForDrain waits until all requests accepted before Drain have completed.
func (s *Service) WaitForDrain(ctx context.Context) error {
	s.Drain()
	done := make(chan struct{})
	go func() {
		s.inflight.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ForceCancel cancels every currently running adapter request.
func (s *Service) ForceCancel() { s.cancelWork() }

func (s *Service) beginRequest() bool {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.draining {
		return false
	}
	s.inflight.Add(1)
	return true
}

// UpdateRouting applies hot-reloadable routing settings for list_agents weights
// and subsequent route decisions via the embedded router.
func (s *Service) UpdateRouting(routing config.RoutingConfig) {
	routing = copyRouting(routing)
	s.routingMu.Lock()
	s.routing = routing
	s.routingMu.Unlock()
	if s.router != nil {
		s.router.UpdateConfig(routing)
	}
}

func (s *Service) routingSnapshot() config.RoutingConfig {
	s.routingMu.RLock()
	defer s.routingMu.RUnlock()
	return copyRouting(s.routing)
}

func (s *Service) ListAgents(ctx context.Context) []AgentInfo {
	routing := s.routingSnapshot()
	var list []AgentInfo
	for _, name := range s.agents.Names() {
		var info AgentInfo
		info.Name = name
		info.ConfiguredWeight = routing.Weights[name]

		adapter, err := s.agents.Adapter(name)
		if err != nil {
			continue
		}
		info.Capabilities = adapter.Capabilities()

		enabled := s.agents.IsEnabled(name)
		info.Enabled = enabled

		if enabled {
			healthErr := adapter.HealthCheck(ctx)
			if healthErr != nil {
				info.Healthy = false
				info.HealthError = healthErr.Error()
			} else {
				info.Healthy = true
			}
		}
		list = append(list, info)
	}
	return list
}

// Ask validates, executes, streams, and persists one agent turn.
func (s *Service) Ask(ctx context.Context, request AskRequest, onEvent func(agent.Event)) (agent.Response, error) {
	if !s.beginRequest() {
		return agent.Response{}, errors.New("server is draining; refusing new work")
	}
	defer s.inflight.Done()

	taskType := metricTaskType(request.TaskType)
	if s.metrics != nil {
		s.metrics.IncActiveRequests()
		defer s.metrics.DecActiveRequests()
	}

	started := time.Now()
	status := "success"
	var agentName string

	defer func() {
		if s.metrics != nil {
			if agentName == "" {
				agentName = "unrouted"
			}
			s.metrics.IncRequest(agentName, taskType, status)
			s.metrics.RecordDuration(agentName, taskType, time.Since(started).Seconds())
		}
	}()

	adapter, err := s.router.Route(ctx, router.RouteRequest{
		Agent:    request.Agent,
		Strategy: router.Strategy(request.Strategy),
		TaskType: router.TaskType(request.TaskType),
	})
	if err != nil {
		status = "error"
		return agent.Response{}, err
	}
	agentName = adapter.Name()
	canonicalWorkspace, err := s.workspace.Validate(request.Workspace)
	if err != nil {
		status = "error"
		return agent.Response{}, err
	}
	prepared, err := s.sessions.Prepare(ctx, request.SessionID, agentName, canonicalWorkspace, request.Prompt)
	if err != nil {
		status = "error"
		return agent.Response{}, err
	}

	runCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	stopWorkCancel := context.AfterFunc(s.workCtx, cancel)
	defer stopWorkCancel()
	stream, err := s.agents.Stream(runCtx, agentName, agent.Request{
		SessionID: prepared.Session.ID,
		Prompt:    prepared.AdapterPrompt,
		Workspace: canonicalWorkspace,
	})
	if err != nil {
		status = "error"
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
			if s.metrics != nil {
				s.metrics.IncStreamEvent(agentName, string(event.Type))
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
				if errors.Is(streamErr, context.Canceled) {
					status = "canceled"
				} else {
					status = "error"
				}
				if errors.Is(streamErr, context.DeadlineExceeded) {
					return agent.Response{}, fmt.Errorf("agent timed out after %s: %w", s.timeout, streamErr)
				}
				return agent.Response{}, streamErr
			}
		case <-runCtx.Done():
			if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
				status = "error"
				return agent.Response{}, fmt.Errorf("agent timed out after %s: %w", s.timeout, runCtx.Err())
			}
			status = "canceled"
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
		status = "error"
		return agent.Response{}, err
	}
	return response, nil
}

func copyRouting(routing config.RoutingConfig) config.RoutingConfig {
	out := routing
	if routing.Weights != nil {
		out.Weights = make(map[string]int, len(routing.Weights))
		for name, weight := range routing.Weights {
			out.Weights[name] = weight
		}
	}
	return out
}

func metricTaskType(taskType string) string {
	switch router.TaskType(taskType) {
	case "", router.General:
		return string(router.General)
	case router.CodeReview:
		return string(router.CodeReview)
	case router.ArchitectureReview:
		return string(router.ArchitectureReview)
	case router.Research:
		return string(router.Research)
	default:
		return "invalid"
	}
}
