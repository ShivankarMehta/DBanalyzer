# ADR-0001: Go project layout

## Status

Accepted

## Date

2026-12-11

## Decision Drivers

- The module root held the binary, about 160 Go files, docs, scripts, and the browser client.
- A new reader could not tell the process entry from feature code.
- `//go:embed` can only see files inside the embedding package's directory, and the browser files are a published tree (`web/shared.html` and its siblings).
- The service is one deployable process (HTTP, MCP stdio, developer CLI, scale-demo CLI).

## Considered Options

1. Leave every Go file in the module root.
2. Standard Go layout: `cmd/database-analyzer` for the process, `internal/analyzer` for the service, `web/` for the browser client.
3. Move `web/` under `internal/` so the old `//go:embed web` directive can stay beside `boot.go`.

## Decision Outcome

**Chosen option**: "Option 2", because the module root should show how to build and run the product, and the browser tree stays where the README tells people to publish it.

`cmd/database-analyzer` calls `analyzer.Run` and owns no feature behavior. `web/embed.go` embeds the client. `internal/analyzer` serves that filesystem directly.

### Positive Consequences

- `go run ./cmd/database-analyzer` and `go build -o database-analyzer ./cmd/database-analyzer` are the only process entry.
- Browser URLs do not change. `fs.Sub(assets, "web")` and `web.FS` expose the same relative paths.
- `TestRepositoryLayout` rejects Go files that land back on the module root.

### Negative Consequences

- Build and run commands in docs, CI, Render, and the PowerShell scripts use the `cmd` path.
- A new static file type must be added to the embed patterns. `TestEmbeddedUIMatchesDisk` catches a miss.

## Pros and Cons of the Options

### Option 1

- Good, because nothing moves.
- Bad, because the root keeps mixing the binary, domain code, and the client.

### Option 2

- Good, because it matches the usual Go command layout without moving published assets.
- Bad, because embed patterns are explicit instead of "everything under web/".

### Option 3

- Good, because the embed directive stays a single directory.
- Bad, because the share-page files leave the path the product docs already use.

## Validation

`TestRepositoryLayout` and `TestEmbeddedUIMatchesDisk` in `internal/analyzer`. CI runs `go test ./...` and builds `./cmd/database-analyzer`.
