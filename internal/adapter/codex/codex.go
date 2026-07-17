package codex

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/anYuJia/agentbridge/internal/agent"
	"github.com/anYuJia/agentbridge/internal/config"
)

const (
	maxOutputLine = 16 << 20
	maxStderr     = 64 << 10
	maxInput      = 8 << 20
)

// Adapter for the OpenAI Codex CLI (codex).
// Codex CLI is a native coding agent that runs locally. In headless/CI mode,
// it uses "codex exec" to accept a prompt and produce output on stdout.
//
// Streaming: Codex CLI does not emit structured JSON stream events in its
// current version. The adapter reads stdout line-by-line and emits each line
// as EventText. Stderr is captured into a capped buffer and included in error
// diagnostics on non-zero exit.
//
// NativeSessions: Codex CLI does not expose a portable session API that
// AgentBridge can reuse. All session management is handled by AgentBridge's
// own SQLite-backed portable session layer.
type Adapter struct {
	binary         string
	model          string
	sandbox        bool
	approvalPolicy string
	fullAuto       bool
	environment    []string
}

// New creates a new Codex adapter from configuration.
func New(cfg config.CodexConfig) *Adapter {
	env := make([]string, 0, len(cfg.Environment))
	for k, v := range cfg.Environment {
		env = append(env, k+"="+v)
	}
	return &Adapter{
		binary:         cfg.Binary,
		model:          cfg.Model,
		sandbox:        cfg.Sandbox,
		approvalPolicy: cfg.ApprovalPolicy,
		fullAuto:       cfg.FullAuto,
		environment:    env,
	}
}

func (a *Adapter) Name() string { return "codex" }

func (a *Adapter) Capabilities() agent.Capabilities {
	caps := agent.Capabilities{
		CodeReview:         true,
		ArchitectureReview: true,
		Research:           true,
		Streaming:          true,
		NativeSessions:     false,
	}
	// Codex CLI can execute shell commands when configured with full_auto
	// or approval_policy that allows command execution.
	if a.fullAuto || isPermissiveApprovalPolicy(a.approvalPolicy) {
		caps.Shell = true
	}
	return caps
}

func isPermissiveApprovalPolicy(policy string) bool {
	return policy == "auto" || policy == "acceptEdits" || policy == "bypassPermissions"
}

func (a *Adapter) HealthCheck(ctx context.Context) error {
	if _, err := exec.LookPath(a.binary); err != nil {
		return fmt.Errorf("find Codex CLI %q: %w", a.binary, err)
	}
	healthCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	output, err := exec.CommandContext(healthCtx, a.binary, "--version").Output()
	if err != nil {
		return fmt.Errorf("run Codex CLI version check: %w", err)
	}
	if strings.TrimSpace(string(output)) == "" {
		return errors.New("Codex CLI version check returned empty output")
	}
	return nil
}

func (a *Adapter) Execute(ctx context.Context, request agent.Request) (agent.Response, error) {
	started := time.Now()
	stream := a.Stream(ctx, request)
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
		case err, ok := <-stream.Err:
			if !ok {
				stream.Err = nil
				continue
			}
			if err != nil {
				return agent.Response{}, err
			}
		case <-ctx.Done():
			return agent.Response{}, ctx.Err()
		}
	}
	return agent.Response{
		SessionID: request.SessionID,
		Agent:     a.Name(),
		Content:   content.String(),
		StartedAt: started,
		Duration:  time.Since(started),
	}, nil
}

func (a *Adapter) Stream(ctx context.Context, request agent.Request) agent.Stream {
	events := make(chan agent.Event, 16)
	errs := make(chan error, 1)
	go func() {
		defer close(events)
		defer close(errs)
		if err := a.run(ctx, request, events); err != nil {
			errs <- err
		}
	}()
	return agent.Stream{Events: events, Err: errs}
}

func (a *Adapter) run(ctx context.Context, request agent.Request, events chan<- agent.Event) error {
	if len(request.Prompt) > maxInput {
		return fmt.Errorf("Codex prompt exceeds %d-byte input limit", maxInput)
	}

	// Codex CLI non-interactive mode: "codex exec" accepts a prompt argument.
	// We pass the prompt directly as a positional argument to avoid stdin races.
	args := []string{"exec", request.Prompt}

	if a.model != "" {
		args = append(args, "--model", a.model)
	}
	if a.sandbox {
		args = append(args, "--sandbox")
	}
	if a.approvalPolicy != "" {
		args = append(args, "--approval-policy", a.approvalPolicy)
	}
	if a.fullAuto {
		args = append(args, "--full-auto")
	}

	codexExec := exec.CommandContext(ctx, a.binary, args...)
	configureProcess(codexExec)
	codexExec.Dir = request.Workspace
	codexExec.Env = append(os.Environ(), a.environment...)

	stdout, err := codexExec.StdoutPipe()
	if err != nil {
		return fmt.Errorf("open Codex stdout: %w", err)
	}
	stderr, err := codexExec.StderrPipe()
	if err != nil {
		return fmt.Errorf("open Codex stderr: %w", err)
	}

	if err := codexExec.Start(); err != nil {
		return fmt.Errorf("start Codex CLI: %w", err)
	}

	var diagnostics bytes.Buffer
	stderrDone := make(chan error, 1)
	go func() {
		// Cap stderr capture to prevent unbounded memory
		limited := io.LimitReader(stderr, maxStderr)
		_, copyErr := io.Copy(&diagnostics, limited)
		stderrDone <- copyErr
	}()

	send(ctx, events, agent.Event{Type: agent.EventStatus, Message: "Codex CLI started"})

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), maxOutputLine)

	for scanner.Scan() {
		line := scanner.Text()
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			if !send(ctx, events, agent.Event{Type: agent.EventText, Message: trimmed + "\n"}) {
				return ctx.Err()
			}
		}
	}

	scanErr := scanner.Err()
	stderrErr := <-stderrDone
	waitErr := codexExec.Wait()
	diagnosticText := strings.TrimSpace(diagnostics.String())

	if ctx.Err() != nil {
		return ctx.Err()
	}
	if scanErr != nil {
		return fmt.Errorf("read Codex stream: %w", scanErr)
	}
	if stderrErr != nil {
		return fmt.Errorf("read Codex diagnostics: %w", stderrErr)
	}
	if waitErr != nil {
		if diagnosticText == "" {
			diagnosticText = "no diagnostics"
		}
		return fmt.Errorf("Codex CLI failed: %w: %s", waitErr, diagnosticText)
	}

	return nil
}

func send(ctx context.Context, events chan<- agent.Event, event agent.Event) bool {
	select {
	case events <- event:
		return true
	case <-ctx.Done():
		return false
	}
}
