package mcpserver

import (
	"context"

	"github.com/anYuJia/agentbridge/internal/agent"
	"github.com/anYuJia/agentbridge/internal/bridge"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type AskAgentInput struct {
	Agent     string `json:"agent,omitempty" jsonschema:"CLI agent name; defaults to agy (Antigravity CLI)"`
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
	return &Server{protocol: protocol}
}

func (s *Server) Run(ctx context.Context) error {
	return s.protocol.Run(ctx, &mcp.StdioTransport{})
}

// Protocol exposes the SDK server for in-memory protocol tests.
func (s *Server) Protocol() *mcp.Server { return s.protocol }
