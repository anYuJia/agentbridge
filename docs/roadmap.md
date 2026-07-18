# Technical roadmap

## v0.1: local MCP to Antigravity

- stdio MCP server and `ask_agent`;
- Antigravity CLI (`agy`) headless adapter;
- JSONL streaming through MCP progress notifications;
- bounded portable sessions in SQLite;
- workspace allowlist and read-only default;
- concurrency limit, timeout, tests, Docker image, and operator docs.

Exit criteria: a client can start `agentbridge server`, call Antigravity in an allowed workspace, receive incremental execution progress, and continue with the returned session ID.

## v0.2: multi-agent foundation

- Claude Code adapter;
- explicit adapter capability metadata;
- manual, weighted, and rule-based routing;
- per-adapter concurrency and health state;
- list_agents built from adapter registry metadata;
- portable AgentBridge session preservation.

Routing should begin with deterministic policy and observability. Model-based routing belongs behind the same interface only after task labels and outcome metrics exist.

## v0.3: Codex CLI adapter + adapter registry boundary

- OpenAI Codex CLI adapter (`codex`) with stdout line streaming;
- `codex exec` non-interactive execution mode;
- sandbox, approval_policy, and full_auto configuration flags;
- secure defaults: codex disabled by default, full_auto and permissive policies gated behind `security.allow_shell`;
- adapter registry layer (Descriptor / BuiltinFactory) for clean registration boundary;
- list_agents and routing dynamically enumerate all registered adapters without hardcoded names.

## v0.4: operations foundation

- Optional HTTP operations server (health / readiness / Prometheus metrics);
- graceful shutdown with bridge draining;
- SIGHUP routing reload for low-risk fields;
- Prometheus metrics with bounded labels;
- storage readiness check in readiness probe;
- disabled by default; does not affect MCP stdio server.

## v0.5: local dashboard

- Read-only web dashboard served by the operations HTTP server;
- macOS-inspired console for readiness, adapter health, session volume, and Prometheus summaries;
- no separate frontend build chain; dashboard is embedded into the Go binary;
- dashboard remains disabled unless `operations.enabled` is true.

## v0.6: plugin and deployment layer

- External adapter plugin protocol (subprocess RPC for portability)
- Editable dashboard controls for sessions, queues, and policy
- OpenTelemetry traces
- Sandbox profiles using containers or platform isolation
- Full configuration reload

## v1.0: distributed enterprise runtime

- A2A protocol adapter;
- remote signed workers and placement policy;
- authentication, authorization, quotas, and multi-tenancy;
- encrypted storage and immutable audit events;
- marketplace metadata and compatibility certification;
- high-availability control plane with durable queues.
