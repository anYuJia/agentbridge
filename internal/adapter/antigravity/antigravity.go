package antigravity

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

type Adapter struct {
	binary          string
	model           string
	agentName       string
	mode            string
	sandbox         bool
	skipPermissions bool
	printTimeout    time.Duration
	environment     []string
}

func New(cfg config.AntigravityConfig) *Adapter {
	environment := make([]string, 0, len(cfg.Environment))
	for key, value := range cfg.Environment {
		environment = append(environment, key+"="+value)
	}
	return &Adapter{
		binary:          cfg.Binary,
		model:           cfg.Model,
		agentName:       cfg.Agent,
		mode:            cfg.Mode,
		sandbox:         cfg.Sandbox,
		skipPermissions: cfg.DangerouslySkipPermissions,
		printTimeout:    cfg.PrintTimeout,
		environment:     environment,
	}
}

func (a *Adapter) Name() string { return "agy" }
func (a *Adapter) Capabilities() agent.Capabilities {
	return agent.Capabilities{
		CodeReview:         true,
		ArchitectureReview: true,
		Research:           true,
		Shell:              true,
		Streaming:          true,
		NativeSessions:     false,
	}
}

func (a *Adapter) HealthCheck(ctx context.Context) error {
	if _, err := exec.LookPath(a.binary); err != nil {
		return fmt.Errorf("find Antigravity CLI %q: %w", a.binary, err)
	}
	healthCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	output, err := exec.CommandContext(healthCtx, a.binary, "--version").Output()
	if err != nil {
		return fmt.Errorf("run Antigravity CLI version check: %w", err)
	}
	if strings.TrimSpace(string(output)) == "" {
		return errors.New("Antigravity CLI version check returned empty output")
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
		return fmt.Errorf("Antigravity prompt exceeds %d-byte input limit", maxInput)
	}
	args := []string{
		"--output-format", "stream-json",
		"--print-timeout", a.printTimeout.String(),
		"--print",
		"--mode", a.mode,
	}
	if a.sandbox {
		args = append(args, "--sandbox")
	}
	if a.skipPermissions {
		args = append(args, "--dangerously-skip-permissions")
	}
	if a.model != "" {
		args = append(args, "--model", a.model)
	}
	if a.agentName != "" {
		args = append(args, "--agent", a.agentName)
	}
	cmd := exec.CommandContext(ctx, a.binary, args...)
	configureProcess(cmd)
	cmd.Dir = request.Workspace
	cmd.Env = append(os.Environ(), a.environment...)
	// A private reader keeps prompts out of argv and prevents access to MCP stdin.
	cmd.Stdin = strings.NewReader(request.Prompt)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("open Antigravity stdout: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("open Antigravity stderr: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start Antigravity CLI: %w", err)
	}

	var diagnostics cappedBuffer
	diagnostics.max = maxStderr
	stderrDone := make(chan error, 1)
	go func() {
		_, copyErr := io.Copy(&diagnostics, stderr)
		stderrDone <- copyErr
	}()

	send(ctx, events, agent.Event{Type: agent.EventStatus, Message: "Antigravity CLI started"})
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), maxOutputLine)
	var protocolErr error
	seenResult := false
	response := ""
	for scanner.Scan() {
		parsed, parseErr := parseEvent(scanner.Bytes())
		if parseErr != nil {
			if protocolErr == nil {
				protocolErr = parseErr
			}
			continue
		}
		if parsed.result {
			seenResult = true
			response = parsed.response
			if parsed.err != nil {
				protocolErr = parsed.err
			}
			continue
		}
		if parsed.message != "" && !send(ctx, events, agent.Event{Type: parsed.eventType, Message: parsed.message}) {
			return ctx.Err()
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
		return fmt.Errorf("read Antigravity stream: %w", scanErr)
	}
	if stderrErr != nil {
		return fmt.Errorf("read Antigravity diagnostics: %w", stderrErr)
	}
	if protocolErr != nil {
		return fmt.Errorf("Antigravity CLI failed: %w", protocolErr)
	}
	if waitErr != nil {
		if diagnosticText == "" {
			diagnosticText = "no diagnostics"
		}
		return fmt.Errorf("Antigravity CLI failed: %w: %s", waitErr, diagnosticText)
	}
	if !seenResult {
		return errors.New("Antigravity CLI stream ended without a result event")
	}
	if response == "" {
		if diagnosticText != "" {
			return fmt.Errorf("Antigravity CLI completed without a response: %s", diagnosticText)
		}
		return errors.New("Antigravity CLI completed without an assistant response")
	}
	if !send(ctx, events, agent.Event{Type: agent.EventText, Message: response}) {
		return ctx.Err()
	}
	return nil
}

type parsedEvent struct {
	eventType agent.EventType
	message   string
	response  string
	result    bool
	err       error
}

type streamEvent struct {
	Event string `json:"event"`
	Init  struct {
		PermissionMode string `json:"permission_mode"`
	} `json:"init"`
	StepUpdate struct {
		State    string `json:"state"`
		StepType string `json:"step_type"`
		ToolName string `json:"tool_name"`
	} `json:"step_update"`
	Result struct {
		Status   string `json:"status"`
		Response string `json:"response"`
		Error    string `json:"error"`
	} `json:"result"`
}

func parseEvent(line []byte) (parsedEvent, error) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return parsedEvent{}, nil
	}
	var value streamEvent
	if err := json.Unmarshal(line, &value); err != nil {
		return parsedEvent{}, fmt.Errorf("decode stream-json event: %w", err)
	}
	switch value.Event {
	case "init":
		message := "Antigravity session initialized"
		if value.Init.PermissionMode != "" {
			message += " (permission mode: " + value.Init.PermissionMode + ")"
		}
		return parsedEvent{eventType: agent.EventStatus, message: message}, nil
	case "step_update":
		step := value.StepUpdate
		if step.StepType == "user_input" {
			return parsedEvent{}, nil
		}
		if step.StepType == "tool" {
			message := "Antigravity tool " + step.ToolName
			if step.State != "" {
				message += ": " + strings.ToLower(step.State)
			}
			return parsedEvent{eventType: agent.EventTool, message: message}, nil
		}
		message := "Antigravity step " + step.StepType
		if step.State != "" {
			message += ": " + strings.ToLower(step.State)
		}
		return parsedEvent{eventType: agent.EventStatus, message: message}, nil
	case "result":
		parsed := parsedEvent{result: true, response: value.Result.Response}
		if !strings.EqualFold(value.Result.Status, "success") {
			message := value.Result.Error
			if message == "" {
				message = "result status " + value.Result.Status
			}
			parsed.err = errors.New(message)
		}
		return parsed, nil
	case "":
		return parsedEvent{}, errors.New("Antigravity event has no event type")
	default:
		return parsedEvent{eventType: agent.EventStatus, message: "Antigravity event: " + value.Event}, nil
	}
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
