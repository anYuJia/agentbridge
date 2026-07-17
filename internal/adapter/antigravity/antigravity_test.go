package antigravity

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/anYuJia/agentbridge/internal/agent"
	"github.com/anYuJia/agentbridge/internal/config"
)

func TestAdapterStreamsAntigravityEvents(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "fake-agy")
	script := `#!/bin/sh
args=" $* "
case "$args" in *" --output-format stream-json "*) ;; *) exit 10 ;; esac
case "$args" in *" --mode plan "*) ;; *) exit 11 ;; esac
case "$args" in *" --sandbox "*) ;; *) exit 12 ;; esac
case "$args" in *" test "*) exit 13 ;; esac
IFS= read -r prompt
[ "$prompt" = "test" ] || exit 14
printf '%s\n' '{"event":"init","conversation_id":"x","init":{"permission_mode":"request-review"}}'
printf '%s\n' '{"event":"step_update","step_update":{"state":"ACTIVE","step_type":"tool","tool_name":"view_file"}}'
printf '%s\n' '{"event":"step_update","step_update":{"state":"DONE","step_type":"agent_response"}}'
printf '%s\n' '{"event":"result","result":{"status":"SUCCESS","response":"agentbridge-ok"}}'
`
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	a := New(config.AntigravityConfig{
		Binary: binary, Mode: "plan", Sandbox: true, PrintTimeout: time.Minute,
	})
	response, err := a.Execute(context.Background(), agent.Request{Prompt: "test", Workspace: t.TempDir()})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if response.Content != "agentbridge-ok" {
		t.Fatalf("content = %q", response.Content)
	}
}

func TestAdapterReportsResultError(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "fake-agy")
	script := `#!/bin/sh
printf '%s\n' '{"event":"result","result":{"status":"ERROR","response":"","error":"quota reached"}}'
exit 1
`
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	a := New(config.AntigravityConfig{Binary: binary, Mode: "plan", PrintTimeout: time.Minute})
	_, err := a.Execute(context.Background(), agent.Request{Prompt: "test", Workspace: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "quota reached") {
		t.Fatalf("error = %v", err)
	}
}

func TestAdapterRejectsEmptySuccessfulResult(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "fake-agy")
	script := `#!/bin/sh
printf '%s\n' '{"event":"result","result":{"status":"SUCCESS","response":""}}'
echo 'headless permission denied' >&2
`
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	a := New(config.AntigravityConfig{Binary: binary, Mode: "plan", PrintTimeout: time.Minute})
	_, err := a.Execute(context.Background(), agent.Request{Prompt: "test", Workspace: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "headless permission denied") {
		t.Fatalf("error = %v", err)
	}
}

func TestParseToolStep(t *testing.T) {
	parsed, err := parseEvent([]byte(`{"event":"step_update","step_update":{"state":"ERROR","step_type":"tool","tool_name":"run_command"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if parsed.eventType != agent.EventTool || parsed.message != "Antigravity tool run_command: error" {
		t.Fatalf("parsed = %#v", parsed)
	}
}

func TestAdapterPassesConfiguredPermissionBypass(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "fake-agy")
	script := `#!/bin/sh
args=" $* "
case "$args" in *" --dangerously-skip-permissions "*) ;; *) exit 20 ;; esac
IFS= read -r prompt
printf '%s\n' '{"event":"result","result":{"status":"SUCCESS","response":"ok"}}'
`
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	a := New(config.AntigravityConfig{
		Binary: binary, Mode: "plan", Sandbox: true,
		DangerouslySkipPermissions: true, PrintTimeout: time.Minute,
	})
	response, err := a.Execute(context.Background(), agent.Request{Prompt: "test", Workspace: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if response.Content != "ok" {
		t.Fatalf("content = %q", response.Content)
	}
}
