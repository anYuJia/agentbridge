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

func TestCodexAdapterStreamsOutputLines(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "fake-codex")
	script := `#!/bin/sh
	# Verify args: codex exec <prompt> [--flags...]
	case "$1" in exec) ;; *) exit 10 ;; esac
	case "$2" in "test task") ;; *) exit 11 ;; esac
	IFS= read -r stdin_content 2>/dev/null || true
	printf 'line one\n'
	printf 'line two\n'
`
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	a := New(config.CodexConfig{
		Enabled: true,
		Binary:  binary,
	})

	eventsChan := make(chan agent.Event, 10)
	var errs []error
	ctx := context.Background()

	stream := a.Stream(ctx, agent.Request{Prompt: "test task", Workspace: t.TempDir()})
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

	// Expect: status started, then "line one\n", "line two\n"
	if len(results) < 2 {
		t.Fatalf("got %d events, expected at least 2", len(results))
	}
	if results[0].Type != agent.EventStatus || !strings.Contains(results[0].Message, "started") {
		t.Errorf("event[0]: expected Status(started), got Type=%s Message=%q", results[0].Type, results[0].Message)
	}
	var textLines []string
	for _, ev := range results[1:] {
		if ev.Type == agent.EventText {
			textLines = append(textLines, strings.TrimSpace(ev.Message))
		}
	}
	if len(textLines) < 2 {
		t.Fatalf("expected at least 2 text lines, got %d: %v", len(textLines), textLines)
	}
	if textLines[0] != "line one" {
		t.Errorf("text line 0 = %q, want %q", textLines[0], "line one")
	}
	if textLines[1] != "line two" {
		t.Errorf("text line 1 = %q, want %q", textLines[1], "line two")
	}
}

func TestCodexAdapterExecuteReturnsContent(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "fake-codex-exec")
	script := `#!/bin/sh
	case "$1" in exec) ;; *) exit 10 ;; esac
	printf 'hello from codex\n'
`
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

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
	binary := filepath.Join(t.TempDir(), "fake-codex-prompt")
	script := `#!/bin/sh
	case "$2" in "my special prompt text") ;; *) exit 10 ;; esac
	printf 'ok\n'
`
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	a := New(config.CodexConfig{Binary: binary})
	_, err := a.Execute(context.Background(), agent.Request{Prompt: "my special prompt text", Workspace: t.TempDir()})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
}

func TestCodexAdapterHealthCheck(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "fake-codex-health")
	script := `#!/bin/sh
	case "$1" in --version) printf 'Codex CLI 0.144.5\n' ;; *) exit 10 ;; esac
`
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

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

func TestCodexAdapterNonZeroExit(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "fake-codex-fail")
	script := `#!/bin/sh
	echo 'something went wrong' >&2
	exit 1
`
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	a := New(config.CodexConfig{Binary: binary})
	_, err := a.Execute(context.Background(), agent.Request{Prompt: "x", Workspace: t.TempDir()})
	if err == nil {
		t.Fatal("expected error for non-zero exit")
	}
	if !strings.Contains(err.Error(), "something went wrong") && !strings.Contains(err.Error(), "failed") {
		t.Errorf("error should mention failure: %v", err)
	}
}

func TestCodexAdapterContextCancellation(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "fake-codex-cancel")
	script := `#!/bin/sh
	sleep 10
`
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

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

func TestCodexAdapterSandboxFlag(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "fake-codex-sandbox")
	script := `#!/bin/sh
	case " $* " in
	  *" --sandbox "*) printf 'sandbox active\n' ;;
	  *) exit 10 ;;
	esac
`
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	a := New(config.CodexConfig{Binary: binary, Sandbox: true})
	resp, err := a.Execute(context.Background(), agent.Request{Prompt: "test", Workspace: t.TempDir()})
	if err != nil {
		t.Fatalf("Execute with sandbox: %v", err)
	}
	if !strings.Contains(resp.Content, "sandbox active") {
		t.Errorf("content = %q, want sandbox active", resp.Content)
	}
}

func TestCodexAdapterApprovalPolicyFlag(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "fake-codex-approval")
	script := `#!/bin/sh
	case " $* " in
	  *" --approval-policy auto "*) printf 'approved\n' ;;
	  *) exit 10 ;;
	esac
`
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	a := New(config.CodexConfig{Binary: binary, ApprovalPolicy: "auto"})
	resp, err := a.Execute(context.Background(), agent.Request{Prompt: "test", Workspace: t.TempDir()})
	if err != nil {
		t.Fatalf("Execute with approval policy: %v", err)
	}
	if !strings.Contains(resp.Content, "approved") {
		t.Errorf("content = %q, want approved", resp.Content)
	}
}

func TestCodexAdapterFullAutoFlag(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "fake-codex-full-auto")
	script := `#!/bin/sh
	case " $* " in
	  *" --full-auto "*) printf 'full auto mode\n' ;;
	  *) exit 10 ;;
	esac
`
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	a := New(config.CodexConfig{Binary: binary, FullAuto: true})
	resp, err := a.Execute(context.Background(), agent.Request{Prompt: "test", Workspace: t.TempDir()})
	if err != nil {
		t.Fatalf("Execute with full_auto: %v", err)
	}
	if !strings.Contains(resp.Content, "full auto mode") {
		t.Errorf("content = %q, want full auto mode", resp.Content)
	}
}

func TestCodexAdapterCapabilitiesShellDisabled(t *testing.T) {
	a := New(config.CodexConfig{
		ApprovalPolicy: "plan",
		FullAuto:       false,
	})
	caps := a.Capabilities()
	if caps.Shell {
		t.Error("Shell should be false when full_auto=false and approval_policy is 'plan'")
	}
}

func TestCodexAdapterCapabilitiesShellEnabledWithFullAuto(t *testing.T) {
	a := New(config.CodexConfig{
		FullAuto: true,
	})
	caps := a.Capabilities()
	if !caps.Shell {
		t.Error("Shell should be true when full_auto=true")
	}
}
