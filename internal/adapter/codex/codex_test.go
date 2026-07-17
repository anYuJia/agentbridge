package codex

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

// fakeCodex returns a path to a fake codex binary script in t.TempDir().
func fakeCodex(t *testing.T, name string, script string) string {
	t.Helper()
	binary := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return binary
}

func TestCodexAdapterStreamsJSONLEvents(t *testing.T) {
	binary := fakeCodex(t, "fake-codex-jsonl", `#!/bin/sh
	# Verify --json flag is present
	case " $* " in
	  *" --json "*) ;;
	  *) exit 10 ;;
	esac
	# Verify --sandbox with mode value
	case " $* " in
	  *" --sandbox read-only "*) ;;
	  *) exit 11 ;;
	esac
	# First positional should be "exec"
	case "$1" in exec) ;; *) exit 12 ;; esac
	# Last positional should be the prompt (POSIX-compatible last-arg)
	last=""
	for arg do
	  last=$arg
	done
	case "$last" in "hello") ;; *) exit 13 ;; esac
	printf '{"type":"status","message":"thinking"}\n'
	printf '{"type":"tool","tool":{"name":"Read","status":"running"}}\n'
	printf '{"type":"assistant","text":"Hello from Codex"}\n'
	printf '{"type":"result","text":"final answer"}\n'
`)
	a := New(config.CodexConfig{
		Binary:      binary,
		SandboxMode: "read-only",
	})
	eventsChan := make(chan agent.Event, 10)
	var errs []error
	ctx := context.Background()
	stream := a.Stream(ctx, agent.Request{Prompt: "hello", Workspace: t.TempDir()})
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
	// Expected: status "started", status "thinking", tool "Read", text "Hello from Codex", text "final answer"
	if len(results) < 4 {
		t.Fatalf("got %d events, expected >=4. Events: %+v", len(results), results)
	}
	if results[0].Type != agent.EventStatus || !strings.Contains(results[0].Message, "started") {
		t.Errorf("event[0]: expected status(started), got %s: %q", results[0].Type, results[0].Message)
	}
	// Check we got a status event for "thinking"
	var gotStatus bool
	for _, ev := range results {
		if ev.Type == agent.EventStatus && strings.Contains(ev.Message, "thinking") {
			gotStatus = true
			break
		}
	}
	if !gotStatus {
		t.Error("expected a status event containing 'thinking'")
	}
	// Check we got assistant text
	var gotAssistant bool
	for _, ev := range results {
		if ev.Type == agent.EventText && strings.Contains(ev.Message, "Hello from Codex") {
			gotAssistant = true
			break
		}
	}
	if !gotAssistant {
		t.Error("expected text event containing 'Hello from Codex'")
	}
}

func TestCodexAdapterExecuteReturnsContent(t *testing.T) {
	binary := fakeCodex(t, "fake-codex-exec", `#!/bin/sh
	case " $* " in *" --json "*) ;; *) exit 10 ;; esac
	case "$1" in exec) ;; *) exit 11 ;; esac
	printf '{"type":"assistant","text":"hello from codex"}\n'
	printf '{"type":"result","text":"done"}\n'
`)
	a := New(config.CodexConfig{Binary: binary})
	resp, err := a.Execute(context.Background(), agent.Request{Prompt: "do it", Workspace: t.TempDir()})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(resp.Content, "hello from codex") {
		t.Errorf("response content = %q, want hello from codex", resp.Content)
	}
	if resp.Agent != "codex" {
		t.Errorf("agent name = %q", resp.Agent)
	}
}

func TestCodexAdapterReadsPrompt(t *testing.T) {
	binary := fakeCodex(t, "fake-codex-prompt", `#!/bin/sh
	# Last positional should be the prompt (POSIX-compatible last-arg)
	last=""
	for arg do
	  last=$arg
	done
	case "$last" in "my special prompt text") ;; *) exit 10 ;; esac
	printf '{"type":"assistant","text":"ok"}\n'
`)
	a := New(config.CodexConfig{Binary: binary})
	_, err := a.Execute(context.Background(), agent.Request{Prompt: "my special prompt text", Workspace: t.TempDir()})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
}

func TestCodexAdapterHealthCheck(t *testing.T) {
	binary := fakeCodex(t, "fake-codex-health", `#!/bin/sh
	case "$1" in --version) printf 'Codex CLI 0.144.5\n' ;; *) exit 10 ;; esac
`)
	a := New(config.CodexConfig{Binary: binary})
	if err := a.HealthCheck(context.Background()); err != nil {
		t.Fatalf("HealthCheck: %v", err)
	}
}

func TestCodexAdapterHealthCheckMissingBinary(t *testing.T) {
	a := New(config.CodexConfig{Binary: "/nonexistent/codex"})
	if err := a.HealthCheck(context.Background()); err == nil {
		t.Fatal("expected health check error for missing binary")
	}
}

func TestCodexAdapterNonZeroExitWithStderr(t *testing.T) {
	binary := fakeCodex(t, "fake-codex-fail", `#!/bin/sh
	echo 'something went wrong' >&2
	exit 1
`)
	a := New(config.CodexConfig{Binary: binary})
	_, err := a.Execute(context.Background(), agent.Request{Prompt: "x", Workspace: t.TempDir()})
	if err == nil {
		t.Fatal("expected error for non-zero exit")
	}
	if !strings.Contains(err.Error(), "something went wrong") {
		t.Errorf("error should contain stderr diagnostics: %v", err)
	}
}

