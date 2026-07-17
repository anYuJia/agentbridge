# Security model

## v0.1 guarantees

- Workspace paths are canonicalized and must be existing directories.
- Symlink traversal cannot escape an allowed root during initial validation.
- A session is permanently bound to one agent and one canonical workspace.
- Antigravity `accept-edits` mode is rejected when `allow_shell` is false.
- The secure default runs `agy` with `--mode plan --sandbox`.
- The child receives prompt data through a private reader and never inherits MCP JSON-RPC stdin.
- Agent processes inherit cancellation and have a hard timeout.
- stdout is reserved for MCP; diagnostics cannot corrupt the protocol stream.
- Configuration rejects unknown keys.

## Explicit non-guarantees

Workspace validation controls the process working directory. It does not prevent a compromised or instructed CLI process from reading absolute paths, following links created after validation, accessing the network, or invoking system calls. Antigravity modes and its terminal sandbox are application controls, not a complete OS security boundary.

For untrusted callers or repositories, run AgentBridge in a container or OS sandbox with:

- a read-only root filesystem;
- only approved project mounts;
- a dedicated writable data volume;
- a non-root user;
- restricted network egress;
- CPU, memory, process, and execution-time limits;
- isolated credentials per tenant.

Antigravity print mode cannot ask for permission interactively. Add only command-specific rules under `permissions.allow` in `~/.gemini/antigravity-cli/settings.json` where possible. AgentBridge can pass `--dangerously-skip-permissions` when explicitly configured, but only when `security.allow_shell` and the Antigravity sandbox are both enabled.

## Secrets

Adapter environment values may reference environment variables, but secrets should be injected by the deployment platform rather than committed to YAML. Session content can contain source code and model output; protect the SQLite database with filesystem permissions and encrypted storage. v0.1 does not implement application-level encryption.

## Enterprise path

Authentication, tenant identity, policy evaluation, audit logs, encrypted session storage, sandbox profiles, and remote worker attestation are required before exposing AgentBridge as a shared network service.
