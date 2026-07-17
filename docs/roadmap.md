# Technical roadmap

## v0.1: local MCP to Antigravity

- stdio MCP server and `ask_agent`;
- Antigravity CLI (`agy`) headless adapter;
- JSONL streaming through MCP progress notifications;
- bounded portable sessions in SQLite;
- workspace allowlist and read-only default;
- concurrency limit, timeout, tests, Docker image, and operator docs.

Exit criteria: a client can start `agentbridge server`, call Antigravity in an allowed workspace, receive incremental execution progress, and continue with the returned session ID.

## v0.2: multi-agent routing

- Claude Code and Codex CLI adapters;
- explicit adapter capability metadata;
- manual, weighted, and rule-based routing;
- per-adapter concurrency and health state;
- tools `run_agent`, `code_review`, `architecture_review`, and `research` implemented as typed task profiles over the same bridge service;
- session summarization and token budgets;
- MCP Streamable HTTP with authentication for controlled deployments.

Routing should begin with deterministic policy and observability. Model-based routing belongs behind the same interface only after task labels and outcome metrics exist.

## v0.3: Codex CLI adapter + adapter registry boundary

- OpenAI Codex CLI adapter (`codex`) with stdout line streaming;
- `codex exec` non-interactive execution mode;
- sandbox, approval_policy, and full_auto configuration flags;
- secure defaults: codex disabled by default, full_auto and permissive policies gated behind `security.allow_shell`;
- adapter registry layer (Descriptor / BuiltinFactory) for clean registration boundary;
- list_agents and routing dynamically enumerate all registered adapters without hardcoded names.

## v0.4: plugin and operations layer

- External adapter plugin protocol, preferably subprocess RPC rather than Go `plugin` for portability;
- web dashboard for sessions, health, queues, and policy;
- Prometheus metrics and OpenTelemetry traces;
- sandbox profiles using containers or platform isolation;
- configuration reload and graceful draining.

## v1.0: distributed enterprise runtime

- A2A protocol adapter;
- remote signed workers and placement policy;
- authentication, authorization, quotas, and multi-tenancy;
- encrypted storage and immutable audit events;
- marketplace metadata and compatibility certification;
- high-availability control plane with durable queues.
