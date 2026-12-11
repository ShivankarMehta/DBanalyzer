// Package domain is the inner model of Database Analyzer.
//
// It owns the catalog snapshot, the report plan, and the engine capability
// policy. It does not know about HTTP, database drivers, SQLite app state, or
// the browser. internal/analyzer imports this package. This package must not
// import internal/analyzer.
package domain
