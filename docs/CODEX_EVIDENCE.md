# Database Analyzer · Codex evidence pack

Database Analyzer connects database inspection, read-only querying, reporting, and evidence-backed AI in one workspace. The submission demo uses synthetic Store orders, Inventory, Subscriptions, and Product events datasets.

## Lifecycle

1. **Understand.** Database users need to distinguish a correct query from one that happens to execute. The demo centers on finding the right schema, resolving a business definition, and checking the returned evidence.
2. **Plan.** Use one inspected catalog and workspace for connection readiness, reports, and AI. Reuse read-only plans and keep deterministic synthetic paths available for judging.
3. **Build.** The representative flow starts with a revenue question, offers gross order value or settled payments, retains the original month, and opens the resulting query and chart. Related paths cover multi-hop joins, reconciliation, native query previews, and catalog Q&A.
4. **Test.** Run the local and public-mode suites below. Test runs exposes five SQL fixtures, eight conversation checks, seven enterprise checks, and five native-query checks. The connector tests include local protocol fixtures and simulated search responses.
5. **Review.** Review source binding, prompt budgets, read-only query execution, citation validation, and public-demo access. A synthetic fixture can show that a query result differs from its reference. Governed mode and hosted access add separate policy checks.
6. **Document.** The repository includes the README, demo-data notes, and architecture notes. Home links the features a judge can inspect.
7. **Ship.** Render deployed application commit `2df6de0`. The login and guest workspace returned HTTP 200 after deployment. The Go binary embeds the UI. Build with `go build -trimpath -o database-analyzer ./cmd/database-analyzer`, then run the executable and open the address it prints. [Live project](https://database-analyzer.onrender.com/login) · [Application commit](https://github.com/ShivankarMehta/DBanalyzer/commit/2df6de0046713562ca39663a3c106d8b1b499bae)
8. **Automate.** GitHub Actions runs vet, Go tests, and the build. The Windows job runs the local and public-demo HTTP acceptance suites.

## Capabilities and models

Codex assisted with repository inspection, code edits, browser checks, and automated tests. Database Analyzer can use a configured local Ollama model, with separate query and analysis roles. The app's built-in default model ID is `qwen2.5-coder:1.5b`, and the query role may prefer `qwen2.5-coder:7b` when installed and no query model is set. The fixed judge examples and acceptance suites run without a live model. AI provider integration tests use mocks where noted in the tests.

## Judge walkthrough

1. Sign in as a guest and open **Advanced AI integrations** on Home.
2. Inspect Store orders and open **NL analytics**. Choose **Clarify a revenue definition** and compare the two choices.
3. Try **Find a multi-table join** or **Reconcile March payments**. Review the declared join keys or the intermediate totals.
4. In **Test runs**, run the fixture suite and open a generated demo report. Select a chart category to inspect its contributing rows.

## Reproduce verification

```powershell
go test ./...
go vet ./...
pwsh -NoProfile -File ./scripts/Test-LocalStack.ps1
pwsh -NoProfile -File ./scripts/Test-LocalStack.ps1 -PublicDemo
```

The two PowerShell commands build the app, start it with disposable state, and close it after testing. Production email and OAuth, external database credentials, and live model responses require separate environment-specific checks. The public smoke suite can also target a deployed instance with `Test-EndToEnd.ps1 -BaseUrl <url> -PublicDemo`.

## Submission fields

- GitHub repository. Verify public access and confirm that the submitted revision includes the source, history, tests, and `AGENTS.md`.
- Codex evidence pack. Use the public link to this file once the verified revision is published.
- Live project URL or runnable release. Verify that the public demo or release matches the submitted revision.
- Workshop attendance date. Confirm the project was started during the challenge window and is eligible before submitting.
