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
	// Real stream-json event format from Claude Code log and documentation
	script := `#!/bin/sh
args=" $* "
case "$args" in *" --print "*) ;; *) exit 10 ;; esac
case "$args" in *" --output-format stream-json "*) ;; *) exit 11 ;; esac
case "$args" in *" --include-partial-messages "*) ;; *) exit 12 ;; esac
case "$args" in *" --verbose "*) ;; *) exit 13 ;; esac
case "$args" in *" --permission-mode plan "*) ;; *) exit 14 ;; esac
case "$args" in *" --no-session-persistence "*) ;; *) exit 15 ;; esac
case "$args" in *" --dangerously-skip-permissions "*) ;; *) exit 16 ;; esac

IFS= read -r prompt
[ "$prompt" = "hello prompt" ] || exit 17

printf '%s\n' '{"type":"system","subtype":"init","cwd":"/workspace"}'
printf '%s\n' '{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello"}}}'
printf '%s\n' '{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" world"}}}'
printf '%s\n' '{"type":"stream_event","event":{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","name":"Read","id":"call_1","input":{"path":"t.txt"}}}}'
printf '%s\n' '{"type":"user","message":{"id":"msg_1","role":"user","content":[{"type":"tool_result","tool_use_id":"call_1","output":"ok","name":"Read"}]}}'
printf '%s\n' '{"type":"assistant","message":{"id":"msg_2","role":"assistant","content":[{"type":"text","text":"hello world"}]}}'
printf '%s\n' '{"type":"result","subtype":"success","is_error":false}'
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

	// Expected sequence:
	// 1. Claude CLI started
	// 2. Claude session initialized
	// 3. "hello" (delta)
	// 4. " world" (delta)
	// 5. Tool use event (from content_block_start)
	// 6. Tool result event (from user message content)
	// Deduplication should ensure the final "assistant" message is deduplicated and not printed again as "hello world" since we already streamed "hello world" via deltas.
	expected := []struct {
		typ agent.EventType
		msg string
	}{
		{agent.EventStatus, "Claude CLI started"},
		{agent.EventStatus, "Claude session initialized"},
		{agent.EventText, "hello"},
		{agent.EventText, " world"},
		{agent.EventTool, "Claude tool use Read: {\"path\":\"t.txt\"}"},
		{agent.EventTool, "Claude tool result Read: \"ok\""},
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
printf '%s\n' '{"type":"result","subtype":"error","is_error":true,"result":"rate limit reached"}'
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
printf '%s\n' '{"type":"result","subtype":"success","is_error":false}'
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
