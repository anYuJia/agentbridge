package bridge

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/anYuJia/agentbridge/internal/agent"
	"github.com/anYuJia/agentbridge/internal/session"
	"github.com/anYuJia/agentbridge/internal/workspace"
)

type AskRequest struct {
	Agent     string
	Prompt    string
	Workspace string
	SessionID string
}

type Service struct {
	agents    *agent.Manager
	sessions  *session.Manager
	workspace *workspace.Validator
	timeout   time.Duration
}

func NewService(agents *agent.Manager, sessions *session.Manager, workspace *workspace.Validator, timeout time.Duration) *Service {
	return &Service{agents: agents, sessions: sessions, workspace: workspace, timeout: timeout}
}

// Ask validates, executes, streams, and persists one agent turn.
func (s *Service) Ask(ctx context.Context, request AskRequest, onEvent func(agent.Event)) (agent.Response, error) {
	agentName := strings.ToLower(strings.TrimSpace(request.Agent))
	if agentName == "" {
		agentName = "agy"
	}
	if agentName == "antigravity" {
		agentName = "agy"
	}
	if _, err := s.agents.Adapter(agentName); err != nil {
		return agent.Response{}, err
	}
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
