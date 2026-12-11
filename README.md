# Database Analyzer

A local browser app that reads a database catalog, builds a searchable schema tree, and gives developers a reusable schema context for AI tools.

## First run (5 minutes)

See [docs/FIRST_RUN.md](docs/FIRST_RUN.md). Short path:

```powershell
go run ./cmd/database-analyzer
```

Open [http://127.0.0.1:8765](http://127.0.0.1:8765), use the built-in store demo, ask one question, and expand **Answer trust** / **Data evidence** on the reply.

**Toolchain:** `go.mod` requires **Go 1.27.4+**. On an older install, set `GOTOOLCHAIN=auto` so the go command can download that toolchain. Architecture notes: [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md). Env template: [.env.example](.env.example). Set `ANALYZER_LOCAL_ONLY=1` to refuse hosted/OIDC/email/public-demo settings on a laptop.

## Start the app

### End-to-end checks

On Windows with PowerShell 7, run `./scripts/Test-LocalStack.ps1` to build a temporary Go service and exercise the HTTP workflows directly. Add `-LocalAI` to verify the guided demo with Ollama. The runner uses temporary state and loopback ports and prints the log directory. To target an existing disposable service, run `./scripts/Test-EndToEnd.ps1 -BaseUrl http://127.0.0.1:8765`. Add `-PublicDemo` to that command to check hosted demo restrictions.

To evaluate SQL and chart accuracy against known SQLite results, set `ANALYZER_ACCURACY_MODEL` to an installed Ollama model and run `go test -count=1 -run '^TestLiveReportAccuracy$' ./internal/analyzer`. To exercise PDF upload and retrieval through native MariaDB vectors, set `ANALYZER_TEST_MARIADB_PORT` to a disposable MariaDB 11.8 loopback fixture with database `fixture` and test credentials `fixture_writer` / `fixture-writer-only`. Install `nomic-embed-text` and `qwen2.5-coder:1.5b` in Ollama, then run `go test -count=1 -run '^TestLiveMariaDBDocumentHTTP$' ./internal/analyzer`.

### Render Free submission demo


Create a Render Blueprint from this repository to use `render.yaml`. The public demo opens without sign-in and provides schema browsing, sample rows, reports, and data quality checks. It uses a dedicated synthetic workspace and blocks shared workspace changes, saved jobs, and custom connections.

The demo creates a fresh workspace with synthetic sources. Render terminates HTTPS and supplies `RENDER_EXTERNAL_URL`. Workspace changes and export history can disappear when the free instance restarts or redeploys.

### Go service

Run from this folder with Go 1.27.4 or later. Go downloads the database drivers on the first build. Start it with `go run ./cmd/database-analyzer` and open `http://127.0.0.1:8765`. Set `PORT` before starting to use a different port.

### Hosted access

The Go service binds to localhost. For hosted access, create the workspaces locally first, then set `ANALYZER_ACCOUNTS_FILE` to an operator-owned JSON file and `ANALYZER_PUBLIC_ORIGIN` to the exact HTTPS origin, such as `https://db.example.com`. Configure the HTTPS reverse proxy to preserve the public Host and Authorization headers.

```json
{
  "analyst": {
    "type": "individual",
    "password_sha256": "<SHA-256 hex digest of the access token>",
    "workspaces": ["<existing workspace ID>"]
  },
  "team-member": {
    "type": "corporate",
    "organization": "Example Company",
    "password_sha256": "<SHA-256 hex digest of a different access token>",
    "workspaces": ["<existing team workspace ID>"]
  }
}
```

In **Account** in the header, users can view their account type and edit their display name. Corporate team members have separate accounts and can be assigned the same workspace. The operator manages account type, organization, and memberships in the accounts file. Existing accounts with no type are treated as individual accounts.

Generate a unique access token for each account from 32 cryptographically random bytes, encoded as 64 hexadecimal characters. Hash the token text itself and store only the digest in the accounts file. Users sign in through the browser with their username and the token. Keep the accounts file private and restart the service to apply membership changes. Protect the HTTPS endpoint with request limits at the reverse proxy.

Hosted mode permits built-in demos and operator-configured scale fixtures. Use read-only credentials and restrict deployment egress to the configured fixture destinations. Hosted SQL Runner is limited to demo reads. Connection creation, transfers, email, AI requests and provisioning, and workspace creation remain available in the localhost workflow.

#### Email registration and passwordless sign-in

Set `ANALYZER_PUBLIC_ORIGIN` to the private deployment's HTTPS origin and supply the server-side SMTP settings below. This adds **Create an account** and **Sign in with email** to the sign-in page. An email-only deployment can omit `ANALYZER_ACCOUNTS_FILE`. Proxy or load balancer logging should omit query strings for `/auth/verify`, which carries a short-lived credential.

- `ANALYZER_AUTH_SMTP_HOST` and `ANALYZER_AUTH_SMTP_FROM` set the mail server and verified sender address.
- `ANALYZER_AUTH_SMTP_USERNAME` and `ANALYZER_AUTH_SMTP_PASSWORD` set the SMTP credentials when the relay requires authentication.
- `ANALYZER_AUTH_SMTP_SECURITY` selects `starttls` (default) or `tls`. Use `ANALYZER_AUTH_SMTP_PORT` to override port 587 or 465, respectively.

A user registers as individual or corporate and confirms a single-use link within 15 minutes. Verification creates a private workspace. Corporate registration records the organization name and gives access to that new workspace. Membership in an existing corporate workspace stays under operator control. Registered users sign in again by requesting another link. Keep `ANALYZER_STATE_DIR` on persistent storage so accounts and workspace assignments survive restarts.

#### Google and corporate single sign-on

In private hosted mode, create a confidential web application at your identity provider and register `https://<your-public-host>/auth/callback` as its exact redirect URI. Set `ANALYZER_OIDC_CLIENT_ID` and `ANALYZER_OIDC_CLIENT_SECRET` on the Go service. The default provider is Google. To use another OpenID Connect provider on this callback, set `ANALYZER_OIDC_ISSUER` to its HTTPS issuer URL. [Google OpenID Connect setup](https://developers.google.com/identity/openid-connect/openid-connect)

To offer a separate corporate provider alongside Google, set `ANALYZER_CORPORATE_OIDC_ISSUER`, `ANALYZER_CORPORATE_OIDC_CLIENT_ID`, and `ANALYZER_CORPORATE_OIDC_CLIENT_SECRET`. Register `https://<your-public-host>/auth/corporate/callback` and set `corporate_oidc_subject` on the relevant accounts. Keep Google subjects in `oidc_subject`. Both provider flows use Authorization Code with PKCE and existing workspace membership.

**Local username and password.** In the standard loopback app, choose **Create an account** to create a personal workspace or **Sign in with a password** to return to it. The app stores a salted password digest and needs no email service for this local account. Hosted deployments use their configured identity or email services.

**Local Google login.** Set `PORT=8806`, `ANALYZER_LOCAL_GOOGLE_OAUTH=1`, `ANALYZER_ACCOUNTS_FILE`, and the Google client ID and secret above. Register `http://localhost:8806/auth/callback` and visit `http://localhost:8806/login`. Leave the public origin, local-only flag, corporate provider, and SMTP settings unset. This opt-in mode stays on loopback and uses the authenticated workspace controls.

**Render Google login.** Use a separate access-controlled web service if you want to keep the public hackathon demo. Set `ANALYZER_PUBLIC_ORIGIN` to its exact HTTPS origin, supply the Google client settings and accounts file, and leave the demo and local Google flags unset. Register that service’s `/auth/callback` in Google Cloud. Add each approved user's stable Google `sub` as `oidc_subject`, or use `google_email` for a verified Gmail address, in the private accounts file. Assign only the workspace IDs they can access. The verified Gmail option works for local Google login too.

For each approved individual or corporate account, set `oidc_subject` in the hosted accounts file to the user's immutable `sub` from the configured provider. Keep the account's workspace IDs and account type. The `password_sha256` field is optional for accounts that only use single sign-on. Review all subject mappings before switching providers. Users can sign out under **Account** in the header. Browser sessions last up to one hour and expire if the Go service restarts.

```powershell
go run ./cmd/database-analyzer
```

Open [Database Analyzer](http://127.0.0.1:8765). The built-in store demo loads automatically and includes tables, a view, a composite key, and foreign keys. To build a standalone Windows executable with the browser assets embedded, run `go build -o database-analyzer.exe ./cmd/database-analyzer`.

- **SQLite** uses an existing local file path. The connector opens it in read-only mode.
- **MySQL** uses a database account provisioned with read-only privileges. Enter its host, database, and credentials. The connector enables verified TLS by default and uses a read-only transaction for catalog queries.
- **PostgreSQL** uses a database, schema, and read-only account. Catalog inspection runs in a read-only transaction with verified TLS enabled by default. For a private certificate authority, configure the root certificate via `PGSSLROOTCERT`.
- **MongoDB** uses a connection URI for an account with the database's `read` role. Select the database to inspect collections, views, indexes, and validators. Enable **Infer fields** to inspect names and types in up to 20 documents per collection. The tree, chat, and export include schema metadata and exclude sampled values.

## Browse other database catalogs

### Document Analyzer

In the local app, open **Document Analyzer** to index a text-based PDF up to 64 MiB, 1,500 pages, or 5,000 text chunks. The first limit reached applies. Choose PostgreSQL with pgvector or MariaDB 11.7+ with native vectors. Use a dedicated account that can create and write the document table, install an Ollama embedding model such as `nomic-embed-text`, and select an Ollama chat model in **AI Settings**. MariaDB stores chunks and embeddings in the selected operational database, in a table per embedding dimension.

`POST /ask` handles three explicit modes under the same workspace API: `{"mode":"sql","report":{...}}` drafts validated SQL from a snapshot, `{"mode":"data","data":{...}}` answers from a read-only report, and `{"mode":"document","document":{...}}` answers from a previously indexed PDF. PDF upload still uses a multipart request.

Open **Explore tables → select a table → Semantic map** for descriptions derived from the current snapshot. It prefers database comments, then declared relationships and keys. Name-based descriptions are marked inferred. **Generate AI descriptions** sends schema metadata to the selected analysis model and saves separately labeled suggestions for that snapshot. SQL drafting can use those suggestions as context. Reinspection refreshes the map when the schema changes. Approved workspace glossary terms still define business metrics.

### AI models by task

### AI governance

- **Settings → AI Settings → AI audit trail** shows the latest 100 events for the signed-in account and workspace. The server records chat-model calls, AI-generated SQL shapes, AI query executions and their outcomes. Prompts, result rows and bound values are excluded. MongoDB commands are recorded as fingerprints.
- The chat-provider boundary masks common email, formatted phone, US Social Security, and card-like values. The Data Analysis evidence also masks columns whose labels indicate personal data. This is heuristic masking. Use restricted database roles and views for regulated data.
- Set `ANALYZER_DATA_POLICIES` to a JSON array of rules with `user`, `workspace`, `source_id`, `table`, `columns`, `row_field`, and `row_value`. Use the inspected snapshot’s source ID. The local default workspace uses empty user and workspace strings. Governed mode accepts only approved report tables and columns and adds the row rule as a bound equality predicate. It blocks raw browsing, raw SQL, transfers, joins and background data exports through the app. Use database-native privileges for other clients and for metadata visibility.
- SQL Runner keeps AI drafts read-only. Group updates and transfers require their existing previews and confirmations. Document indexing asks for approval before its known table creation and writes. Arbitrary DDL has no execution path in the app.
- Set `ANALYZER_LOCAL_AI=1` to keep chat on Ollama. For managed inference, also set `ANALYZER_OLLAMA_URL` to the private HTTPS origin of an Ollama-compatible chat service and optionally `ANALYZER_OLLAMA_TOKEN`. Configure network isolation and TLS outside the app. Embeddings continue to use the localhost Ollama endpoint.

**AI tools → Database Assistant → Product help** serves built-in help answers. Exact FAQ matches work immediately. The local app uses Ollama's `nomic-embed-text` model to match paraphrases and reuses the built-in answers without a generation call. A low-confidence or ambiguous result returns a help prompt. The hosted app serves exact matches. The cache contains the built-in FAQ embeddings and does not store submitted questions or database results.

**AI tools → Database Assistant → Manage assistant memory** stores up to 50 manually saved notes per account and workspace. The local guest uses the local workspace as its scope. Short-term notes expire after 24 hours and long-term notes after 30 days. Saving an edit renews the selected retention period. The **Use saved memory** checkbox includes up to four recent notes as reference in one local Ollama schema question.

**Agent checkpoints and shared handoffs** adds two memory levels. Private checkpoint runs store compact progress, the next action, and up to 12 figures with evidence references. Agents save each completed step explicitly through MCP and can resume from the latest step. Runs expire after seven days of inactivity and retain up to 20 recent steps. Submitted handoffs are separate copies. A human must verify them before another agent in the workspace can retrieve them. Handoffs expire after 30 days and can be revoked. Storage uses the app’s SQLite state.

Repeated reports on the built-in store demo can reuse results for 20 minutes when the validated plan and snapshot match. Reworded questions can reuse the same query result when they produce the same plan. Reports against connected databases execute fresh.

In **AI Settings**, set a default model and optionally choose separate models for **SQL and chart drafting** and **Analysis and explanations**. Each workspace stores its choices under its selected provider. Database Assistant uses the drafting model to build an analysis query and the analysis model to explain its bounded results. The default model handles schema chat and tasks without a model override.

For a local workspace using `qwen2.5-coder:1.5b` as the default with no drafting override, query drafting automatically prefers `qwen2.5-coder:7b` when Ollama has it installed. To install it, run `ollama pull qwen2.5-coder:7b`.

### Hybrid vector search

Inspect a PostgreSQL database with pgvector or a MariaDB 11.7+ connection. Open a base table with one primary-key column, a text column, and a native `VECTOR` column in **Explore tables**. In **Hybrid vector search**, optionally boost a keyword phrase or apply an exact relational filter. The database ranks up to 20 results by keyword match first and cosine distance second. The query can scan the matching rows, particularly when keyword ranking is enabled.

Use the same embedding model and vector dimensions for existing rows and search queries. Choose **Local Ollama** for a local model or **Configured database function** for database-side generation. For the latter, the operator sets `ANALYZER_POSTGRES_EMBED_FUNCTION` or `ANALYZER_MARIADB_EMBED_FUNCTION` to a trusted `schema.function` that accepts text and returns a native vector. The database account needs permission to execute the function in a read-only transaction.

**Fill empty embeddings** needs permission to update an existing vector column that allows nulls. It fills up to 24 null vector cells per confirmed batch and keeps the vectors beside their source records. To refresh an embedding after its text changes, clear that vector in your database and run another batch. Search-only credentials can query existing vectors.

**SQL Server, Oracle, MongoDB, and BigQuery** can also search existing embeddings. Inspect the connection, open a table or collection in **Explore tables**, and choose **Hybrid vector search**. Enter the field names and use the local Ollama model that produced the stored vectors.

- **SQL Server 2025** and **Oracle AI Database** use native cosine distance on a `VECTOR` column. Eligible rows can be scanned to rank keyword matches first.
- **MongoDB** uses an existing Vector Search index. An optional string filter must be configured as a filter field in that index. Keyword matches are ranked first within the 100 vector candidates returned by the index.
- **BigQuery** uses a dense `ARRAY<FLOAT64>` embedding column. The OAuth identity needs permission to run query jobs and read the dataset. Each search has a 1 GiB billing cap.

The tool stores extracted text and embeddings in your configured database. Keep the returned document ID and use the same destination and embedding model to ask questions later. Answers use up to four retrieved excerpts and show their page numbers. Run OCR on scanned PDFs before uploading. The public hosted demo has no document upload access.

- **Chroma** uses its v2 HTTP API. Enter the host, port, tenant, and database. For Chroma Cloud, use `api.trychroma.com`, port 443, verified HTTPS, and an API token. For a local server, use its actual port and protocol. Explore Tables lists up to 500 collections.
- **Turbopuffer** uses the project's regional HTTPS API host, a workspace project label, and an API key with list permission. Explore Tables lists up to 500 namespaces.

For a project that stores embeddings in PostgreSQL, select **pgvector (PostgreSQL)** in **Connections**. Enter the host, port, database, and schema with a read-only account. In **Explore tables**, choose **Show only vector objects** to find vector columns and HNSW or IVFFlat indexes. Database Analyzer discovers table names, declared vector dimensions, and index methods from the connected schema.

Open **Connections**, select an engine, and choose **Inspect database**. Use **Explore tables** to view the catalog. These connectors list up to 500 objects from the selected database, schema, project, or API. Their scope is read-only metadata inspection.

- **SQL Server, Oracle, and Redshift** use a read-only database account and a schema. For Oracle, enter the database service name and schema owner.
- **IBM Db2** uses an existing Windows ODBC data source configured with the IBM Db2 driver. **DuckDB** opens an existing local file with the official DuckDB CLI available on PATH.
- **DynamoDB** uses an AWS region and the local AWS credential chain or the selected AWS profile. It needs permission to list tables. **BigQuery** and **Firestore** use Google OAuth access tokens with permission to browse the selected dataset or database.
- **Cassandra** and **ScyllaDB** use CQL and a keyspace. **HBase** uses the Stargate REST gateway.
- **ClickHouse** uses its HTTP interface. **Snowflake** uses an account host, OAuth access token, warehouse, database, and schema.
- **Neo4j** uses the Query API v2 endpoint. **ArangoDB** uses its collections REST endpoint. **InfluxDB** uses its v2 buckets API and a token with bucket read access.
- **Pinecone** uses a project API key and a local project label. **Milvus** uses the v2 REST API with a database name and, where required, an API key or username and password token.

## Operations change center

Open **Operations → Change center** and choose a disposable developer environment. Paste migration SQL with its Git commit hash, or set `ANALYZER_MIGRATION_REPO` to a trusted checkout and load a relative SQL path at that immutable commit. The rehearsal supports simple indexes and nullable columns on the test tasks table. Destructive or unsupported statements are blocked. The active inspected schema can be included as a separate reference; rehearsal runs on a fresh SQLite copy of the selected test environment. Approval records the review decision and does not deploy SQL.

Review history includes the before-and-after schema, query plans, row counts, and p95 of repeated batch-average timings for the same workload. The capacity panel samples test row and backup payload sizes and shows available source health metrics. Its monthly model spend estimate uses recorded cloud call attempts multiplied by the operator-entered rate. Threshold alerts and timeline entries identify the configured on-call team inside the app.

For external routing, set `ANALYZER_OPS_ALERT_ROUTES` to a JSON object mapping exact team names to approved HTTPS webhook URLs and `ANALYZER_OPS_ALERT_SECRET` to at least 24 characters. The service queues scheduled health transitions, detected regressions, and threshold breaches assessed when loading the center. Delivery retries with backoff. Only the alert ID, event type, and team are sent. Verify the `X-Analyzer-Signature` HMAC-SHA256 and deduplicate by ID.

Test service accounts issue one-hour tokens for `GET /developer-service/rows` using `Authorization: Bearer <token>`. Each token reads one test environment. Tokens appear once, are stored as hashes, and immediately stop working after rotation or revocation. Credential history and the dependent application are visible in the change center.

### Developer workflows

Open **Databases → Developer workflows**. Describe a project tracker, support desk, or order workflow to review its template, API actions, and reproducible seed manifest. Create the environment to use its connected row editor. The app provisions scoped SQLite-backed test environments with three related groups and up to 200 rows. The masked import template keeps record IDs, group relationships, and status, and replaces titles and clears dates.

Test row changes feed a durable change log and a local mirror. The screen shows the checkpoint, backlog, lag, reconciliation differences, and recent events. To enable signed webhook delivery, set `ANALYZER_DEV_WEBHOOK_URL` to an operator-approved HTTPS endpoint and `ANALYZER_DEV_WEBHOOK_SECRET` to at least 24 characters. Verify the `X-Analyzer-Signature` HMAC-SHA256 against the raw request body. Deduplicate by event ID because delivery can retry. Events carry only event metadata and synthetic row IDs.

Review the due-date schema change and approve it on the test environment. Backups capture the environment data and schema version and restore to a separate environment. Environments and backups expire after seven days. Lineage checks use the active schema snapshot and show saved reports, dashboards, metrics, relevant transfer mappings, and explicitly registered applications and owners.

Download the JSON manifest from the draft and pass it to the same API from CI. For example, on PowerShell use `Get-Content -Raw database-environment.json | .\dbanalyzer.exe developer http://127.0.0.1:8806`. The CLI reads developer actions from standard input. On hosted HTTPS, set `ANALYZER_DEV_USER`, `ANALYZER_DEV_TOKEN` and optionally `ANALYZER_DEV_WORKSPACE` for an authorized account. The public demo does not provision environments.

## Transfer rows between MySQL databases

Open **Data Transfer** in your workspace. Enter both MySQL connections, load the tables, and map each source table to a destination table. Both tables must use InnoDB and have matching column definitions and primary keys. Add parent tables before child tables when foreign keys apply.

Choose **Full copy** or **Changed since**. Incremental copies require a non-null DATETIME or TIMESTAMP column per mapping and a UTC cutoff. Preview the schema match and up to five sample rows per table, then confirm the copy. Duplicate-key conflicts are skipped. The destination account needs permission to insert into the target tables.

The Go service records committed batch counts and errors in workspace history. A failed batch rolls back while previously committed batches remain. A service restart marks active copies as interrupted. Saved history excludes connection passwords and sample rows.

### Database Analyzer MCP and agent skill

Run `dbanalyzer.exe mcp` as a **stdio** MCP server while Database Analyzer is running. Configure `ANALYZER_MCP_KEY` (at least 24 characters) on the app process and MCP client. The bridge defaults to `http://127.0.0.1:8806`; override it with `ANALYZER_MCP_URL`. For hosted use, assign a dedicated account, set the same `ANALYZER_AGENT_USER` on both processes, and give the client its `ANALYZER_MCP_ACCESS_TOKEN`. The hosted service account can call agent tools, but it cannot start human-approved migrations. Use `ANALYZER_AGENT_WORKSPACE` on both processes for a named workspace.

The **app process** holds the allowlist. Set `ANALYZER_AGENT_INVENTORY` to JSON such as:

```json
{"sources":{"store":{"engine":"demo","tables":["orders"]}},"allow_test_environment":true}
```

For a MySQL or MariaDB alias include `host`, `port` (as a string), `database`, `user`, `tables`, and `password_env`, naming an app-process variable starting with `ANALYZER_AGENT_DB_`. Give reader accounts database-native read-only privileges. Migration destinations require both `migration_target: true` and `sandbox: true`, and need write privileges only for approved sandbox tables. Database passwords stay in the app process. The client receives an alias, never a connection string.

Download the agent skill from **Databases → Data Transfer** and save it as `SKILL.md` in your coding agent’s skills directory. MCP supports approved schema inspection, bounded parameterized reports, EXPLAIN, schema history, and disposable SQLite environments when enabled. Git rehearsals read SQL blobs only from the server checkout configured in `ANALYZER_MIGRATION_REPO`. Neither arbitrary SQL nor browsing arbitrary paths is exposed.

Agents stage MySQL-family migrations with read-only login, column, key, and mapped foreign-key checks. A human rechecks and starts a reviewed copy from **Agent migration reviews**. Retries stage a new review and skip already-present keys. Status exposes the transfer’s destination verification and row counts. Provision table definitions and accounts separately before the copy.

## Inspect, ask, and export

- Select **View details** on an object in the schema tree for column types, keys, defaults, and index metadata. **View table rows** opens a read-only browser for a table, view, or collection. Choose 25, 50, or 100 rows per page, navigate sequentially, or enter a page number. Data is read on demand, so edits to the source between page requests can shift rows.
- In **AI settings**, choose OpenAI, Anthropic, or Google Gemini, enter a model ID available to your account and its API key, then select **Save AI settings**. The app stores keys in your OS credential store and reuses the selected provider for schema chat and query drafting. Cloud requests include the selected schema metadata, your question, and recent chat history. If a key saved by the previous Python version is absent, enter it again.
- To run all AI features locally, start the Go service with `ANALYZER_LOCAL_AI=1`. This uses Ollama without reading or changing saved cloud-provider settings. The default is `qwen2.5-coder:1.5b`. Run `ollama pull qwen2.5-coder:1.5b` first, or set `OLLAMA_MODEL` to a different installed local model before starting the app.
- For local chat, choose Ollama and enter a model installed on your local Ollama server. You can also set `OLLAMA_MODEL` before starting the app to provide a default without configuring a credential store. Ollama listens on port 11434 by default. [Ollama chat API](https://docs.ollama.com/api/chat)
- In **Database Assistant → Data Analysis**, ask about a connected table or collection. The local Ollama model proposes a report plan, Database Analyzer validates and runs it read-only, and the answer includes the results it used. The analysis sends up to 25 result rows to the local model. Metadata-only connectors support schema questions through the existing assistant sections.
- AI calls reserve space for their output before submitting prompts. Ollama uses the model's reported context size up to 32,768 tokens, with a 4,096-token fallback. Cloud providers use an application cap of 8,192. The app estimates input size from UTF-8 bytes, drops older conversation turns and lower-priority reference documents first, and marks truncated evidence as partial. Model requests are limited to two concurrent calls and 20 calls per minute per workspace, with a four-call process-wide concurrency cap.
- For a focused answer, include a table, field, or business term in the question. Chat retrieves matching objects from the inspected snapshot and lists what it supplied to the model.
- Select **Analyze full schema** after inspection to review the full catalog. A catalog that fits in one batch uses one model request. Larger catalogs use concise batch reviews and a synthesis pass. Progress appears in the browser and you can cancel the run. The report includes counts calculated from the inspected catalog and the model's interpretation, with unknowns called out.
- Select **Export context** to download a Markdown file with the full catalog, including engine, objects, columns, relationships, and indexes. The latest completed analysis is included when available. Attach the file to another AI chat or include it with a development request. It may include schema defaults and internal names, so review it before sharing.

Chat answers questions about structure, explains joins, and drafts queries for review. Live record counts and other data questions require running a query separately. Schema and conversation state live in the browser tab. The app does not store connection credentials.

The chat offers **Explain schema** and a query drafting mode based on the Stance Dashboard SQL Query Generator workflow. It drafts SQL for relational engines and read-only mongosh queries for MongoDB. Review the draft before use.

## Reports and charts

Select **Preview command** after choosing a table or collection and report fields. The app generates formatted SQL or a read-only `mongosh` aggregation from those choices. Preview and copy work without an AI provider. When you run a report, its Excel export includes the source command. Built-in MongoDB examples run against the local synthetic data and show the equivalent command for use with a seeded MongoDB collection.

The **Connection** tab offers four built-in examples. Each includes at least 10,000 synthetic orders, stock movements, invoices, or product events. The SQLite store uses sample orders. The MySQL inventory and PostgreSQL subscriptions examples use local SQLite fixtures. The MongoDB events example shows nested synthetic documents and inferred field types. These examples work without connecting to a database server. In **Reports**, select a preset under **Sample reports** to run its chart or detail table and enable Excel download. Each dataset includes three presets. The example also supplies a starter question in **Chat**. Chat, AI analysis, and report drafting use the provider configured under **AI Settings**.

After inspecting a database, open **Reports and charts**. Select a table, view, or MongoDB collection. Choose **Selected columns** for a detail report, or group by a category and count rows or calculate a sum, average, minimum, or maximum. Select a table preview or a column, bar, line, area, pie, or doughnut chart.

You can also describe a report and select **Draft report and SQL** for a relational database or **Draft report** for MongoDB. For example, enter “Show orders by month after January 1, 2026.” The active provider receives the description, relevant field metadata, and matching glossary definitions. Review the resulting plan and bound parameters before running it.

Add up to eight text, number, or date filters. Summary reports can group dates by day, week starting Monday, or month. A relational report can follow one declared foreign key. The form shows its columns and requires confirmation for one-to-many summaries. **Preview query plan** shows estimated scan, index, and sort indicators from the database. It uses planner-only commands.

Name a configuration under **Saved reports** to reopen it for the same source, including fields, filters, grouping, join, and chart. In **Dashboards**, combine up to eight saved reports with shared filters on common source fields. Refresh the data and download one Excel workbook with a sheet and chart for each report.

Dashboard widgets use Apache ECharts for interactive charts and Tabulator for sortable, filterable tables. The libraries are embedded in the Go app. Each widget shows the generated SQL or MongoDB command and its bound parameters alongside the results.

Under **Dashboards**, expand **Draft a financial dashboard with AI** and describe your goal, source measures, and units. Review the one to four generated read-only reports, then save and refresh the dashboard. **Analyze refreshed dashboard** summarizes every returned widget and its rows before sending the evidence to the active AI provider. It labels truncated results, keeps report totals separate, and sends row counts for detail tables. Non-date category labels are optional. The figures displayed above the explanation are calculated by the app from the returned results.

Choose **Review report** to inspect the generated command and estimated database plan. Then choose **Run reviewed report** to execute it. Changes to the report require a fresh review. The results panel supports text filtering, CSV and JSON downloads of the returned results, and history for recent successful runs in the current tab.

**Run reviewed report** reads live data using the loaded connection's read-only credentials. The browser retains the connection for the open tab. Report previews stop at 500 result rows or approximately 4 MiB of encoded row data, whichever comes first. Large exports still use their separate background limits. The schema tree shows 50 matching objects per page, and field previews are rendered when an object is expanded. For reports with charts, the preview states how many categories the chart displays. **Download Excel** exports the displayed report as an `.xlsx` workbook with a native chart when selected and a worksheet containing the SQL for relational reports. MongoDB reports use scalar fields outside arrays and require fields from a validator or optional schema inference.

Click a chart point in **Dashboards**, or choose a chart category and select **View contributing records**. The detail uses the same join, report filters, shared dashboard filters, and date grouping as the selected point. It shows up to 500 records.

Inspect a table in **Schema** and open **Show relationships** to see immediate foreign-key neighbors and key columns. Select a neighbor to explore it or open a report with the join already selected. Cardinality describes the maximum relationship supported by catalog constraints.

Define aggregates, required filters, and units under **Glossary → Business metrics**. Apply a metric in **Reports** or name it in an AI report request. Applying a metric copies its current definition into the report builder.

In **Data Quality**, configure and run checks for missing values, duplicate keys, stale dates, and values outside an allowed list. The count includes all failing records, and the preview shows up to 25. Missing values are SQL NULL or missing or null MongoDB fields. Duplicate checks count every record in a repeated non-null key group. Freshness compares the field to the displayed cutoff date. Previously saved checks can still be reopened for the same source.

## Share rows or a SQL snippet

Run a reviewed report and select **Share rows on this page**, then choose rows, columns, and an optional grouping column. **Share data** also accepts pasted SQL as text. Generate the QR code and copy the link or download the PNG. Links contain the selected content, so anyone with the link can read it. Choose fewer rows or columns if the QR size limit is reached.

The default viewer opens locally. For recipients on other devices, publish only `web/shared.html`, `web/share-view.js`, and `web/style.css` together on an HTTPS static host and enter the URL to `shared.html` as the viewer address. The link stores the content in its fragment and the browser decodes it. The viewer needs no connection to your database.

Open **Email configuration** in **Share data** to set the authenticated SMTP sender and choose STARTTLS or implicit TLS. Settings are stored in the operating system credential store. Email sends the HTTPS link and a PNG QR attachment to the entered recipient.

## Connector design

### Database health

Open **AI Analysis → Database health** after connecting a live source or large scale fixture. **Check now** runs a read-only connection probe and collects available statistics. **Start monitoring** schedules a check every 30 seconds in the Go service, including when the browser page is closed. MySQL metrics are server-wide. PostgreSQL, MongoDB, and SQLite statistics describe the selected source. A successful connection probe alone does not assess replication, free disk capacity, or overall service health.

**Explain with AI** sends up to six recent readings to the active provider and uses the same cloud budget and cache as chat. Automatic monitoring uses zero AI calls. Monitors use connection credentials held in memory and must be started again after restarting the Go service.

History, thresholds, the last successful check, and alert and recovery events are stored locally. Use **Alert thresholds** to flag slow probes or consecutive failures. The app retains up to 2,880 readings per source and shows the latest 60. The app shows the latest alert across sources and can display desktop notifications while open with browser permission.

### Saved schema versions and glossary

**Schema → Schema changes** compares two inspections of the same source. It tracks object and column changes, types, keys, indexes, constraints, and validators. The comparison shows up to 1,000 changes and reports the total separately.

Store approved business definitions in **Glossary**. The app supplies matching terms to chat and report drafting. It stores workspace data in the existing local SQLite state database. Connection credentials remain in memory.

### Scale demos and measurement

Run the following from this folder in PowerShell 7 with Go and Docker Desktop running:

```powershell
./scripts/Start-ScaleDemo.ps1
```

The default workload creates **1,000,000 event rows and 252 schema objects per engine**. SQLite uses a local file. MySQL 8.4, PostgreSQL 16, and MongoDB 7 run in dedicated containers bound to localhost. The 250 auxiliary tables or collections exercise catalog discovery. The main event table or collection contains the million-row workload. Running the script with `-MeasureOnly` reuses a prepared fixture. For different sizes, pass `-Rows` and `-ExtraObjects`. Each size uses its own directory and container names.

The benchmark uses the app's native read-only connectors and report code. It records inspection, snapshot indexing, retrieval p95, concurrent report latency, and a background Excel export. It verifies row counts and sums for all eight regions against the deterministic seed. The default is five concurrent report users and two reports per user. No AI provider calls are made. Results and example workbooks are written under `.scale-demo`.

To open the same fixtures in the browser app:

```powershell
$env:ANALYZER_SCALE_MANIFEST = (Resolve-Path '.scale-demo/1000000-250/manifest.json').Path
go run ./cmd/database-analyzer
```

In **Connection → Large scale fixtures**, choose an engine. The **Reports** tab provides a full-source grouped report and an event detail preset. **Scale Results** shows the latest measurement and its JSON download. The Docker fixtures stay available after the benchmark. Stop them with `docker stop gfg-scale-mysql gfg-scale-postgres gfg-scale-mongo` for the default size.

### AI usage controls

In **AI Settings → Cloud usage**, set a daily cap for this app's OpenAI, Anthropic, and Gemini requests. The cap resets at local midnight, counts attempted requests, and survives app restarts. Set zero for unlimited. Local Ollama requests are excluded. The usage panel shows today's cloud calls and the cache, catalog answer, and analysis reuse counts since startup.

The app answers simple catalog count questions locally. Identical chat prompts and validated report drafts are reused for up to 20 minutes in memory and simultaneous duplicates share one request. Schema retrieval and bounded chat history keep prompts smaller. Each task sets its own output token limit. Analysis keeps its saved checkpoints when the daily budget is exhausted, so it can resume later. HTTP 429 responses pause work and transient failures get at most one automatic retry.

### Large catalogs and background jobs

- Inspected schemas are saved as content-addressed snapshots in the app's local SQLite store. Chat and report drafting rank table names, columns, and available descriptions, then include nearby foreign-key objects within an 18 KB schema budget. The UI lists the schema objects supplied to the model. Query drafts come from validated plans.
- Full-schema analysis runs in a background worker. Completed calls are checkpointed and reused after a transient error, cancellation, or restart. Successful reports are cached by schema snapshot, provider, model, and analysis prompt version. The browser restores its last snapshot and job IDs after refresh.
- **Export up to 10,000 rows** queries the source separately from the 500-row preview. It writes an Excel workbook in a background worker with a 16 MiB output limit and a 32 MiB cell-data budget. The workbook includes a chart and command when applicable. Recent exports are retained for up to 24 hours, with up to 20 retained on cleanup. If the Go process stops during an export, reconnect and request it again because connection credentials stay in memory.
- The local `/metrics` endpoint reports pool waits, query duration buckets, errors, cancellations, returned rows, provider-reported token use, retries, and sampled peak heap. Remote sources use at most four leased operations per connection profile. SQLite file operations are serialized per source and release file handles when idle.
- Set `ANALYZER_STATE_DIR` to choose where metadata snapshots, job checkpoints, and generated workbooks are kept. By default this is **GFG Database Analyzer** under the OS user configuration directory. Use a separate state directory for each running instance.

`connectors.go` registers live connectors and their connection fields. The browser builds its engine menu and forms from this registry. Add a connector entry and an inspection function that returns the shared catalog to support another database. The analysis loop in `analysis.go` works with that catalog independently of the database driver. AI settings and provider requests live in `ai.go`.
