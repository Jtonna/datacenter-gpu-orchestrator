# Contributing

Potluck is the internal name of Mixed Hardware AI Datacenter; the code, folders and commands use it. The Go module path is still `github.com/Jtonna/datacenter-gpu-orchestrator`, the repository's old name.

## Build and test

```sh
go vet ./...
go test ./...
```

The tests use a fake `llama-server` and fake agents, so they need no GPU.

## Try the web UI without a cluster

```sh
go run ./cmd/devcluster --listen 127.0.0.1:8790 --scenario demo
```

It runs the real scheduler against simulated machines. The UI is at `http://127.0.0.1:8790/ui/`.

## Sending a change

- Open a pull request against `main`. Keep it to one change, with tests for new behaviour.
- `go vet ./...` and `go test ./...` must pass.
- Keep the code generic: no machine names, addresses or details of one deployment. `go run ./internal/genericguard/cmd/genericguard` checks the staged files.
- A change that reaches a live scheduler goes through the release gates in [docs/release-gates.md](docs/release-gates.md).
