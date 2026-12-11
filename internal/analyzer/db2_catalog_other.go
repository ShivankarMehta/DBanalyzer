//go:build !windows

package analyzer

import "database/sql"

func openDb2Catalog(connection) (*sql.DB, error) {
	return nil, errDb2ODBC
}
