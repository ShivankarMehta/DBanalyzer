# Database Analyzer submission

Database Analyzer helps teams explore unfamiliar databases and answer questions with AI. Data answers include the query results used to produce them. The public demo uses synthetic store data.

## Run the Windows release

1. Extract the Windows x64 release ZIP.
2. Run **Database-Analyzer.exe** and leave its console open.
3. Open [Database Analyzer](http://127.0.0.1:8765). The built-in SQLite store example works without a database server or AI key.

If port 8765 is already in use, open PowerShell in the extracted directory, set `$env:PORT = '8780'`, run `.\Database-Analyzer.exe`, and open `http://127.0.0.1:8780`.

## Reviewer walkthrough

1. In **Home → Try the store demo**, choose **Run the demo**. This runs a live read-only query for “Which customers placed the most orders?”
2. Compare the answer with the result table and click a customer bar to see the orders behind it.
3. In the Windows release, with Ollama running, choose **Ask local AI** to see its answer and the result rows it used. Set up the model through the first-visit prompt or **AI Settings**.
4. As an optional demo, open **Document Analyzer** to index a text-based PDF in pgvector and ask a question with page evidence. This requires a pgvector destination and an installed Ollama embedding model.

## Evidence

- The Go test suite covers reports, schema relationships, health alerts, exports, and quality checks.
- The SQLite scale benchmark verified 1,000,000 rows and 252 schema objects. It completed 10 reports with five concurrent workers and exported 10,000 rows. Detailed measurements are included in the evidence ZIP.
- A packaged-executable smoke test verifies that the release serves the UI, embedded logo, connector list, the built-in SQLite schema, and a read-only report.
- See [README.md](README.md) for source setup and connector requirements.
