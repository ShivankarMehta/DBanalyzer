package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func handler(address string, states ...*appState) http.Handler {
	return handlerWithPolicy(address, nil, states...)
}

func handlerWithPolicy(address string, policy *hostedPolicy, states ...*appState) http.Handler {
	var state *appState
	if len(states) > 0 {
		state = states[0]
	}
	web, _ := fs.Sub(assets, "web")
	origin := func(value string) bool {
		return value == "http://127.0.0.1:"+address || value == "http://localhost:"+address ||
			(policy != nil && value == policy.origin)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		responseStatus := 200
		reply := func(status int, value any) {
			responseStatus = status
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(value)
		}
		fail := func(status int, message string) { reply(status, record{"error": message}) }
		if policy == nil && r.Header.Get("X-Analyzer-Hosted") != "" {
			fail(403, "Hosted mode is unavailable.")
			return
		}
		if !origin("http://"+r.Host) && !(policy != nil && "https://"+r.Host == policy.origin) {
			fail(403, "Open the app on localhost.")
			return
		}
		if r.URL.Path == "/developer-service/rows" {
			if r.Method != http.MethodGet || state == nil || governedMode() || (policy != nil && policy.publicDemo) {
				fail(403, "Service access is unavailable.")
				return
			}
			token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
			if !ok {
				fail(401, "A valid service credential is required.")
				return
			}
			rows, err := state.serviceRows(r.Context(), token)
			if err != nil {
				fail(401, "The service credential is invalid or expired.")
				return
			}
			reply(200, record{"rows": rows})
			return
		}
		var account hostedAccount
		var username string
		if policy != nil {
			w.Header().Set("X-Analyzer-Hosted", "1")
		}
		if r.Method == http.MethodGet && r.URL.Path == "/" {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		if r.Method == http.MethodGet {
			if governedMode() && strings.HasPrefix(r.URL.Path, "/jobs/") {
				fail(403, "Background job results are unavailable under the active data policy.")
				return
			}
			if name, ok := strings.CutPrefix(r.URL.Path, "/tour/"); ok && len(name) == 6 && strings.HasSuffix(name, ".jpg") &&
				name[0] >= '0' && name[0] <= '9' && name[1] >= '0' && name[1] <= '9' {
				http.ServeFileFS(w, r, web, "tour/"+name)
				return
			}
			switch r.URL.Path {
			case "/login.css", "/login-theme.js", "/login-tour.js",
				"/app-icon-192.png", "/product-dashboard.webp", "/product-dashboard-light.webp":
				http.ServeFileFS(w, r, web, strings.TrimPrefix(r.URL.Path, "/"))
				return
			}
		}
		if r.URL.Path == "/login" && (policy == nil || policy.publicDemo) {
			if r.Method != http.MethodGet {
				fail(http.StatusMethodNotAllowed, "Method not allowed.")
				return
			}
			renderHostedLogin(w, hostedLoginOptions{Guest: true, Demo: policy != nil})
			return
		}
		if policy != nil {
			if policy.serveHostedEmail(w, r, state, origin(r.Header.Get("Origin"))) {
				return
			}
			if policy.serveOIDC(w, r, origin(r.Header.Get("Origin"))) {
				return
			}
			var authenticated bool
			username, account, authenticated = policy.authenticate(r)
			if !authenticated && policy.email != nil && state != nil && policy.oidc != nil {
				if emailUser := policy.oidc.username(r); strings.HasPrefix(emailUser, "email/") {
					if emailAccount, err := state.emailAccount(r.Context(), emailUser); err == nil {
						username, account, authenticated = emailUser, emailAccount, true
					}
				}
			}
			if !authenticated {
				if r.Method == http.MethodGet && r.URL.Path == "/login" {
					options := hostedLoginOptions{Email: policy.email != nil, Token: policy.hasAccessTokens()}
					if policy.oidc != nil {
						options.Google, options.Provider = policy.oidc.google, policy.oidc.config.ClientID != ""
					}
					renderHostedLogin(w, options)
					return
				}
				if r.Method == http.MethodGet && r.URL.Path == "/app" && policy.oidc != nil {
					http.Redirect(w, r, "/login", http.StatusSeeOther)
					return
				}
				w.Header().Set("WWW-Authenticate", `Basic realm="Database Analyzer", charset="UTF-8"`)
				fail(http.StatusUnauthorized, "Sign in to Database Analyzer.")
				return
			}
			if r.Method == http.MethodGet && r.URL.Path == "/auth/token" {
				if policy.oidc != nil {
					policy.oidc.issueSession(w, r, username, time.Now().Add(time.Hour))
				} else {
					http.Redirect(w, r, "/app", http.StatusSeeOther)
				}
				return
			}
			if agentUser := os.Getenv("ANALYZER_AGENT_USER"); agentUser != "" && username == agentUser && r.URL.Path != "/agent-tools" {
				fail(403, "This service account is limited to approved agent tools.")
				return
			}
			if r.URL.Path == "/login" {
				if state == nil {
					fail(503, "Account settings are unavailable.")
					return
				}
				message := ""
				if r.Method == http.MethodPost {
					if !origin(r.Header.Get("Origin")) {
						fail(403, "Invalid profile request.")
						return
					}
					r.Body = http.MaxBytesReader(w, r.Body, 4096)
					if err := r.ParseForm(); err != nil {
						fail(400, "Invalid account settings.")
						return
					}
					if err := state.saveAccountDisplayName(r.Context(), username, r.PostForm.Get("display_name")); err != nil {
						message = err.Error()
					} else {
						message = "Display name saved."
					}
				} else if r.Method != http.MethodGet {
					fail(http.StatusMethodNotAllowed, "Method not allowed.")
					return
				}
				profile, err := state.accountProfile(r.Context(), username, account)
				if err != nil {
					fail(500, err.Error())
					return
				}
				renderHostedLogin(w, hostedLoginOptions{Profile: profile, Message: message,
					CanSignOut: policy.oidc != nil && policy.oidc.username(r) == username})
				return
			}
			if r.Method == http.MethodPost && (!hostedWriteRoute(r.URL.Path) || (policy.publicDemo && !publicDemoPost(r.URL.Path))) {
				fail(403, "This action is unavailable in hosted mode.")
				return
			}
			if r.Method == http.MethodGet && r.URL.Path != "/app" && r.URL.Path != "/shared" && !hostedReadRoute(r.URL.Path) {
				info, err := fs.Stat(web, strings.TrimPrefix(r.URL.Path, "/"))
				if err != nil || !info.Mode().IsRegular() {
					fail(404, "Page not found.")
					return
				}
			}
		}
		if state != nil {
			scope := workspaceScope{state: state, id: r.Header.Get("X-Analyzer-Workspace")}
			scope.user = username
			if policy != nil {
				if scope.id == "" || r.Method == http.MethodGet && r.URL.Path == "/local-workspaces" {
					scope.id = account.Workspaces[0]
				}
				if !account.allows(scope.id) {
					fail(403, "You do not have access to this workspace.")
					return
				}
			}
			if scope.id != "" {
				if _, err := state.workspaceAIConfig(r.Context(), scope.id); err != nil {
					fail(400, "Selected workspace is unavailable.")
					return
				}
			}
			r = r.WithContext(context.WithValue(r.Context(), workspaceScopeKey{}, scope))
		}
		if r.Method == http.MethodGet {
			if state != nil && strings.HasPrefix(r.URL.Path, "/catalogs/") {
				c, err := state.loadCatalog(r.Context(), strings.TrimPrefix(r.URL.Path, "/catalogs/"))
				if err != nil {
					fail(404, "Schema snapshot is unavailable.")
					return
				}
				reply(200, c)
				return
			}
			if state != nil && strings.HasPrefix(r.URL.Path, "/jobs/") {
				parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/jobs/"), "/")
				entry, err := state.getJob(r.Context(), parts[0])
				if err != nil {
					fail(404, "Job not found.")
					return
				}
				if len(parts) == 1 {
					reply(200, entry)
					return
				}
				if len(parts) == 2 && parts[1] == "download" && entry.Kind == "export" && entry.Status == "done" {
					file, err := os.Open(state.workbookPath(entry.ID))
					if err != nil {
						fail(404, "The exported workbook is unavailable.")
						return
					}
					defer file.Close()
					info, err := file.Stat()
					if err != nil {
						fail(404, "The exported workbook is unavailable.")
						return
					}
					w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
					w.Header().Set("Content-Disposition", `attachment; filename="database-report.xlsx"`)
					http.ServeContent(w, r, "database-report.xlsx", info.ModTime(), file)
					return
				}
				fail(404, "Job output not found.")
				return
			}
			switch r.URL.Path {
			case "/account-profile":
				if policy == nil {
					reply(200, record{"mode": "local"})
					return
				}
				if policy.publicDemo {
					reply(200, record{"mode": "demo"})
					return
				}
				if state == nil {
					fail(503, "Account settings are unavailable.")
					return
				}
				profile, err := state.accountProfile(r.Context(), username, account)
				if err != nil {
					fail(500, err.Error())
					return
				}
				profile["can_sign_out"] = policy.oidc != nil && policy.oidc.username(r) == username
				reply(200, profile)
			case "/transfer-runs":
				if state == nil {
					fail(503, "Transfer history is unavailable.")
					return
				}
				data, err := state.listTransfers(r.Context())
				if err != nil {
					fail(500, err.Error())
					return
				}
				reply(200, data)
			case "/database-context":
				if state == nil {
					fail(503, "Database context is unavailable.")
					return
				}
				docs, err := state.contextDocuments(r.Context(), r.URL.Query().Get("snapshot_id"))
				if err != nil {
					fail(400, "Could not load context for this database.")
					return
				}
				reply(200, docs)
			case "/workspace", "/schema-versions", "/schema-diff", "/report-joins", "/health-history":
				if state == nil {
					fail(503, "Workspace data is unavailable.")
					return
				}
				ctx := r.Context()
				values := r.URL.Query()
				var data any
				var err error
				switch r.URL.Path {
				case "/workspace":
					data, err = state.workspaceItems(ctx, values.Get("snapshot_id"))
				case "/schema-versions":
					data, err = state.schemaVersions(ctx, values.Get("snapshot_id"))
				case "/schema-diff":
					data, err = state.compareSchemas(ctx, values)
				case "/health-history":
					data, err = state.loadHealthHistory(ctx, values.Get("snapshot_id"))
				case "/report-joins":
					var c catalog
					c, err = state.reportCatalog(ctx, values.Get("snapshot_id"), values.Get("table"), true)
					if err == nil {
						data = declaredJoins(c, values.Get("table"))
					}
				}
				if err != nil {
					fail(400, err.Error())
					return
				}
				reply(200, data)
			case "/health-events":
				if state == nil {
					fail(503, "Health alerts are unavailable.")
					return
				}
				events, err := state.healthEvents(r.Context(), "")
				if err != nil {
					fail(503, "Could not load health alerts.")
					return
				}
				reply(200, events)
			case "/scale-results":
				manifest := os.Getenv("ANALYZER_SCALE_MANIFEST")
				if manifest == "" {
					fail(404, "Run scripts/Start-ScaleDemo.ps1 and start the app with its manifest to view scale results.")
					return
				}
				data, err := os.ReadFile(filepath.Join(filepath.Dir(manifest), "latest-results.json"))
				if err != nil {
					fail(404, "No completed scale measurement yet.")
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(data)
				return
			case "/ai-usage":
				if state == nil {
					fail(503, "AI usage is unavailable.")
					return
				}
				usage, err := state.usage(r.Context())
				if err != nil {
					fail(503, "Could not read AI usage.")
					return
				}
				reply(200, usage)
			case "/metrics":
				reply(200, metricsSnapshot())
			case "/shared":
				http.ServeFileFS(w, r, web, "shared.html")
			case "/share-email-settings":
				config, err := publicShareMail()
				if err != nil {
					fail(400, err.Error())
					return
				}
				reply(200, config)
			case "/ai-settings":
				settings, err := scopedAISettings(r.Context())
				if err != nil {
					fail(400, err.Error())
					return
				}
				settings.LocalSetupAvailable = policy == nil
				reply(200, settings)
			case "/local-workspaces":
				if state == nil {
					fail(503, "Local workspaces are unavailable.")
					return
				}
				directory, err := state.workspaceDirectory(r.Context())
				if err != nil {
					fail(500, "Could not load local workspaces.")
					return
				}
				if policy != nil {
					directory = account.filterDirectory(directory)
				}
				reply(200, directory)
			case "/connectors":
				if policy == nil {
					reply(200, connectorsWithAI(connectors))
				} else {
					available := []connector{}
					for _, item := range connectors {
						if allowHostedSource(&inspection{Engine: item.ID}) {
							available = append(available, item)
						}
					}
					reply(200, connectorsWithAI(available))
				}
			case "/app":
				http.ServeFileFS(w, r, web, "index.html")
			case "/app.js", "/demo-checks.js", "/features.js", "/ui-helpers.js", "/modules/trust.js", "/reports.js", "/health.js", "/workspace.js", "/dashboard.js", "/financial.js", "/quality.js", "/business.js", "/sharing.js", "/runner.js", "/transfer.js", "/developer.js", "/operations.js", "/agent-migrations.js", "/agent-checkpoints.js", "/agent-guide.md", "/share-view.js", "/style.css", "/database-art.webp", "/schema-art.webp", "/database-logo.webp",
				"/product-dashboard.webp", "/product-dashboard-light.webp", "/engine-sqlite.gif", "/engine-mysql.png", "/engine-postgresql.png", "/engine-mongodb.ico", "/engine-redis.png", "/engine-valkey.png",
				"/home-reports.webp", "/home-quality.webp", "/home-dashboards.webp", "/home-health.webp",
				"/home-connections-light.webp", "/home-relationships-light.webp", "/home-reports-light.webp", "/home-quality-light.webp", "/home-dashboards-light.webp", "/home-health-light.webp",
				"/engine-mariadb.png", "/engine-tidb.png", "/engine-cockroachdb.png", "/engine-yugabytedb.png", "/engine-timescaledb.ico",
				"/engine-couchdb.png", "/engine-couchbase.svg", "/engine-elasticsearch.png", "/engine-opensearch.webp",
				"/engine-qdrant.png", "/engine-weaviate.ico", "/engine-prometheus.svg",
				"/engine-sqlserver.png", "/engine-oracle.png", "/engine-db2.png", "/engine-dynamodb.svg", "/engine-firestore.svg", "/engine-cassandra.png",
				"/engine-scylladb.svg", "/engine-hbase.svg", "/engine-clickhouse.svg", "/engine-snowflake.svg", "/engine-bigquery.svg", "/engine-redshift.svg",
				"/engine-duckdb.png", "/engine-neo4j.png", "/engine-arangodb.svg", "/engine-influxdb.svg", "/engine-pinecone.ico", "/engine-milvus.png",
				"/vendor/echarts.min.js", "/vendor/tabulator.min.js", "/vendor/tabulator_midnight.min.css",
				"/vendor/echarts.LICENSE", "/vendor/echarts.NOTICE", "/vendor/tabulator.LICENSE":
				http.FileServer(http.FS(web)).ServeHTTP(w, r)
			case "/app.webmanifest":
				w.Header().Set("Content-Type", "application/manifest+json")
				http.FileServer(http.FS(web)).ServeHTTP(w, r)
			case "/sqlite-scale-benchmark.json":
				w.Header().Set("Content-Type", "application/json")
				http.FileServer(http.FS(web)).ServeHTTP(w, r)
			case "/pwa.js", "/service-worker.js", "/offline.html", "/app-icon-192.png", "/app-icon-512.png", "/database-assistant.webp":
				http.FileServer(http.FS(web)).ServeHTTP(w, r)
			default:
				fail(404, "Page not found.")
			}
			return
		}
		contentType := r.Header.Get("Content-Type")
		multipartPDF := r.URL.Path == "/document-upload" && strings.HasPrefix(contentType, "multipart/form-data;")
		if r.Method != http.MethodPost || !origin(r.Header.Get("Origin")) || (contentType != "application/json" && !multipartPDF) {
			fail(403, "Request must come from the local app.")
			return
		}
		body := appRequestDecoder{Decoder: json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)), hosted: policy != nil, path: r.URL.Path}
		switch r.URL.Path {
		case "/ask", "/chat", "/chat-data", "/report-draft", "/product-help", "/analysis", "/analysis-jobs",
			"/health-explain", "/database-advisor", "/document-upload", "/document-question", "/financial-dashboard-draft",
			"/financial-dashboard-explain", "/store-demo-explain", "/database-runner", "/transfer-runs", "/transfer-preview",
			"/relational-vector-search", "/relational-vector-index", "/report", "/nl-analytics", "/retrieval-ai", "/investigation", "/autonomous-ops", "/data-dba-agents":
			defer func() { logAIEvent(r.Context(), "tool.call", r.URL.Path, fmt.Sprint(responseStatus)) }()
		}
		if governedMode() && !permittedGovernedRoute(r.URL.Path) {
			fail(403, "This operation is unavailable under the active data policy.")
			return
		}
		var result any
		var err error
		switch r.URL.Path {
		case "/account-profile":
			if policy == nil || policy.publicDemo || state == nil {
				fail(403, "Sign in to an authenticated hosted workspace to edit your profile.")
				return
			}
			var input struct {
				DisplayName string `json:"display_name"`
			}
			body.DisallowUnknownFields()
			if body.Decode(&input) != nil {
				fail(400, "Invalid account settings.")
				return
			}
			if err = state.saveAccountDisplayName(r.Context(), username, input.DisplayName); err == nil {
				var profile record
				profile, err = state.accountProfile(r.Context(), username, account)
				if err == nil {
					profile["can_sign_out"] = policy.oidc != nil && policy.oidc.username(r) == username
					result = profile
				}
			}
		case "/document-upload":
			if !multipartPDF {
				fail(400, "Choose a PDF upload.")
				return
			}
			_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(5 * time.Minute))
			ctx, cancel := context.WithTimeout(r.Context(), 30*time.Minute)
			defer cancel()
			if r.URL.Query().Get("storage") == "local" {
				if state == nil {
					fail(400, "Local document storage is unavailable.")
					return
				}
				result, err = state.uploadLocalDocument(w, r.WithContext(ctx))
			} else {
				result, err = uploadDocument(w, r.WithContext(ctx))
			}
		case "/document-question":
			var input documentQuestion
			if body.Decode(&input) != nil {
				fail(400, "Invalid document question.")
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
			defer cancel()
			result, err = analyzeDocument(ctx, input)
		case "/transfer-tables", "/transfer-preview", "/transfer-runs":
			var input transferRequest
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid transfer request.")
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
			defer cancel()
			switch r.URL.Path {
			case "/transfer-tables":
				engine, engineErr := input.transferEngine()
				if engineErr != nil {
					err = engineErr
					break
				}
				source, target, release, openErr := transferEndpoints(ctx, input)
				if openErr != nil {
					err = openErr
					break
				}
				defer release()
				sourceTables, sourceErr := transferTableNamesFor(ctx, engine, source, input.Source)
				if sourceErr != nil {
					err = sourceErr
					break
				}
				targetTables, targetErr := transferTableNamesFor(ctx, engine, target, input.Destination)
				if targetErr != nil {
					err = targetErr
					break
				}
				timestamps, timeErr := transferTimestampsFor(ctx, engine, source, input.Source)
				result, err = record{"source": sourceTables, "destination": targetTables, "timestamps": timestamps, "engine": engine}, timeErr
			case "/transfer-preview":
				result, err = state.previewTransfer(ctx, input)
			default:
				result, err = state.startTransfer(ctx, input)
			}
		case "/database-advisor":
			var input advisorInput
			if body.Decode(&input) != nil {
				fail(400, "Invalid database advisor request.")
				return
			}
			result, err = buildAdvisorPlan(r.Context(), input, generate)
		case "/key-scan":
			var input keyScanRequest
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid key browser request.")
				return
			}
			result, err = state.scanKeyspace(r.Context(), input)
		case "/local-workspaces":
			var input localWorkspaceRequest
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid workspace request.")
				return
			}
			result, err = state.createWorkspaceEntry(r.Context(), input)
		case "/database-context":
			var input contextRequest
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid database context request.")
				return
			}
			err = state.updateContext(r.Context(), input)
			result = record{"ok": true}
		case "/agent-tools":
			if state == nil || !agentKeyMatches(r.Header.Get("X-Analyzer-Agent-Key")) ||
				currentWorkspace(r.Context()).id != os.Getenv("ANALYZER_AGENT_WORKSPACE") ||
				(policy != nil && (os.Getenv("ANALYZER_AGENT_USER") == "" || username != os.Getenv("ANALYZER_AGENT_USER"))) {
				fail(403, "Agent tools are not authorized for this workspace.")
				return
			}
			var input agentToolRequest
			if body.Decode(&input) != nil {
				fail(400, "Invalid agent tool request.")
				return
			}
			result, err = state.scopedAgentTool(r.Context(), input)
		case "/agent-migrations":
			if state == nil || r.Header.Get("X-Analyzer-Agent-Key") != "" {
				fail(403, "Human migration review is required.")
				return
			}
			var input agentApproval
			if body.Decode(&input) != nil {
				fail(400, "Invalid migration review request.")
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
			defer cancel()
			result, err = state.approveAgentMigration(ctx, input)
		case "/operations-center":
			var input operationsRequest
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid operations request.")
				return
			}
			result, err = state.operationsCenter(r.Context(), input)
		case "/developer-workflows":
			var input devRequest
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid developer workflow request.")
				return
			}
			switch input.Action {
			case "draft", "create", "mask", "restore", "lineage", "register-dependency", "insert", "update", "delete", "backup", "review", "migrate":
				defer func() { logAIEvent(r.Context(), "developer.action", input.Action, fmt.Sprint(responseStatus)) }()
			}
			result, err = state.developerWorkflow(r.Context(), input)
		case "/database-runner":
			var input runnerRequest
			if body.Decode(&input) != nil {
				fail(400, "Invalid database runner request.")
				return
			}
			result, err = executeRunner(r.Context(), input)
		case "/share-qr", "/share-email":
			var input struct{ Link, To string }
			if body.Decode(&input) != nil {
				fail(400, "Invalid share request.")
				return
			}
			if r.URL.Path == "/share-qr" {
				result, err = shareQRCode(input.Link)
			} else {
				ctx, cancel := context.WithTimeout(r.Context(), 18*time.Second)
				defer cancel()
				err = sendShareMail(ctx, strings.TrimSpace(input.To), input.Link)
				result = record{"sent": true}
			}
		case "/share-email-settings":
			var config shareMailSettings
			if body.Decode(&config) != nil {
				fail(400, "Invalid email settings.")
				return
			}
			result, err = saveShareMail(config)
		case "/database-improvements":
			var input struct {
				Snapshot string `json:"snapshot_id"`
				JobID    string `json:"job_id"`
			}
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid database improvement request.")
				return
			}
			entry, lookupErr := state.getJob(r.Context(), input.JobID)
			if lookupErr != nil {
				err = lookupErr
				break
			}
			result, err = suggestDatabaseImprovements(r.Context(), input.Snapshot, entry, generate)
		case "/financial-dashboard-draft":
			var input struct {
				Snapshot string `json:"snapshot_id"`
				Goal     string
			}
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid financial dashboard request.")
				return
			}
			terms := state.relevantGlossary(r.Context(), input.Snapshot, input.Goal)
			c, names, lookupErr := state.retrieveCatalog(r.Context(), input.Snapshot, glossarySearch(input.Goal, terms), "")
			if lookupErr != nil {
				err = lookupErr
				break
			}
			draft, draftErr := draftFinancialDashboard(r.Context(), c, input.Goal, terms, func(ctx context.Context, messages []message) (string, error) {
				return generateForTask(ctx, messages, func(config aiConfig) aiConfig { return queryAIConfig(ctx, config) })
			})
			draft.UsedObjects = names
			result, err = draft, draftErr
		case "/financial-dashboard-save":
			var input struct {
				Snapshot string `json:"snapshot_id"`
				Draft    financialDraft
			}
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid financial dashboard draft.")
				return
			}
			result, err = state.saveFinancialDashboard(r.Context(), input.Snapshot, input.Draft)
		case "/financial-dashboard-explain":
			var input struct {
				Reports       []reportData
				IncludeLabels bool `json:"include_labels"`
			}
			body.UseNumber()
			if body.Decode(&input) != nil {
				fail(400, "Invalid financial dashboard data.")
				return
			}
			result, err = explainFinancialDashboard(r.Context(), input.Reports, input.IncludeLabels, func(ctx context.Context, messages []message) (string, error) {
				return generateForTask(ctx, messages, analysisAIConfig)
			})
		case "/dashboard-xlsx":
			var input struct{ Reports []reportData }
			body.UseNumber()
			if body.Decode(&input) != nil {
				fail(400, "Invalid dashboard export.")
				return
			}
			workbook, err := dashboardWorkbook(input.Reports)
			if err != nil {
				fail(400, err.Error())
				return
			}
			w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
			w.Header().Set("Content-Disposition", `attachment; filename="database-dashboard.xlsx"`)
			_, _ = workbook.WriteTo(w)
			return
		case "/workspace":
			var input workspaceRequest
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid workspace item.")
				return
			}
			result, err = state.saveWorkspaceItem(r.Context(), input)
		case "/report-explain":
			var input reportInput
			if body.Decode(&input) != nil {
				fail(400, "Invalid report configuration.")
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
			defer cancel()
			if err = bindReport(ctx, state, &input); err == nil {
				result, err = explainReportPlan(ctx, input)
			}
		case "/health":
			var input inspection
			if body.Decode(&input) != nil {
				fail(400, "Invalid health check request.")
				return
			}
			sample, checkErr := checkHealth(r.Context(), input)
			if state != nil && checkErr == nil && sample.Status != "fixture" && (policy == nil || !policy.publicDemo) {
				sample, checkErr = state.recordHealth(r.Context(), scopedSourceIdentity(r.Context(), input), sample)
			}
			result, err = sample, checkErr
		case "/health-monitor":
			var input monitorRequest
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid monitoring request.")
				return
			}
			err = state.setHealthMonitor(r.Context(), input)
			result = record{"monitoring": input.Enabled}
		case "/quality-check":
			var input struct {
				inspection
				Snapshot string `json:"snapshot_id"`
				Check    qualityCheck
			}
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid quality check.")
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
			defer cancel()
			result, err = state.runQuality(ctx, input.inspection, input.Snapshot, input.Check)
		case "/quality-gate":
			var input qualityGateRequest
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid quality gate request.")
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
			defer cancel()
			result, err = state.runQualityGate(ctx, input)
		case "/schedules":
			var input scheduleRequest
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid schedule request.")
				return
			}
			result, err = state.scheduleAction(r.Context(), input)
		case "/source-compare":
			var input sourceCompareRequest
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid source compare request.")
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
			defer cancel()
			result, err = state.compareSources(ctx, input)
		case "/ai-context-export":
			var input contextExportRequest
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid AI context export request.")
				return
			}
			result, err = state.exportAIContext(r.Context(), input)
		case "/keyspace-report":
			var input keyspaceReportRequest
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid keyspace report request.")
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
			defer cancel()
			result, err = state.runKeyspaceReport(ctx, input)
		case "/search-report":
			var input searchReportRequest
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid search report request.")
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
			defer cancel()
			result, err = state.runSearchReport(ctx, input)
		case "/investigation":
			var input investigationRequest
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid investigation request.")
				return
			}
			result, err = state.runInvestigation(r.Context(), input)
		case "/nl-analytics":
			var input nlAnalyticsRequest
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid NL analytics request.")
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
			defer cancel()
			result, err = state.runNLAnalytics(ctx, input)
		case "/retrieval-ai":
			var input retrievalAIRequest
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid retrieval AI request.")
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
			defer cancel()
			result, err = state.runRetrievalAI(ctx, input)
		case "/autonomous-ops":
			var input autonomousOpsRequest
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid autonomous ops request.")
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
			defer cancel()
			result, err = state.runAutonomousOps(ctx, input)
		case "/data-dba-agents":
			var input dataDBARequest
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid Data/DBA agents request.")
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
			defer cancel()
			result, err = state.runDataDBAAgents(ctx, input)
		case "/dashboard-drill":
			var input drillRequest
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid dashboard drill-down.")
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
			defer cancel()
			result, err = state.drillReport(ctx, input)
		case "/health-policy":
			var input struct {
				Snapshot string `json:"snapshot_id"`
				HealthPolicy
			}
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid health thresholds.")
				return
			}
			result, err = state.setHealthPolicy(r.Context(), input.Snapshot, input.HealthPolicy)
		case "/health-explain":
			var input struct{ Samples []healthSample }
			if body.Decode(&input) != nil {
				fail(400, "Invalid health explanation request.")
				return
			}
			result, err = explainHealth(r.Context(), input.Samples, generate)
		case "/ai-usage":
			if state == nil {
				fail(503, "AI usage is unavailable.")
				return
			}
			var input struct {
				Limit *int `json:"daily_limit"`
			}
			if body.Decode(&input) != nil || input.Limit == nil {
				fail(400, "Invalid AI request limit.")
				return
			}
			result, err = state.saveUsageLimit(r.Context(), *input.Limit)
		case "/analysis-jobs", "/export-jobs", "/cancel-job":
			if state == nil {
				fail(503, "Background jobs are unavailable.")
				return
			}
			switch r.URL.Path {
			case "/analysis-jobs":
				var input struct {
					Snapshot string `json:"snapshot_id"`
				}
				if body.Decode(&input) != nil {
					fail(400, "Invalid analysis request.")
					return
				}
				result, err = state.startAnalysis(r.Context(), input.Snapshot)
			case "/export-jobs":
				var input reportInput
				if body.Decode(&input) != nil {
					fail(400, "Invalid export configuration.")
					return
				}
				if err = bindReport(r.Context(), state, &input); err == nil {
					result, err = state.startExport(r.Context(), input)
				}
			case "/cancel-job":
				var input struct{ ID string }
				if body.Decode(&input) != nil {
					fail(400, "Invalid job.")
					return
				}
				result, err = state.cancelJob(r.Context(), input.ID)
			}
		case "/report-command":
			var input reportInput
			if body.Decode(&input) != nil {
				fail(400, "Invalid report configuration.")
				return
			}
			if err = bindReport(r.Context(), state, &input); err == nil {
				result, err = previewReportCommand(input)
			}
		case "/ask":
			var input askRequest
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid question request.")
				return
			}
			result, err = state.askWorkspace(r.Context(), input)
		case "/semantic-map":
			var input struct {
				Snapshot string `json:"snapshot_id"`
				Table    string
				Generate bool
			}
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid semantic map request.")
				return
			}
			result, err = state.semanticMap(r.Context(), input.Snapshot, input.Table, input.Generate)
		case "/report-draft":
			var input reportDraftInput
			if body.Decode(&input) != nil {
				fail(400, "Invalid report description.")
				return
			}
			if state != nil && input.Snapshot != "" {
				result, err = state.draftFromSnapshot(r.Context(), input)
				break
			}
			result, err = draftConfigured(r.Context(), input)
		case "/table-page":
			var input tablePageRequest
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid table page request.")
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
			defer cancel()
			result, err = state.browseTablePage(ctx, input)
		case "/report":
			var input reportInput
			if body.Decode(&input) != nil {
				fail(400, "Invalid report configuration.")
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
			defer cancel()
			if err = bindReport(ctx, state, &input); err == nil {
				result, err = cachedDemoReport(ctx, input)
			}
		case "/report-xlsx":
			var input reportData
			body.UseNumber()
			if body.Decode(&input) != nil {
				fail(400, "Invalid report data.")
				return
			}
			workbook, exportErr := reportWorkbook(input)
			if exportErr != nil {
				fail(400, "Could not export the report workbook.")
				return
			}
			w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
			w.Header().Set("Content-Disposition", `attachment; filename="database-report.xlsx"`)
			_, _ = workbook.WriteTo(w)
			return
		case "/analyze":
			var input catalog
			if body.Decode(&input) != nil {
				fail(400, "Invalid catalog.")
				return
			}
			streamAnalysis(w, r, input)
			return
		case "/relational-vector-search", "/relational-vector-index":
			var input relationalVectorRequest
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid relational vector request.")
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 75*time.Second)
			defer cancel()
			result, err = state.runRelationalVector(ctx, input, r.URL.Path == "/relational-vector-index")
		case "/connection-readiness":
			var input inspection
			if body.Decode(&input) != nil {
				fail(400, "Invalid connection check.")
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
			defer cancel()
			result = connectionReadiness(ctx, input)
		case "/inspect":
			var input inspection
			if body.Decode(&input) != nil {
				fail(400, "Invalid request.")
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
			defer cancel()
			c, inspectErr := inspect(ctx, input)
			if inspectErr == nil && state != nil {
				c.SourceID = scopedSourceIdentity(r.Context(), input)
				c.WorkspaceID = currentWorkspace(r.Context()).id
				indexCtx, stopIndex := context.WithTimeout(r.Context(), 2*time.Minute)
				defer stopIndex()
				c, inspectErr = state.saveCatalog(indexCtx, c)
			}
			result, err = c, inspectErr
		case "/ai-settings":
			var input settingsInput
			if body.Decode(&input) != nil {
				fail(400, "Invalid request.")
				return
			}
			result, err = saveScopedAISettings(r.Context(), input)
		case "/local-ai-setup":
			var input struct {
				Model string `json:"model"`
			}
			if body.Decode(&input) != nil {
				fail(400, "Invalid local AI setup request.")
				return
			}
			result, err = setupLocalAI(r.Context(), input.Model)
		case "/store-demo-explain":
			var input struct {
				Snapshot string `json:"snapshot_id"`
			}
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid store demo request.")
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
			defer cancel()
			result, err = explainStoreDemo(ctx, state, input.Snapshot)
		case "/chat-data":
			var input dataChatInput
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid data analysis request.")
				return
			}
			result, err = state.answerDataQuestion(r.Context(), input)
		case "/ai-audit":
			if state == nil {
				fail(503, "Audit history is unavailable.")
				return
			}
			result, err = state.listAIAudit(r.Context())
		case "/agent-checkpoints":
			if state == nil || r.Header.Get("X-Analyzer-Agent-Key") != "" {
				fail(403, "Workspace review is required.")
				return
			}
			var input checkpointRequest
			if body.Decode(&input) != nil {
				fail(400, "Invalid checkpoint request.")
				return
			}
			result, err = state.agentCheckpointAction(r.Context(), input, true)
		case "/agent-memory":
			var input agentMemoryRequest
			if state == nil || body.Decode(&input) != nil {
				fail(400, "Invalid assistant memory request.")
				return
			}
			result, err = state.agentMemory(r.Context(), input)
		case "/product-help":
			var input struct{ Question string }
			if body.Decode(&input) != nil {
				fail(400, "Invalid product help question.")
				return
			}
			result, err = answerProductHelp(r.Context(), input.Question, policy == nil)
		case "/chat":
			var input chatInput
			if body.Decode(&input) != nil {
				fail(400, "Invalid request.")
				return
			}
			input.omitRepeatedTurn()
			if policy != nil {
				input.UseMemory = false
			}
			if state != nil && input.Snapshot != "" {
				if input.Mode == "" || input.Mode == "schema" {
					fact, lookupErr := state.answerCatalogCount(r.Context(), input.Snapshot, input.Question)
					if lookupErr != nil {
						err = lookupErr
						break
					}
					if fact != "" {
						result = record{"answer": fact, "local": true}
						break
					}
				}
				var scoped catalog
				var names []string
				search := input.Question
				for i := len(input.History) - 1; i >= 0; i-- {
					if input.History[i].Role == "user" {
						previous := []rune(input.History[i].Content)
						search += " " + string(previous[:min(len(previous), 1000)])
						break
					}
				}
				input.Glossary = state.relevantGlossary(r.Context(), input.Snapshot, search)
				input.Context, err = state.relevantContext(r.Context(), input.Snapshot, search)
				if err != nil {
					break
				}
				schemaBudget := schemaPromptBytes
				if input.Mode != "sql" && input.Mode != "query" {
					// Leave room for the question, instructions and response on small local models.
					schemaBudget = 2300
				}
				scoped, names, err = state.retrieveCatalogWithin(r.Context(), input.Snapshot, contextSearch(glossarySearch(search, input.Glossary), input.Context), "", schemaBudget)
				if err != nil {
					break
				}
				if len(names) == 0 {
					result = record{"answer": "Which table, field, or business term should I look up?", "used_objects": names}
					break
				}
				input.Schema, err = json.Marshal(scoped)
				if err != nil {
					break
				}
				answer, chatErr := complete(r.Context(), input)
				if chatErr != nil {
					err = chatErr
					break
				}
				answer["used_objects"] = names
				if len(input.Glossary) > 0 {
					answer["glossary"] = input.Glossary
				}
				result = answer
				break
			}
			result, err = complete(r.Context(), input)
		default:
			fail(404, "Endpoint not found.")
			return
		}
		if errors.Is(err, errAIRateLimited) {
			w.Header().Set("Retry-After", "60")
			fail(http.StatusTooManyRequests, err.Error())
			return
		}
		if err != nil {
			fail(400, err.Error())
			return
		}
		reply(200, result)
	})
}

