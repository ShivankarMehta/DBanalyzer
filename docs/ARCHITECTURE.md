# Architecture

Database Analyzer is one process: a browser client, a Go service, and optional local or hosted model and identity providers. The layout is a modular monolith. [ADR-0001](adr/0001-go-project-layout.md) places the process entry in `cmd`. [ADR-0003](adr/0003-domain-model.md) places the inner model in `internal/domain`.

## Runtime

```
Browser (web/)
    |  HTTP JSON, embedded by web/embed.go
    v
cmd/database-analyzer          process entry (main calls analyzer.Run)
    |
    v
internal/analyzer              service: HTTP, drivers, SQLite, appState
    |-- internal/domain         catalog, report plan, engine policy
    |-- SQLite app state (ANALYZER_STATE_DIR)
    |-- database drivers (inspect, reports, transfer)
    +-- optional Ollama / hosted auth
```

`Run` selects one mode from the arguments: MCP stdio, the developer CLI, the scale-demo CLI, or the HTTP service.

## Request flow

1. **Connect and inspect.** A connector builds a catalog snapshot (the schema tree).
2. The UI stores `snapshot_id`. Explore, Reports, Chat, and Runner read that snapshot.
3. **Reports and Ask (data mode).** A validated read-only plan runs and returns evidence rows and an optional chart.
4. **Schema chat.** A bounded schema context goes to the model and comes back with `used_objects`.
5. Long jobs (Excel export, transfers) run on background workers and are read through `/jobs/...`.

## Where code goes

| Path | Owns |
|------|------|
| `cmd/database-analyzer` | Process entry only. Calls `analyzer.Run`. |
| `internal/domain` | Catalog snapshot, report plan, and engine capability. No HTTP, SQL driver, or app state. |
| `internal/analyzer` | Service behavior. Imports `domain`. See `doc.go` for filename groups. |
| `web/` | Browser client. `web/embed.go` embeds it. Do not add feature logic here. |
| `docs/adr/` | Layout and boundary decisions. |
| `scripts/` | Local and end-to-end runners. |

`startup_mode.go` enforces `ANALYZER_LOCAL_ONLY=1`.

## Dependency direction

`cmd` imports `internal/analyzer`. `internal/analyzer` imports `internal/domain` and `web`. `internal/domain` imports the standard library only. `web` imports nothing in this module. Nothing imports `internal/analyzer` except `cmd`.

`appState` methods stay in `internal/analyzer`. A later package may be imported by the service when its types do not need those methods. It must not import `internal/analyzer`.

## Adding a feature

1. Put the behavior in the existing filename group inside `internal/analyzer`, as methods or helpers next to the code that already owns that workflow.
2. Reach other workflows through the functions they already expose. Do not read another workflow's tables from a new helper.
3. Keep credentials, prompts, and customer rows out of fixtures, logs, and docs.
4. Catalog, report-plan, and engine-policy rules go in `internal/domain`. Other code with no `appState` receiver and no HTTP types may be a new package under `internal/` that `analyzer` imports. Record that boundary in `docs/adr/`.
5. Check `go test ./...` and `go vet ./...`. On Windows, run `scripts/Test-LocalStack.ps1` and the same script with `-PublicDemo`.

## UI maturity labels

Connector cards show **Supported**, **SQL preset**, **Metadata**, or **Preview** based on engine id and `mode` from `/connectors`.
