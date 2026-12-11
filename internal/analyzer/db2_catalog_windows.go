//go:build windows

package analyzer

import (
	"database/sql"
	"strings"

	_ "github.com/alexbrainman/odbc"
)

func openDb2Catalog(c connection) (*sql.DB, error) {
	if c.Path == "" {
		return nil, errDb2ODBC
	}
	value := func(s string) string { return "{" + strings.ReplaceAll(s, "}", "}}") + "}" }
	dsn := "DSN=" + value(c.Path)
	if c.User != "" {
		dsn += ";UID=" + value(c.User) + ";PWD=" + value(c.Password)
	}
	return sql.Open("odbc", dsn)
}
