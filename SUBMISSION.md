# Database Analyzer submission

Database Analyzer is a local, read-only workspace for inspecting database schemas, reviewing queries, building reports, and checking source health and data quality.

## Run the Windows release

1. Extract the Windows x64 release ZIP.
2. Run **Database-Analyzer.exe** and leave its console open.
3. Open [Database Analyzer](http://127.0.0.1:8765). The built-in SQLite store example works without a database server or AI key.

If port 8765 is already in use, open PowerShell in the extracted directory, set `$env:PORT = '8780'`, run `.\Database-Analyzer.exe`, and open `http://127.0.0.1:8780`.

## Reviewer walkthrough

1. In **Connection**, inspect **SQLite demo · Store orders**.
2. In **Schema**, expand **orders**, select **View details**, and open **Show relationships**.
3. In **Reports**, select an example, inspect its generated command and estimated plan, and run the reviewed report. Try filtering the result or downloading CSV, JSON, or Excel.
4. In **Data Quality**, select a table and field, choose a rule, and run the check.
5. In **Chat**, try a schema count question for a local catalog answer. AI drafting and generated explanations require a configured model provider.

## Evidence

- The Go test suite covers reports, schema relationships, health alerts, exports, and quality checks.
- The SQLite scale benchmark verified 1,000,000 rows and 252 schema objects. It completed 10 reports with five concurrent workers and exported 10,000 rows. Detailed measurements are included in the evidence ZIP.
- A packaged-executable smoke test verifies that the release serves the UI, embedded logo, connector list, the built-in SQLite schema, and a read-only report.
- See [README.md](README.md) for source setup and connector requirements.
