# AgentBridge architecture

## Product boundary

AgentBridge is a control and translation layer, not another model runtime. Upstream protocols such as MCP and A2A should remain independent from downstream transports such as CLI, ACP, HTTP, or remote workers.

```text
MCP / future A2A / future API
             |
       protocol handlers
             |
       bridge service
      /      |       \
 sessions  workspace  agent manager
    |                   |
 SQLite          adapter interface
                         |
              Antigravity CLI (v0.1)
```

This separation prevents agent-specific flags, JSON formats, and authentication failures from leaking into the public MCP tool contract.

## v0.1 request lifecycle

1. The MCP SDK validates `ask_agent` arguments against the generated JSON Schema.
2. The bridge normalizes the agent name and canonicalizes the workspace with `EvalSymlinks`.
3. The session manager creates or validates a UUID session and loads bounded history.
4. The agent manager acquires a global concurrency slot.
5. The Antigravity adapter starts one `agy --print` process in the validated working directory.
6. Antigravity `stream-json` init, step, tool, and result events become adapter-independent events.
7. MCP sends events as progress notifications when the request has a progress token.
8. On success, the user/assistant exchange is committed atomically to SQLite.
9. MCP returns both text content and a structured result containing the session ID.

Failed agent turns are not appended to history. This makes retries explicit and prevents partial diagnostics from becoming model context.

## Adapter contract

An adapter owns:

- binary discovery and health checks;
- CLI arguments, environment, and working directory;
- native output parsing;
- cancellation and child-process termination;
- aggregation for non-streaming callers.

It emits only `status`, `text`, and `tool` events. The bridge does not interpret Antigravity-specific event fields.

## Concurrency and performance

The global buffered semaphore bounds child processes and memory use. Go goroutines read stdout and stderr concurrently so full pipe buffers cannot deadlock the child. Stderr is capped in memory while excess bytes are drained. JSONL scanner records are capped at 16 MiB.

On Unix, every CLI turn runs in its own process group and cancellation kills the whole group. Windows currently terminates the root process; Job Object containment is part of the sandbox hardening work.

SQLite uses WAL mode, a five-second busy timeout, and atomic two-message writes. History is bounded by message count and characters. These choices are sufficient for the v0.1 target of 100 active sessions because sessions are mostly idle metadata; the default maximum of 16 simultaneous CLI processes is intentionally lower and configurable.

Future remote workers should replace the in-process semaphore with per-adapter queues, admission control, and distributed leases. A process pool is not used in v0.1 because CLI agents are session-oriented and persistent idle processes have material memory and lifecycle cost.

## Protocol decisions

The v0.1 server uses stdio because it is the most widely supported local MCP transport and has the smallest authentication surface. stdout is exclusively MCP JSON-RPC; application and adapter diagnostics go to stderr.

MCP tool calls have a final response rather than an open response body. Incremental updates therefore use standard progress notifications associated with the caller's progress token. Antigravity 1.1.3 streams step and tool state, while assistant text is available in the final result. Clients that do not provide a token still receive the complete result.

## Session model

AgentBridge owns portable session history rather than depending on each CLI's resume format. This gives all adapters one contract and avoids coupling stable session IDs to vendor-specific session storage. v0.1 injects bounded prior exchanges into the next prompt. A later context service can add summarization, token accounting, encryption, and per-adapter native session optimization.

## v0.2 Multi-Agent Routing and Capabilities

v0.2 introduces capability-aware routing and multiple adapters:

- **Adapter Capabilities**: Every adapter implements `Capabilities() agent.Capabilities` to announce its features (e.g., CodeReview, ArchitectureReview, Research, Shell, Streaming, NativeSessions).
- **Deterministic Router**: The `router` package resolves routing requests dynamically using manual, auto, or weighted strategies based on configured weights and health states. Routing relies on deterministic constraints and stable sorting for tie-breakers rather than calling an LLM.
- **Claude Code Adapter**: Integrates Anthropic's Claude Code CLI inside the runtime, utilizing non-interactive `stream-json` output, private stdin execution, process group termination upon context cancellation, and concurrent stderr draining.

## Dependency choices

- Official `github.com/modelcontextprotocol/go-sdk` v1.3.1: stable release compatible with Go 1.23.
- Cobra: conventional command surface and future subcommands.
- zap: structured logging with explicit stderr output.
- pure-Go `modernc.org/sqlite`: cross-platform builds without CGO.
- YAML v3 with strict field checking: human-readable configuration without silent typos.
