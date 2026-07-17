package mcpserver_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/anYuJia/agentbridge/internal/agent"
	"github.com/anYuJia/agentbridge/internal/bridge"
	mcpserver "github.com/anYuJia/agentbridge/internal/mcp"
	"github.com/anYuJia/agentbridge/internal/session"
	bridgesqlite "github.com/anYuJia/agentbridge/internal/storage/sqlite"
	"github.com/anYuJia/agentbridge/internal/workspace"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type fakeAdapter struct{}

func (*fakeAdapter) Name() string                      { return "agy" }
func (*fakeAdapter) HealthCheck(context.Context) error { return nil }
func (*fakeAdapter) Execute(context.Context, agent.Request) (agent.Response, error) {
	return agent.Response{Content: "ok"}, nil
}
func (*fakeAdapter) Stream(context.Context, agent.Request) agent.Stream {
	events := make(chan agent.Event, 2)
	errs := make(chan error)
	events <- agent.Event{Type: agent.EventStatus, Message: "working"}
	events <- agent.Event{Type: agent.EventText, Message: "agentbridge-ok"}
	close(events)
	close(errs)
	return agent.Stream{Events: events, Err: errs}
}

func TestAskAgentOverMCP(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	store, err := bridgesqlite.Open(ctx, filepath.Join(root, "sessions.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	agents, err := agent.NewManager(2, &fakeAdapter{})
	if err != nil {
		t.Fatal(err)
	}
	validator, err := workspace.NewValidator(true, []string{root})
	if err != nil {
		t.Fatal(err)
	}
	service := bridge.NewService(agents, session.NewManager(store, 10, 1000), validator, time.Minute)
	server := mcpserver.New("test", "v0", service)

	progress := make(chan string, 4)
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v0"}, &mcp.ClientOptions{
		ProgressNotificationHandler: func(_ context.Context, request *mcp.ProgressNotificationClientRequest) {
			progress <- request.Params.Message
		},
	})
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.Protocol().Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer serverSession.Close()
	clientSession, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer clientSession.Close()

	result, err := clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name:      "ask_agent",
		Arguments: map[string]any{"prompt": "test", "workspace": root},
		Meta:      mcp.Meta{"progressToken": "test-progress"},
	})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if result.IsError {
		t.Fatalf("tool error: %#v", result.Content)
	}
	if len(result.Content) != 1 || result.Content[0].(*mcp.TextContent).Text != "agentbridge-ok" {
		t.Fatalf("result = %#v", result.Content)
	}
	structured, ok := result.StructuredContent.(map[string]any)
	if !ok || structured["session_id"] == "" || structured["agent"] != "agy" {
		t.Fatalf("structured result = %#v", result.StructuredContent)
	}
	select {
	case <-progress:
	case <-time.After(time.Second):
		t.Fatal("no progress notification received")
	}
}
