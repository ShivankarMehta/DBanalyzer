# ADR-0003: Inner domain model

## Status

Accepted

## Date

2026-12-11

## Decision Drivers

- ADR-0002 kept every rule in `internal/analyzer` because most features are methods on `appState`.
- The catalog snapshot, report plan, and engine capability policy do not need HTTP, drivers, or SQLite.
- Those rules were easy to change in the wrong place: SQL text, hosted checks, and capability labels lived beside the policy they depend on.
- A full use-case split would move `appState` methods into packages that cannot declare them.

## Considered Options

1. Leave the model in `internal/analyzer`.
2. Move the snapshot, report plan, and engine policy into `internal/domain`, and alias those types in the service.
3. Split every feature file into entity, use case, and adapter packages now.

## Decision Outcome

**Chosen option**: "Option 2", because the dependency rule applies to the rules that can move without a second copy of `appState`.

`internal/domain` defines the types. `internal/analyzer` aliases them, so existing service code keeps its names and there is one struct, not two. Engine labels still come from the connector registry in the service. The policy table, filter parsing, identifier checks, and TLS default live in the domain.

`appState` methods stay in the service until a method can move with its type.

### Positive Consequences

- Engine policy, report filters, and the catalog shape can be tested without a database or HTTP server.
- `TestImportsPointInward` rejects an import from the domain back to the service, `net/http`, `database/sql`, or a third-party driver.

### Negative Consequences

- The service still mixes use cases with HTTP and drivers. Most behavior is still an `appState` method.
- Two spellings exist for each moved type: the exported domain name and the service alias.

## Pros and Cons of the Options

### Option 1

- Good, because nothing moves.
- Bad, because the policy table stays editable from every HTTP and driver file.

### Option 2

- Good, because the inner package has a small surface: a catalog, a report plan, and an engine policy.
- Bad, because aliases are an extra name to learn.

### Option 3

- Good, because every request would have its own use case type.
- Bad, because it rewrites the service to create packages, and Go cannot attach `appState` methods outside that type's package.

## Validation

`go test ./internal/domain` covers the policy, TLS default, engine id, and filter rule without infrastructure. `TestImportsPointInward` checks the import direction. `go test ./...` covers the service behavior that calls this model.
