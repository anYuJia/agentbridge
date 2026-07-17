package claude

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
	"strconv"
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
	binary                     string
	model                      string
	permissionMode             string
	dangerouslySkipPermissions bool
	maxBudgetUSD               float64
	environment                []string
}

func New(cfg config.ClaudeConfig) *Adapter {
	env := make([]string, 0, len(cfg.Environment))
	for k, v := range cfg.Environment {
		env = append(env, k+"="+v)
	}
	return &Adapter{
		binary:                     cfg.Binary,
		model:                      cfg.Model,
		permissionMode:             cfg.PermissionMode,
		dangerouslySkipPermissions: cfg.DangerouslySkipPermissions,
		maxBudgetUSD:               cfg.MaxBudgetUSD,
		environment:                env,
	}
}

func (a *Adapter) Name() string { return "claude" }

func (a *Adapter) Capabilities() agent.Capabilities {
	return agent.Capabilities{
		CodeReview:         true,
		ArchitectureReview: true,
		Research:           true,
		Shell:              true,
		Streaming:          true,
		NativeSessions:     true,
	}
}

func (a *Adapter) HealthCheck(ctx context.Context) error {
	if _, err := exec.LookPath(a.binary); err != nil {
		return fmt.Errorf("find Claude CLI %q: %w", a.binary, err)
	}
	healthCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	output, err := exec.CommandContext(healthCtx, a.binary, "--version").Output()
	if err != nil {
		return fmt.Errorf("run Claude CLI version check: %w", err)
	}
	if strings.TrimSpace(string(output)) == "" {
		return errors.New("Claude CLI version check returned empty output")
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
		return fmt.Errorf("Claude prompt exceeds %d-byte input limit", maxInput)
	}

	args := []string{
		"--print",
		"--output-format", "stream-json",
		"--include-partial-messages",
		"--verbose",
	}

	if a.permissionMode != "" {
		args = append(args, "--permission-mode", a.permissionMode)
	}
	if a.dangerouslySkipPermissions {
		args = append(args, "--dangerously-skip-permissions")
	}
	if a.model != "" {
		args = append(args, "--model", a.model)
	}
	if a.maxBudgetUSD > 0 {
		args = append(args, "--max-budget-usd", strconv.FormatFloat(a.maxBudgetUSD, 'f', -1, 64))
	}
	if request.SessionID != "" {
		args = append(args, "--session-id", request.SessionID)
	}

	cmd := exec.CommandContext(ctx, a.binary, args...)
	configureProcess(cmd)
	cmd.Dir = request.Workspace
	cmd.Env = append(os.Environ(), a.environment...)
	cmd.Stdin = strings.NewReader(request.Prompt)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("open Claude stdout: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("open Claude stderr: %w", err)
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start Claude CLI: %w", err)
	}

	var diagnostics cappedBuffer
	diagnostics.max = maxStderr
	stderrDone := make(chan error, 1)
	go func() {
		_, copyErr := io.Copy(&diagnostics, stderr)
		stderrDone <- copyErr
	}()

	send(ctx, events, agent.Event{Type: agent.EventStatus, Message: "Claude CLI started"})

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), maxOutputLine)

	var protocolErr error
	var lastText string
	seenToolUses := make(map[string]bool)

	for scanner.Scan() {
		parsed, parseErr := parseEvent(scanner.Bytes(), &lastText, seenToolUses)
		if parseErr != nil {
			if protocolErr == nil {
				protocolErr = parseErr
			}
			continue
		}
		if parsed.err != nil {
			protocolErr = parsed.err
		}
		for _, ev := range parsed.events {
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
		return fmt.Errorf("read Claude stream: %w", scanErr)
	}
	if stderrErr != nil {
		return fmt.Errorf("read Claude diagnostics: %w", stderrErr)
	}
	if protocolErr != nil {
		return fmt.Errorf("Claude CLI failed: %w", protocolErr)
	}
	if waitErr != nil {
		if diagnosticText == "" {
			diagnosticText = "no diagnostics"
		}
		return fmt.Errorf("Claude CLI failed: %w: %s", waitErr, diagnosticText)
	}

	return nil
}

