package mcpserver

import (
	"bytes"
	"context"
	"fmt"

	"github.com/anYuJia/agentbridge/internal/agent"
	"github.com/anYuJia/agentbridge/internal/bridge"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type AskAgentInput struct {
	Agent     string `json:"agent,omitempty" jsonschema:"CLI agent name; defaults to agy (Antigravity CLI)"`
	Strategy  string `json:"strategy,omitempty" jsonschema:"Routing strategy: manual, auto, or weighted"`
	TaskType  string `json:"task_type,omitempty" jsonschema:"Task profile type: general, code_review, architecture_review, or research"`
	Prompt    string `json:"prompt" jsonschema:"Task or question for the CLI agent"`
	Workspace string `json:"workspace,omitempty" jsonschema:"Absolute or allowed-root-relative project directory; defaults to the server working directory"`
	SessionID string `json:"session_id,omitempty" jsonschema:"AgentBridge session UUID to continue; omit to create a session"`
}

type AskAgentOutput struct {
	SessionID  string `json:"session_id"`
	Agent      string `json:"agent"`
	Content    string `json:"content"`
	DurationMS int64  `json:"duration_ms"`
}

type ListAgentsInput struct{}

type ListAgentsOutput struct {
	Agents []bridge.AgentInfo `json:"agents"`
}

type Server struct {
	protocol *mcp.Server
}

func New(name, version string, service *bridge.Service) *Server {
	protocol := mcp.NewServer(&mcp.Implementation{Name: name, Version: version}, nil)
	mcp.AddTool(protocol, &mcp.Tool{
		Name:        "ask_agent",
		Description: "Send a task to a CLI AI agent in an allowed workspace. Returns a reusable session ID and streams progress when the client supplies a progress token.",
	}, func(ctx context.Context, request *mcp.CallToolRequest, input AskAgentInput) (*mcp.CallToolResult, AskAgentOutput, error) {
		progressToken := request.Params.GetProgressToken()
		var progress float64
		response, err := service.Ask(ctx, bridge.AskRequest{
			Agent:     input.Agent,
			Strategy:  input.Strategy,
			TaskType:  input.TaskType,
			Prompt:    input.Prompt,
			Workspace: input.Workspace,
			SessionID: input.SessionID,
		}, func(event agent.Event) {
			if progressToken == nil {
				return
			}
			progress++
			_ = request.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
				ProgressToken: progressToken,
				Progress:      progress,
				Message:       event.Message,
			})
		})
		if err != nil {
			return nil, AskAgentOutput{}, err
		}
		output := AskAgentOutput{
			SessionID:  response.SessionID,
			Agent:      response.Agent,
			Content:    response.Content,
			DurationMS: response.Duration.Milliseconds(),
		}
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: response.Content}},
		}, output, nil
	})

	mcp.AddTool(protocol, &mcp.Tool{
		Name:        "list_agents",
		Description: "List all supported CLI agents, their enabled/healthy status, capabilities, and configured weights.",
	}, func(ctx context.Context, request *mcp.CallToolRequest, input ListAgentsInput) (*mcp.CallToolResult, ListAgentsOutput, error) {
		agents := service.ListAgents(ctx)
		var text bytes.Buffer
		for _, info := range agents {
			text.WriteString(fmt.Sprintf("- Name: %s, Enabled: %t, Healthy: %t, Weight: %d\n", info.Name, info.Enabled, info.Healthy, info.ConfiguredWeight))
		}
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: text.String()}},
		}, ListAgentsOutput{Agents: agents}, nil
	})

	return &Server{protocol: protocol}
}

func (s *Server) Run(ctx context.Context) error {
	return s.protocol.Run(ctx, &mcp.StdioTransport{})
}

// Protocol exposes the SDK server for in-memory protocol tests.
func (s *Server) Protocol() *mcp.Server { return s.protocol }
