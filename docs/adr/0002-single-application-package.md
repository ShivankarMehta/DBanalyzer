# ADR-0002: One application package until a real boundary exists

## Status

Superseded by [ADR-0003](0003-domain-model.md)

## Date

2026-12-11

## Decision Drivers

- Feature behavior is methods on `appState`. Go requires those methods to live in the package that declares the type.
- Empty packages under `internal/ai`, `internal/httpapi`, `internal/reports`, `internal/state`, and `internal/transfer` documented a target that the code did not follow.
- A clean-architecture split (entities, use cases, adapters) would rewrite the service in order to create folders. That is a behavior change risk, not a layout change.
- The dependency rule is still the direction for later extractions: inner code must not import HTTP, drivers, or the browser.

## Considered Options

1. Keep one application package, named by domain in the filenames, and delete the empty target packages.
2. Create the target packages now and move files, exporting `appState` so other packages can add behavior.
3. Rewrite features into use-case types with ports before any further product work.

## Decision Outcome

**Chosen option**: "Option 1", because a package boundary that cannot own its methods is not a boundary. The filenames already name the domains. Folders come with the extraction, not before it.

Do not add methods on `appState` from another package. That cannot compile. A new internal package is allowed when its types and functions stand alone and `internal/analyzer` imports that package, not the reverse.

Extraction order, when a change actually needs the boundary:

1. Pure report planning and validation (`reportPlan`, fixture checks) if the moved code does not touch `appState`.
2. Catalog snapshot types (`catalog`, `object`, `connection`) behind a reader the HTTP and AI code already use.
3. Persistence (`state.go`, workspace records) behind an interface defined next to the callers that remain.
4. HTTP routing, after handlers translate requests into calls on that interface.

### Positive Consequences

- The tree matches the code that runs. There are no placeholder packages.
- Tests stay in package `analyzer` and can still reach unexported behavior.
- Later extractions have a written order and a dependency direction.

### Negative Consequences

- `internal/analyzer` remains a large package. Navigating it means using the filename groups in `doc.go`.
- Business rules are still tied to SQLite app state and `net/http`. They are not separately testable as a pure core yet.

## Pros and Cons of the Options

### Option 1

- Good, because it is honest and behavior-preserving.
- Bad, because the directory is still large.

### Option 2

- Good, because the folders would match the old architecture sketch.
- Bad, because other packages cannot declare `appState` methods, so the split would be a rewrite done under a layout label.

### Option 3

- Good, because the dependency rule would hold and the core could be tested without HTTP or SQLite.
- Bad, because it rewrites every feature path before there is a change that needs that isolation.

## Validation

`TestRepositoryLayout` keeps command code in `cmd/database-analyzer` and service code under `internal/`. Reviewers reject a new `internal/*` package that imports `internal/analyzer` or that only contains a package comment.
