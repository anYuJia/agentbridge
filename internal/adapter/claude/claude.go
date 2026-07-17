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
		NativeSessions:     false, // v0.2 uses portable session history injection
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
		"--no-session-persistence",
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
	Type       string `json:"type"`
	Subtype    string `json:"subtype"`
	IsError    bool   `json:"is_error"`
	Result     string `json:"result"`
	Message    *struct {
		ID      string `json:"id"`
		Content []struct {
			Type      string          `json:"type"`
			Text      string          `json:"text,omitempty"`
			Name      string          `json:"name,omitempty"`
			ID        string          `json:"id,omitempty"`
			Input     json.RawMessage `json:"input,omitempty"`
			// tool_result real fields (Anthropic API)
			ToolUseID string          `json:"tool_use_id,omitempty"`
			Content   json.RawMessage `json:"content,omitempty"`
			IsError   bool            `json:"is_error,omitempty"`
		} `json:"content"`
	} `json:"message"`
	Event *struct {
		Type  string `json:"type"`
		Index int    `json:"index"`
		Delta *struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"delta"`
		ContentBlock *struct {
			Type   string          `json:"type"`
			Name   string          `json:"name"`
			ID     string          `json:"id"`
			Input  json.RawMessage `json:"input"`
			Output json.RawMessage `json:"output"`
		} `json:"content_block"`
	} `json:"event"`
	ToolUse *struct {
		Name  string          `json:"name"`
		Input json.RawMessage `json:"input"`
		ID    string          `json:"id"`
	} `json:"tool_use"`
	ToolResult *struct {
		Name    string          `json:"name"`
		Output  json.RawMessage `json:"output"`
		ID      string          `json:"id"`
		Content string          `json:"content"`
		IsError bool            `json:"is_error"`
	} `json:"tool_result"`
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

	// 1. system/subtype=init
	if value.Type == "system" && value.Subtype == "init" {
		res.events = append(res.events, agent.Event{Type: agent.EventStatus, Message: "Claude session initialized"})
	}

	// 2. stream_event with content_block_delta
	if value.Type == "stream_event" && value.Event != nil {
		ev := value.Event
		if ev.Type == "content_block_delta" && ev.Delta != nil {
			if ev.Delta.Type == "text_delta" && ev.Delta.Text != "" {
				res.events = append(res.events, agent.Event{Type: agent.EventText, Message: ev.Delta.Text})
				*lastText += ev.Delta.Text
			}
		} else if ev.Type == "content_block_start" && ev.ContentBlock != nil {
			cb := ev.ContentBlock
			if cb.Type == "tool_use" {
				id := cb.ID
				if id == "" {
					id = cb.Name
				}
				if !seenToolUses[id] {
					seenToolUses[id] = true
					msg := "Claude tool use " + cb.Name
					if len(cb.Input) > 0 {
						msg += ": " + string(cb.Input)
					}
					res.events = append(res.events, agent.Event{Type: agent.EventTool, Message: msg})
				}
			}
		}
	}

	// 3. assistant message (final or intermediate) with deduplication
	if value.Type == "assistant" && value.Message != nil {
		var fullTextBuilder strings.Builder
		for _, block := range value.Message.Content {
			if block.Type == "text" {
				fullTextBuilder.WriteString(block.Text)
			} else if block.Type == "tool_use" {
				id := block.ID
				if id == "" {
					id = block.Name
				}
				if !seenToolUses[id] {
					seenToolUses[id] = true
					msg := "Claude tool use " + block.Name
					if len(block.Input) > 0 {
						msg += ": " + string(block.Input)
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
			res.events = append(res.events, agent.Event{Type: agent.EventText, Message: fullText})
		}
		*lastText = fullText
	}

	// 4. tool_use top-level
	if value.Type == "tool_use" && value.ToolUse != nil {
		tu := value.ToolUse
		id := tu.ID
		if id == "" {
			id = tu.Name
		}
		if !seenToolUses[id] {
			seenToolUses[id] = true
			msg := "Claude tool use " + tu.Name
			if len(tu.Input) > 0 {
				msg += ": " + string(tu.Input)
			}
			res.events = append(res.events, agent.Event{Type: agent.EventTool, Message: msg})
		}
	}

	// 5. tool_result top-level (legacy format — still supported for compatibility)
	if value.Type == "tool_result" && value.ToolResult != nil {
		tr := value.ToolResult
		summary := "Claude tool result " + tr.ID
		if tr.Name != "" {
			summary += " (" + tr.Name + ")"
		}
		if tr.Content != "" {
			summary += ": " + tr.Content
		} else if len(tr.Output) > 0 {
			summary += ": " + string(tr.Output)
		}
		res.events = append(res.events, agent.Event{Type: agent.EventTool, Message: summary})
	}

	// 6. nested tool_result inside user messages (real Anthropic API shape)
	if value.Type == "user" && value.Message != nil {
		for _, block := range value.Message.Content {
			if block.Type == "tool_result" {
				summary := "Claude tool result " + block.ToolUseID
				if block.IsError {
					summary += " (error)"
				}
				if block.Content != nil {
					var contentStr string
					if err := json.Unmarshal(block.Content, &contentStr); err == nil {
						contentStr = strings.TrimSpace(contentStr)
						if contentStr != "" {
							summary += ": " + contentStr
						} else {
							summary += ": ok"
						}
					} else {
						summary += ": " + string(block.Content)
					}
				} else {
					summary += ": ok"
				}
				res.events = append(res.events, agent.Event{Type: agent.EventTool, Message: summary})
			}
		}
	}

	// 7. top-level result parsing
	if value.Type == "result" {
		if value.IsError {
			errMsg := value.Result
			if errMsg == "" {
				errMsg = "result status " + value.Subtype
			}
			res.err = errors.New(errMsg)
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
