package claude

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anYuJia/agentbridge/internal/agent"
	"github.com/anYuJia/agentbridge/internal/config"
)

func TestClaudeAdapterStreamsEvents(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "fake-claude")
	script := `#!/bin/sh
args=" $* "
case "$args" in *" --print "*) ;; *) exit 10 ;; esac
case "$args" in *" --output-format stream-json "*) ;; *) exit 11 ;; esac
case "$args" in *" --include-partial-messages "*) ;; *) exit 12 ;; esac
case "$args" in *" --verbose "*) ;; *) exit 13 ;; esac
case "$args" in *" --permission-mode plan "*) ;; *) exit 14 ;; esac
case "$args" in *" --dangerously-skip-permissions "*) ;; *) exit 15 ;; esac

IFS= read -r prompt
[ "$prompt" = "hello prompt" ] || exit 16

printf '%s\n' '{"type":"init"}'
printf '%s\n' '{"type":"assistant","message":{"content":[{"type":"text","text":"hello"}]}}'
printf '%s\n' '{"type":"assistant","message":{"content":[{"type":"text","text":"hello world"}]}}'
printf '%s\n' '{"type":"tool_use","tool_use":{"name":"view_file","input":{"path":"t.txt"},"id":"1"}}'
printf '%s\n' '{"type":"tool_result","tool_result":{"name":"view_file","output":"ok","id":"1"}}'
printf '%s\n' '{"type":"result","result":{"status":"success"}}'
`
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	a := New(config.ClaudeConfig{
		Enabled:                    true,
		Binary:                     binary,
		PermissionMode:             "plan",
		DangerouslySkipPermissions: true,
	})

	eventsChan := make(chan agent.Event, 10)
	var errs []error
	ctx := context.Background()

	stream := a.Stream(ctx, agent.Request{Prompt: "hello prompt", Workspace: t.TempDir()})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for ev := range stream.Events {
			eventsChan <- ev
		}
	}()
	for err := range stream.Err {
		if err != nil {
			errs = append(errs, err)
		}
	}
	wg.Wait()

	if len(errs) > 0 {
		t.Fatalf("Stream errors: %v", errs)
	}

	close(eventsChan)
	var results []agent.Event
	for ev := range eventsChan {
		results = append(results, ev)
	}

	// We expect:
	// 1. Claude CLI started
	// 2. Claude session initialized
	// 3. "hello" (first text chunk)
	// 4. " world" (increment for "hello world")
	// 5. Tool use event
	// 6. Tool result event
	expected := []struct {
		typ agent.EventType
		msg string
	}{
		{agent.EventStatus, "Claude CLI started"},
		{agent.EventStatus, "Claude session initialized"},
		{agent.EventText, "hello"},
		{agent.EventText, " world"},
		{agent.EventTool, "Claude tool use view_file: {\"path\":\"t.txt\"}"},
		{agent.EventTool, "Claude tool result view_file: \"ok\""},
	}

	if len(results) != len(expected) {
		t.Fatalf("got %d events, expected %d. Got events: %+v", len(results), len(expected), results)
	}

	for i, exp := range expected {
		if results[i].Type != exp.typ || !strings.Contains(results[i].Message, exp.msg) {
			t.Errorf("Index %d: got {Type: %s, Message: %q}, expected {Type: %s, Message: %q}",
				i, results[i].Type, results[i].Message, exp.typ, exp.msg)
		}
	}
}

func TestClaudeAdapterNonZeroExitAndResultError(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "fake-claude-err")
	script := `#!/bin/sh
printf '%s\n' '{"type":"result","result":{"status":"error","error":"rate limit reached"}}'
exit 1
`
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	a := New(config.ClaudeConfig{
		Enabled: true,
		Binary:  binary,
	})

	_, err := a.Execute(context.Background(), agent.Request{Prompt: "test", Workspace: t.TempDir()})
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "rate limit reached") {
		t.Errorf("expected rate limit reached in error, got: %v", err)
	}
}

func TestClaudeAdapterStderrNoDeadlock(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "fake-claude-stderr")
	script := `#!/bin/sh
# Output 1MB of stderr to verify no deadlock
dd if=/dev/zero bs=1024 count=1000 2>&1 | tr '\000' 'x' >&2
printf '%s\n' '{"type":"result","result":{"status":"success"}}'
`
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	a := New(config.ClaudeConfig{
		Enabled: true,
		Binary:  binary,
	})

	_, err := a.Execute(context.Background(), agent.Request{Prompt: "test", Workspace: t.TempDir()})
	if err != nil {
		t.Fatalf("expected success, got error: %v", err)
	}
}

func TestClaudeAdapterContextCancellation(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "fake-claude-cancel")
	script := `#!/bin/sh
sleep 10
`
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	a := New(config.ClaudeConfig{
		Enabled: true,
		Binary:  binary,
	})

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()

	_, err := a.Execute(ctx, agent.Request{Prompt: "test", Workspace: t.TempDir()})
	if err == nil {
		t.Fatal("expected context cancelled error, got nil")
	}
	if !strings.Contains(err.Error(), context.Canceled.Error()) {
		t.Errorf("expected context canceled error, got: %v", err)
	}
}
