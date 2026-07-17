package codex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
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
//
// Headless mode uses:
//
//	codex exec --json [--sandbox <mode>] [--ask-for-approval <policy>] [--model <m>] [--full-auto] <prompt>
//
// Streaming: Codex CLI emits newline-delimited JSON events when --json is set.
// The adapter maps known event types to AgentBridge stream events and safely
// ignores unknown event types. If a line is not valid JSON, a protocol error
// is returned (not silently swallowed).
//
// NativeSessions: false — Codex CLI session reuse is not integrated; AgentBridge
// portable SQLite sessions continue to provide multi-turn context.
type Adapter struct {
	binary         string
	model          string
	sandboxMode    string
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
	sandboxMode := cfg.SandboxMode
	if sandboxMode == "" {
		sandboxMode = "read-only"
	}
	return &Adapter{
		binary:         cfg.Binary,
		model:          cfg.Model,
		sandboxMode:    sandboxMode,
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
	// Shell is only advertised when the sandbox allows broader access or
	// full_auto / never-approval are configured.
	if a.fullAuto || a.sandboxMode == "danger-full-access" || a.approvalPolicy == "never" {
		caps.Shell = true
	}
	return caps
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

	// Official headless form (Codex CLI docs / help):
	//   codex exec --json [--sandbox <mode>] [--ask-for-approval <policy>] <prompt>
	// Prompt is positional; --json enables newline-delimited JSON event stream.
	args := []string{"exec", "--json"}

	if a.sandboxMode != "" {
		// --sandbox <mode> (NOT a boolean flag). Valid modes:
		// read-only | workspace-write | danger-full-access
		args = append(args, "--sandbox", a.sandboxMode)
	}
	if a.approvalPolicy != "" {
		// Config field approval_policy maps to official --ask-for-approval / -a.
		// Valid values: untrusted | on-request | never
		args = append(args, "--ask-for-approval", a.approvalPolicy)
	}
	if a.model != "" {
		args = append(args, "--model", a.model)
	}
	// --full-auto is a deprecated compatibility flag; prefer sandbox_mode.
	// Still passed when configured so existing operators are not broken.
	if a.fullAuto {
		args = append(args, "--full-auto")
	}
	// Prompt is the final positional argument.
	args = append(args, request.Prompt)

	cmd := exec.CommandContext(ctx, a.binary, args...)
	configureProcess(cmd)
	cmd.Dir = request.Workspace
	cmd.Env = append(os.Environ(), a.environment...)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("open Codex stdout: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("open Codex stderr: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start Codex CLI: %w", err)
	}

	var diagnostics cappedBuffer
	diagnostics.max = maxStderr
	stderrDone := make(chan error, 1)
	go func() {
		_, copyErr := io.Copy(&diagnostics, stderr)
		stderrDone <- copyErr
	}()

	send(ctx, events, agent.Event{Type: agent.EventStatus, Message: "Codex CLI started"})

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), maxOutputLine)

	var protocolErr error
	for scanner.Scan() {
		parsed, parseErr := parseJSONLEvent(scanner.Bytes())
		if parseErr != nil {
			if protocolErr == nil {
				protocolErr = parseErr
			}
			continue
		}
		for _, ev := range parsed {
			if !send(ctx, events, ev) {
				return ctx.Err()
			}
		}
	}

	scanErr := scanner.Err()
	stderrErr := <-stderrDone
	waitErr := cmd.Wait()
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
	if protocolErr != nil {
		return fmt.Errorf("Codex CLI protocol error: %w", protocolErr)
	}
	if waitErr != nil {
		if diagnosticText == "" {
			diagnosticText = "no diagnostics"
		}
		return fmt.Errorf("Codex CLI failed: %w: %s", waitErr, diagnosticText)
	}
	return nil
}

// codexJSONLEvent is a partial schema for Codex CLI --json newline-delimited events.
// Fields are optional; unknown types are ignored safely.
type codexJSONLEvent struct {
	Type    string `json:"type"`
	Subtype string `json:"subtype,omitempty"`
	// Common payload fields across event variants.
	Message string `json:"message,omitempty"`
	Text    string `json:"text,omitempty"`
	Content string `json:"content,omitempty"`
	// item/agent_message style (experimental-json variants)
	Item *struct {
		Type    string `json:"type,omitempty"`
		Text    string `json:"text,omitempty"`
		Content string `json:"content,omitempty"`
		Name    string `json:"name,omitempty"`
		Status  string `json:"status,omitempty"`
	} `json:"item,omitempty"`
	// tool / function call style
	Tool *struct {
		Name   string `json:"name,omitempty"`
		Status string `json:"status,omitempty"`
	} `json:"tool,omitempty"`
	// result / error
	Result  string `json:"result,omitempty"`
	Error   string `json:"error,omitempty"`
	IsError bool   `json:"is_error,omitempty"`
	// status progress
	Status string `json:"status,omitempty"`
}

