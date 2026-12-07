# Architecture sketch

## Runtime

```
Browser (web/ PWA)  --HTTP JSON-->  Go service (package main)
                                      |-- embed.FS web/
                                      |-- SQLite app state (ANALYZER_STATE_DIR)
                                      |-- DB drivers (inspect / reports / transfer)
                                      +-- optional Ollama / hosted auth
```

## Request flow (happy path)

1. **Connect & inspect** → connector builds a **catalog snapshot** (schema tree).
2. UI stores `snapshot_id`; Explore / Reports / Chat / Runner read that snapshot.
3. **Reports / Ask (data mode)** → validated read-only plan → query → evidence rows + optional chart.
4. **Schema chat** → bounded schema context → model answer + `used_objects`.
5. Long jobs (Excel export, transfers) → background workers + `/jobs/...`.

## Code layout (current → target)

| Area | Today | Intended packages |
|------|--------|-------------------|
| HTTP entry + types | `main.go`, `http_routes.go` | `cmd/analyzer`, `internal/httpapi` |
| Connectors / catalogs | `connectors.go`, `*_catalog.go` | `internal/catalog` |
| Reports / runner | `reports.go`, `runner.go` | `internal/reports` |
| AI / ask / governance | `ai.go`, `ask.go`, … | `internal/ai` |
| Hosted auth | `hosted_*.go`, `startup_mode.go` | `internal/auth` |
| Persistence | `state.go`, `workspace.go` | `internal/state` |
| Static UI | `web/*.js` (globals) | ES modules under `web/modules/` (incremental) |

`startup_mode.go` enforces `ANALYZER_LOCAL_ONLY=1`. Full package splits stay same-module until callers are updated.

## UI maturity labels

Connector cards show **Supported**, **SQL preset**, **Metadata**, or **Preview** based on engine id / `mode` from `/connectors`.