type parsedClaudeEvent struct {
	events []agent.Event
	err    error
}

type claudeStreamEvent struct {
	Type    string `json:"type"`
	Subtype string `json:"subtype"`
	Message *struct {
		Content []struct {
			Type  string          `json:"type"`
			Text  string          `json:"text"`
			Name  string          `json:"name"`
			Id    string          `json:"id"`
			Input json.RawMessage `json:"input"`
		} `json:"content"`
	} `json:"message"`
	ToolUse *struct {
		Name  string          `json:"name"`
		Input json.RawMessage `json:"input"`
		Id    string          `json:"id"`
	} `json:"tool_use"`
	ToolResult *struct {
		Name   string          `json:"name"`
		Output json.RawMessage `json:"output"`
		Id     string          `json:"id"`
	} `json:"tool_result"`
	Result *struct {
		Status string `json:"status"`
		Result string `json:"result"`
		Error  string `json:"error"`
	} `json:"result"`
}

func parseEvent(line []byte, lastText *string, seenToolUses map[string]bool) (parsedClaudeEvent, error) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return parsedClaudeEvent{}, nil
	}
	var value claudeStreamEvent
	if err := json.Unmarshal(line, &value); err != nil {
		return parsedClaudeEvent{}, fmt.Errorf("decode Claude stream-json event: %w", err)
	}

	var res parsedClaudeEvent

	switch value.Type {
	case "init":
		res.events = append(res.events, agent.Event{Type: agent.EventStatus, Message: "Claude session initialized"})
	case "assistant":
		if value.Message != nil {
			var fullTextBuilder strings.Builder
			for _, contentBlock := range value.Message.Content {
				if contentBlock.Type == "text" {
					fullTextBuilder.WriteString(contentBlock.Text)
				} else if contentBlock.Type == "tool_use" {
					id := contentBlock.Id
					if id == "" {
						id = contentBlock.Name
					}
					if !seenToolUses[id] {
						seenToolUses[id] = true
						msg := fmt.Sprintf("Claude tool use %s", contentBlock.Name)
						if len(contentBlock.Input) > 0 {
							msg += ": " + string(contentBlock.Input)
						}
						res.events = append(res.events, agent.Event{Type: agent.EventTool, Message: msg})
					}
				}
			}
			fullText := fullTextBuilder.String()
			if strings.HasPrefix(fullText, *lastText) {
				diff := fullText[len(*lastText):]
				if len(diff) > 0 {
					res.events = append(res.events, agent.Event{Type: agent.EventText, Message: diff})
				}
			} else {
				// Fallback if structure changes or resets
				res.events = append(res.events, agent.Event{Type: agent.EventText, Message: fullText})
			}
			*lastText = fullText
		}
	case "tool_use":
		if value.ToolUse != nil {
			id := value.ToolUse.Id
			if id == "" {
				id = value.ToolUse.Name
			}
			if !seenToolUses[id] {
				seenToolUses[id] = true
				msg := fmt.Sprintf("Claude tool use %s", value.ToolUse.Name)
				if len(value.ToolUse.Input) > 0 {
					msg += ": " + string(value.ToolUse.Input)
				}
				res.events = append(res.events, agent.Event{Type: agent.EventTool, Message: msg})
			}
		}
	case "tool_result":
		if value.ToolResult != nil {
			msg := fmt.Sprintf("Claude tool result %s", value.ToolResult.Name)
			if len(value.ToolResult.Output) > 0 {
				msg += ": " + string(value.ToolResult.Output)
			}
			res.events = append(res.events, agent.Event{Type: agent.EventTool, Message: msg})
		}
	case "result":
		if value.Result != nil {
			if value.Result.Status != "" && !strings.EqualFold(value.Result.Status, "success") {
				errMsg := value.Result.Error
				if errMsg == "" {
					errMsg = "result status " + value.Result.Status
				}
				res.err = errors.New(errMsg)
			}
		}
	}

	return res, nil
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
