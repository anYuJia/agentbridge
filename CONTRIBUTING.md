# Contributing

Keep changes scoped to one ownership layer: protocol, bridge, adapter, session/storage, workspace policy, or operations. New adapters must include parser tests using a fake executable and must document their permission model.

Before submitting a change, run:

```bash
gofmt -w cmd internal
go vet ./...
go test -race ./...
```

Public types and behavior changes require documentation. Never log prompts, model output, credentials, or raw adapter environments by default.