func TestCodexAdapterContextCancellation(t *testing.T) {
	binary := fakeCodex(t, "fake-codex-cancel", `#!/bin/sh
	sleep 10
`)
	a := New(config.CodexConfig{Binary: binary})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	_, err := a.Execute(ctx, agent.Request{Prompt: "test", Workspace: t.TempDir()})
	if err == nil {
		t.Fatal("expected context cancellation error, got nil")
	}
	if !strings.Contains(err.Error(), context.Canceled.Error()) {
		t.Errorf("expected context canceled error, got: %v", err)
	}
}

func TestCodexAdapterSandboxModeAndAskForApproval(t *testing.T) {
	binary := fakeCodex(t, "fake-codex-sandbox", `#!/bin/sh
	case " $* " in
	  *" --sandbox workspace-write "*) ;;
	  *) exit 10 ;;
	esac
	case " $* " in
	  *" --ask-for-approval on-request "*) ;;
	  *) exit 11 ;;
	esac
	case " $* " in *" --json "*) ;; *) exit 12 ;; esac
	printf '{"type":"assistant","text":"configured ok"}\n'
	printf '{"type":"result","text":"done"}\n'
`)
	a := New(config.CodexConfig{Binary: binary, SandboxMode: "workspace-write", ApprovalPolicy: "on-request"})
	resp, err := a.Execute(context.Background(), agent.Request{Prompt: "test", Workspace: t.TempDir()})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(resp.Content, "configured ok") {
		t.Errorf("content = %q, want configured ok", resp.Content)
	}
}

func TestCodexAdapterFullAutoCompatFlag(t *testing.T) {
	binary := fakeCodex(t, "fake-codex-full-auto", `#!/bin/sh
	case " $* " in
	  *" --full-auto "*) printf '{"type":"assistant","text":"full auto mode"}\n' ;;
	  *) exit 10 ;;
	esac
	printf '{"type":"result","text":"done"}\n'
`)
	a := New(config.CodexConfig{Binary: binary, FullAuto: true})
	resp, err := a.Execute(context.Background(), agent.Request{Prompt: "test", Workspace: t.TempDir()})
	if err != nil {
		t.Fatalf("Execute with full_auto: %v", err)
	}
	if !strings.Contains(resp.Content, "full auto mode") {
		t.Errorf("content = %q, want full auto mode", resp.Content)
	}
}

func TestCodexAdapterJSONLProtocolError(t *testing.T) {
	binary := fakeCodex(t, "fake-codex-bad-json", `#!/bin/sh
	printf 'not valid json\n'
	printf '{"type":"assistant","text":"ok"}\n'
`)
	a := New(config.CodexConfig{Binary: binary})
	_, err := a.Execute(context.Background(), agent.Request{Prompt: "x", Workspace: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "protocol error") {
		t.Fatalf("expected protocol error for bad JSONL, got: %v", err)
	}
}

func TestCodexAdapterJSONLUnknownTypeSafeIgnored(t *testing.T) {
	binary := fakeCodex(t, "fake-codex-unknown", `#!/bin/sh
	printf '{"type":"unknown_future_type","message":"some data"}\n'
	printf '{"type":"assistant","text":"known work"}\n'
	printf '{"type":"result","text":"done"}\n'
`)
	a := New(config.CodexConfig{Binary: binary})
	resp, err := a.Execute(context.Background(), agent.Request{Prompt: "x", Workspace: t.TempDir()})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(resp.Content, "known work") {
		t.Errorf("content lost unknown type safe ignore: %q", resp.Content)
	}
}

func TestCodexAdapterCapabilitiesShellBySandboxMode(t *testing.T) {
	// read-only and blank → no shell
	if caps := New(config.CodexConfig{SandboxMode: "read-only"}).Capabilities(); caps.Shell {
		t.Error("Shell should be false for read-only sandbox")
	}
	// workspace-write → adequate for most code tasks
	if caps := New(config.CodexConfig{SandboxMode: "workspace-write"}).Capabilities(); caps.Shell {
		t.Error("Shell should be false for workspace-write (no arbitrary command exec)")
	}
	// danger-full-access → shell enabled
	if caps := New(config.CodexConfig{SandboxMode: "danger-full-access"}).Capabilities(); !caps.Shell {
		t.Error("Shell should be true for danger-full-access sandbox mode")
	}
}

func TestCodexAdapterCapabilitiesShellByFullAuto(t *testing.T) {
	if caps := New(config.CodexConfig{FullAuto: true}).Capabilities(); !caps.Shell {
		t.Error("Shell should be true when full_auto=true (deprecated compat)")
	}
}

func TestCodexAdapterItemEventParsing(t *testing.T) {
	binary := fakeCodex(t, "fake-codex-items", `#!/bin/sh
	printf '{"type":"item","item":{"type":"agent_message","text":"item text"}}\n'
	printf '{"type":"item.completed","item":{"type":"tool","name":"search","status":"done"}}\n'
	printf '{"type":"result","text":"done"}\n'
`)
	a := New(config.CodexConfig{Binary: binary})
	resp, err := a.Execute(context.Background(), agent.Request{Prompt: "x", Workspace: t.TempDir()})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(resp.Content, "item text") {
		t.Errorf("item text not in response: %q", resp.Content)
	}
}

func TestCodexAdapterIssueError(t *testing.T) {
	binary := fakeCodex(t, "fake-codex-error", `#!/bin/sh
	printf '{"type":"error","error":"rate limit exceeded"}\n'
	printf '{"type":"result","text":"partial"}\n'
`)
	a := New(config.CodexConfig{Binary: binary})
	resp, err := a.Execute(context.Background(), agent.Request{Prompt: "x", Workspace: t.TempDir()})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(resp.Content, "partial") {
		t.Errorf("content = %q, want partial", resp.Content)
	}
}