// parseJSONLEvent maps one Codex --json line into zero or more AgentBridge events.
// Unknown event types produce no events (safe ignore). Invalid JSON is an error.
func parseJSONLEvent(line []byte) ([]agent.Event, error) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return nil, nil
	}
	var value codexJSONLEvent
	if err := json.Unmarshal(line, &value); err != nil {
		return nil, fmt.Errorf("decode Codex JSONL event: %w: %s", err, truncate(string(line), 200))
	}

	// Empty type with no useful fields: ignore.
	if value.Type == "" {
		return nil, nil
	}

	switch strings.ToLower(value.Type) {
	case "assistant", "agent_message", "message", "text", "response":
		text := firstNonEmpty(value.Text, value.Content, value.Message, value.Result)
		if value.Item != nil {
			text = firstNonEmpty(text, value.Item.Text, value.Item.Content)
		}
		if text == "" {
			return nil, nil
		}
		return []agent.Event{{Type: agent.EventText, Message: text}}, nil

	case "item", "item.completed", "item_completed":
		// experimental-json item envelopes
		if value.Item == nil {
			return nil, nil
		}
		itemType := strings.ToLower(value.Item.Type)
		switch itemType {
		case "agent_message", "message", "text", "assistant":
			text := firstNonEmpty(value.Item.Text, value.Item.Content)
			if text == "" {
				return nil, nil
			}
			return []agent.Event{{Type: agent.EventText, Message: text}}, nil
		case "tool", "function_call", "command_execution", "command":
			name := firstNonEmpty(value.Item.Name, "tool")
			msg := "Codex tool " + name
			if value.Item.Status != "" {
				msg += ": " + strings.ToLower(value.Item.Status)
			}
			return []agent.Event{{Type: agent.EventTool, Message: msg}}, nil
		default:
			// Unknown item type: surface as status for observability.
			msg := "Codex item " + firstNonEmpty(value.Item.Type, value.Type)
			if value.Item.Status != "" {
				msg += ": " + strings.ToLower(value.Item.Status)
			}
			return []agent.Event{{Type: agent.EventStatus, Message: msg}}, nil
		}

	case "tool", "tool_use", "tool_call", "function_call", "command", "command_execution":
		name := "tool"
		status := ""
		if value.Tool != nil {
			name = firstNonEmpty(value.Tool.Name, name)
			status = value.Tool.Status
		}
		name = firstNonEmpty(name, value.Message)
		msg := "Codex tool " + name
		if status != "" {
			msg += ": " + strings.ToLower(status)
		} else if value.Status != "" {
			msg += ": " + strings.ToLower(value.Status)
		}
		return []agent.Event{{Type: agent.EventTool, Message: msg}}, nil

	case "status", "progress", "step", "session", "init", "system", "thinking", "reasoning":
		msg := firstNonEmpty(value.Message, value.Text, value.Content, value.Status, value.Subtype)
		if msg == "" {
			msg = "Codex " + value.Type
		} else if !strings.HasPrefix(strings.ToLower(msg), "codex") {
			msg = "Codex " + msg
		}
		return []agent.Event{{Type: agent.EventStatus, Message: msg}}, nil

	case "error", "failed":
		msg := firstNonEmpty(value.Error, value.Message, value.Text, value.Result, "Codex error")
		return []agent.Event{{Type: agent.EventStatus, Message: "Codex error: " + msg}}, nil

	case "result", "done", "completed":
		// Final result: emit text if present, otherwise a status.
		text := firstNonEmpty(value.Text, value.Content, value.Message, value.Result)
		if text != "" {
			return []agent.Event{{Type: agent.EventText, Message: text}}, nil
		}
		return []agent.Event{{Type: agent.EventStatus, Message: "Codex completed"}}, nil

	default:
		// Unknown event type: safe ignore (no protocol error).
		return nil, nil
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

func send(ctx context.Context, events chan<- agent.Event, event agent.Event) bool {
	select {
	case events <- event:
		return true
	case <-ctx.Done():
		return false
	}
}

type cappedBuffer struct {
	buf bytes.Buffer
	max int
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	remaining := b.max - b.buf.Len()
	if remaining > 0 {
		if remaining > len(p) {
			remaining = len(p)
		}
		_, _ = b.buf.Write(p[:remaining])
	}
	return len(p), nil
}

func (b *cappedBuffer) String() string { return b.buf.String() }
