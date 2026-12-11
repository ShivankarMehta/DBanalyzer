// Package analyzer is the Database Analyzer service.
//
// cmd/database-analyzer calls Run. This package is the application and adapter
// layer: HTTP, drivers, and SQLite app state. The inner model lives in
// internal/domain. Types in domain_alias.go are aliases of that model, so the
// service keeps its existing names without a second copy of the data.
//
// appState methods stay in this package. Go requires a type's methods to be
// declared beside the type, and those methods close over the service.
//
//	Boot          boot.go
//	Model aliases domain_alias.go
//	HTTP          http_routes.go, http_metadata.go
//	Catalog       connectors.go, catalog_*.go, *_catalog.go, engine_capabilities.go, demo_*.go, scale_demo.go
//	State         state.go, workspace.go, local_workspaces.go, sharing.go, account_profile.go, pools.go
//	Reports       reports.go, report_*.go, runner.go, *_report.go, table_page.go, keyspace.go, sql_*.go
//	AI            ai.go, ask.go, ai_*.go, nl_*.go, retrieval_ai.go, agent_*.go, mcp_stdio.go
//	Auth          hosted_*.go, startup_mode.go
//	Transfer      transfer.go, transfer_*.go
//	Operations    operations_*.go, developer_*.go, health*.go, quality*.go, autonomous_ops.go, data_dba_agents.go
//	Documents     document_*.go, local_document.go
package analyzer
