package analyzer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	mssql "github.com/microsoft/go-mssqldb"
)

func transferNormalizeEngine(engine string) string {
	switch strings.ToLower(strings.TrimSpace(engine)) {
	case "", "mysql", "mariadb", "demo-mysql":
		return "mysql"
	case "postgresql", "postgres", "demo-postgresql":
		return "postgresql"
	case "sqlserver", "mssql":
		return "sqlserver"
	default:
		return ""
	}
}

func (r transferRequest) transferEngine() (string, error) {
	engine := transferNormalizeEngine(r.Engine)
	if engine == "" {
		return "", errors.New("choose MySQL, PostgreSQL, or SQL Server for Data Transfer")
	}
	return engine, nil
}

func transferParam(engine string, index int) string {
	switch engine {
	case "postgresql":
		return "$" + strconv.Itoa(index)
	case "sqlserver":
		return "@p" + strconv.Itoa(index)
	default:
		return "?"
	}
}

func transferParams(engine string, count int) string {
	parts := make([]string, count)
	for i := range parts {
		parts[i] = transferParam(engine, i+1)
	}
	return strings.Join(parts, ",")
}

func transferQuoteIdent(engine, name string) string {
	switch engine {
	case "mysql":
		return quoteReportIdentifier("mysql", name)
	case "sqlserver":
		return "[" + strings.ReplaceAll(name, "]", "]]") + "]"
	default:
		return quoteReportIdentifier("postgresql", name)
	}
}

func transferIsDuplicate(engine string, err error) bool {
	if err == nil {
		return false
	}
	switch engine {
	case "mysql":
		var duplicate *mysql.MySQLError
		return errors.As(err, &duplicate) && duplicate.Number == 1062
	case "postgresql":
		var pgErr *pgconn.PgError
		return errors.As(err, &pgErr) && pgErr.Code == "23505"
	case "sqlserver":
		var sqlErr mssql.Error
		return errors.As(err, &sqlErr) && (sqlErr.Number == 2627 || sqlErr.Number == 2601)
	default:
		return false
	}
}

func transferOpenDB(engine string, config connection) (*sql.DB, error) {
	switch engine {
	case "mysql":
		return openRelational(inspection{Engine: "mysql", Config: config})
	case "postgresql":
		port := config.Port
		if port == "" {
			port = "5432"
		}
		number, err := strconv.ParseUint(port, 10, 16)
		if err != nil || number == 0 || config.Host == "" || config.Database == "" || config.User == "" {
			return nil, errors.New("invalid connection parameters")
		}
		uri := &url.URL{Scheme: "postgresql", User: url.UserPassword(config.User, config.Password), Host: net.JoinHostPort(config.Host, port), Path: "/" + config.Database}
		params := url.Values{"connect_timeout": {"5"}, "sslmode": {"disable"}}
		if config.UseTLS() {
			params.Set("sslmode", "verify-full")
		}
		uri.RawQuery = params.Encode()
		pgConfig, err := pgx.ParseConfig(uri.String())
		if err != nil {
			return nil, err
		}
		schema := strings.TrimSpace(config.Namespace)
		if schema == "" {
			schema = "public"
		}
		pgConfig.RuntimeParams["search_path"] = quoteReportIdentifier("postgresql", schema) + ",pg_catalog"
		pgConfig.RuntimeParams["statement_timeout"] = "0"
		pgConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
		return stdlib.OpenDB(*pgConfig), nil
	case "sqlserver":
		return openCatalogVectorSQL(inspection{Engine: "sqlserver", Config: config})
	default:
		return nil, errors.New("unsupported transfer engine")
	}
}

func transferConnectionFor(ctx context.Context, engine string, config connection) (*sql.Conn, func(), error) {
	db, err := transferOpenDB(engine, config)
	if err != nil {
		return nil, nil, err
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		db.Close()
		return nil, nil, err
	}
	closeConn := func() { conn.Close(); db.Close() }
	switch engine {
	case "mysql":
		if _, err := conn.ExecContext(ctx, "SET SESSION time_zone = '+00:00'"); err != nil {
			closeConn()
			return nil, nil, err
		}
	case "postgresql":
		if _, err := conn.ExecContext(ctx, "SET TIME ZONE 'UTC'"); err != nil {
			closeConn()
			return nil, nil, err
		}
	case "sqlserver":
		if _, err := conn.ExecContext(ctx, "SET TRANSACTION ISOLATION LEVEL READ COMMITTED"); err != nil {
			closeConn()
			return nil, nil, err
		}
	}
	return conn, closeConn, nil
}

func transferSchemaName(engine string, config connection) string {
	switch engine {
	case "postgresql":
		if config.Namespace != "" {
			return config.Namespace
		}
		return "public"
	case "sqlserver":
		if config.Namespace != "" {
			return config.Namespace
		}
		return "dbo"
	default:
		return config.Database
	}
}

func transferTableNamesFor(ctx context.Context, engine string, conn *sql.Conn, config connection) ([]string, error) {
	var query string
	var args []any
	switch engine {
	case "mysql":
		query = "SELECT TABLE_NAME FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND ENGINE = 'InnoDB' ORDER BY TABLE_NAME LIMIT 2001"
	case "postgresql":
		query = `SELECT c.relname FROM pg_catalog.pg_class c
 JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
 WHERE n.nspname = $1 AND c.relkind = 'r' AND NOT c.relispartition
 ORDER BY c.relname LIMIT 2001`
		args = append(args, transferSchemaName(engine, config))
	case "sqlserver":
		query = `SELECT TOP (2001) t.name FROM sys.tables t
 INNER JOIN sys.schemas s ON s.schema_id = t.schema_id
 WHERE s.name = @p1 AND t.is_ms_shipped = 0
 ORDER BY t.name`
		args = append(args, transferSchemaName(engine, config))
	default:
		return nil, errors.New("unsupported transfer engine")
	}
	result, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, transferSQLFailure("Could not list tables", err)
	}
	defer result.Close()
	names := []string{}
	for result.Next() {
		var name string
		if err := result.Scan(&name); err != nil {
			return nil, transferSQLFailure("Could not read table name", err)
		}
		names = append(names, name)
	}
	if len(names) > 2000 {
		return nil, errors.New("this database has more than 2,000 transferable tables")
	}
	return names, transferOptionalError("Could not finish listing tables", result.Err())
}

func transferTimestampsFor(ctx context.Context, engine string, conn *sql.Conn, config connection) (map[string][]string, error) {
	var query string
	var args []any
	switch engine {
	case "mysql":
		query = "SELECT TABLE_NAME, COLUMN_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND DATA_TYPE IN ('datetime','timestamp') AND IS_NULLABLE = 'NO' ORDER BY TABLE_NAME, ORDINAL_POSITION LIMIT 10000"
	case "postgresql":
		query = `SELECT c.relname, a.attname FROM pg_catalog.pg_attribute a
 JOIN pg_catalog.pg_class c ON c.oid = a.attrelid
 JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
 JOIN pg_catalog.pg_type t ON t.oid = a.atttypid
 WHERE n.nspname = $1 AND c.relkind = 'r' AND a.attnum > 0 AND NOT a.attisdropped
 AND a.attnotnull AND t.typname IN ('timestamp','timestamptz','date')
 ORDER BY c.relname, a.attnum LIMIT 10000`
		args = append(args, transferSchemaName(engine, config))
	case "sqlserver":
		query = `SELECT TOP (10000) t.name, c.name FROM sys.columns c
 INNER JOIN sys.tables t ON t.object_id = c.object_id
 INNER JOIN sys.schemas s ON s.schema_id = t.schema_id
 INNER JOIN sys.types ty ON ty.user_type_id = c.user_type_id
 WHERE s.name = @p1 AND c.is_nullable = 0 AND ty.name IN ('datetime','datetime2','smalldatetime','date','datetimeoffset')
 ORDER BY t.name, c.column_id`
		args = append(args, transferSchemaName(engine, config))
	default:
		return nil, errors.New("unsupported transfer engine")
	}
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, transferSQLFailure("Could not list timestamp columns", err)
	}
	defer rows.Close()
	fields := map[string][]string{}
	for rows.Next() {
		var table, column string
		if err := rows.Scan(&table, &column); err != nil {
			return nil, transferSQLFailure("Could not read timestamp columns", err)
		}
		fields[table] = append(fields[table], column)
	}
	return fields, transferOptionalError("Could not finish listing timestamp columns", rows.Err())
}

func readTransferSchemaFor(ctx context.Context, engine string, conn *sql.Conn, config connection, table string) (transferSchema, error) {
	var schema transferSchema
	switch engine {
	case "mysql":
		return readTransferSchemaMySQL(ctx, conn, table)
	case "postgresql":
		return readTransferSchemaPostgres(ctx, conn, transferSchemaName(engine, config), table)
	case "sqlserver":
		return readTransferSchemaSQLServer(ctx, conn, transferSchemaName(engine, config), table)
	default:
		return schema, errors.New("unsupported transfer engine")
	}
}

func readTransferSchemaMySQL(ctx context.Context, conn *sql.Conn, table string) (transferSchema, error) {
	var schema transferSchema
	err := conn.QueryRowContext(ctx, "SELECT ENGINE FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND BINARY TABLE_NAME = ? AND ENGINE = 'InnoDB'", table).Scan(&schema.Engine)
	if errors.Is(err, sql.ErrNoRows) {
		return schema, errors.New("table is missing or is not an InnoDB table")
	}
	if err != nil {
		return schema, transferSQLFailure("Could not inspect the table", err)
	}
	result, err := conn.QueryContext(ctx, `SELECT COLUMN_NAME,COLUMN_TYPE,DATA_TYPE,COALESCE(COLLATION_NAME,''),EXTRA,IS_NULLABLE = 'YES'
 FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = DATABASE() AND BINARY TABLE_NAME = ? ORDER BY ORDINAL_POSITION`, table)
	if err != nil {
		return schema, transferSQLFailure("Could not inspect the columns", err)
	}
	defer result.Close()
	for result.Next() {
		var col transferColumn
		if err := result.Scan(&col.Name, &col.Type, &col.DataType, &col.Collation, &col.Extra, &col.Nullable); err != nil {
			return schema, transferSQLFailure("Could not read column metadata", err)
		}
		schema.Columns = append(schema.Columns, col)
	}
	if err := result.Err(); err != nil {
		return schema, transferSQLFailure("Could not finish inspecting columns", err)
	}
	result.Close()
	result, err = conn.QueryContext(ctx, `SELECT COLUMN_NAME FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = DATABASE()
 AND BINARY TABLE_NAME = ? AND INDEX_NAME = 'PRIMARY' ORDER BY SEQ_IN_INDEX`, table)
	if err != nil {
		return schema, transferSQLFailure("Could not inspect the primary key", err)
	}
	defer result.Close()
	for result.Next() {
		var name string
		if err := result.Scan(&name); err != nil {
			return schema, transferSQLFailure("Could not read the primary key", err)
		}
		schema.Key = append(schema.Key, name)
	}
	return schema, transferOptionalError("Could not finish inspecting the primary key", result.Err())
}

func readTransferSchemaPostgres(ctx context.Context, conn *sql.Conn, schemaName, table string) (transferSchema, error) {
	var schema transferSchema
	var oid sql.NullInt64
	err := conn.QueryRowContext(ctx, `SELECT c.oid FROM pg_catalog.pg_class c
 JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
 WHERE n.nspname = $1 AND c.relname = $2 AND c.relkind = 'r'`, schemaName, table).Scan(&oid)
	if errors.Is(err, sql.ErrNoRows) || !oid.Valid {
		return schema, errors.New("table is missing or is not a base table")
	}
	if err != nil {
		return schema, transferSQLFailure("Could not inspect the table", err)
	}
	schema.Engine = "postgresql"
	result, err := conn.QueryContext(ctx, `SELECT a.attname,
 format_type(a.atttypid, a.atttypmod),
 t.typname,
 COALESCE(coll.collname, ''),
 CASE WHEN a.attgenerated = 's' THEN 'STORED GENERATED' WHEN a.attgenerated = 'v' THEN 'VIRTUAL GENERATED' ELSE '' END,
 NOT a.attnotnull
 FROM pg_catalog.pg_attribute a
 JOIN pg_catalog.pg_type t ON t.oid = a.atttypid
 LEFT JOIN pg_catalog.pg_collation coll ON coll.oid = a.attcollation
 WHERE a.attrelid = $1 AND a.attnum > 0 AND NOT a.attisdropped
 ORDER BY a.attnum`, oid.Int64)
	if err != nil {
		return schema, transferSQLFailure("Could not inspect the columns", err)
	}
	defer result.Close()
	for result.Next() {
		var col transferColumn
		if err := result.Scan(&col.Name, &col.Type, &col.DataType, &col.Collation, &col.Extra, &col.Nullable); err != nil {
			return schema, transferSQLFailure("Could not read column metadata", err)
		}
		schema.Columns = append(schema.Columns, col)
	}
	if err := result.Err(); err != nil {
		return schema, transferSQLFailure("Could not finish inspecting columns", err)
	}
	result.Close()
	result, err = conn.QueryContext(ctx, `SELECT a.attname
 FROM pg_catalog.pg_index i
 JOIN LATERAL unnest(i.indkey) WITH ORDINALITY AS k(attnum, ord) ON true
 JOIN pg_catalog.pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum
 WHERE i.indrelid = $1 AND i.indisprimary
 ORDER BY k.ord`, oid.Int64)
	if err != nil {
		return schema, transferSQLFailure("Could not inspect the primary key", err)
	}
	defer result.Close()
	for result.Next() {
		var name string
		if err := result.Scan(&name); err != nil {
			return schema, transferSQLFailure("Could not read the primary key", err)
		}
		schema.Key = append(schema.Key, name)
	}
	return schema, transferOptionalError("Could not finish inspecting the primary key", result.Err())
}

func readTransferSchemaSQLServer(ctx context.Context, conn *sql.Conn, schemaName, table string) (transferSchema, error) {
	var schema transferSchema
	var objectID sql.NullInt64
	err := conn.QueryRowContext(ctx, `SELECT t.object_id FROM sys.tables t
 INNER JOIN sys.schemas s ON s.schema_id = t.schema_id
 WHERE s.name = @p1 AND t.name = @p2 AND t.is_ms_shipped = 0`, schemaName, table).Scan(&objectID)
	if errors.Is(err, sql.ErrNoRows) || !objectID.Valid {
		return schema, errors.New("table is missing or is not a user table")
	}
	if err != nil {
		return schema, transferSQLFailure("Could not inspect the table", err)
	}
	schema.Engine = "sqlserver"
	result, err := conn.QueryContext(ctx, `SELECT c.name,
 TYPE_NAME(c.user_type_id) + CASE WHEN c.max_length > 0 AND TYPE_NAME(c.user_type_id) IN ('varchar','nvarchar','char','nchar','varbinary')
  THEN '(' + CASE WHEN c.max_length < 0 THEN 'max' ELSE CAST(c.max_length AS varchar(12)) END + ')' ELSE '' END,
 TYPE_NAME(c.user_type_id),
 ISNULL(coll.name, ''),
 CASE WHEN c.is_computed = 1 THEN 'STORED GENERATED' ELSE '' END,
 c.is_nullable
 FROM sys.columns c
 LEFT JOIN sys.collations coll ON coll.collation_id = c.collation_id
 WHERE c.object_id = @p1
 ORDER BY c.column_id`, objectID.Int64)
	if err != nil {
		return schema, transferSQLFailure("Could not inspect the columns", err)
	}
	defer result.Close()
	for result.Next() {
		var col transferColumn
		if err := result.Scan(&col.Name, &col.Type, &col.DataType, &col.Collation, &col.Extra, &col.Nullable); err != nil {
			return schema, transferSQLFailure("Could not read column metadata", err)
		}
		schema.Columns = append(schema.Columns, col)
	}
	if err := result.Err(); err != nil {
		return schema, transferSQLFailure("Could not finish inspecting columns", err)
	}
	result.Close()
	result, err = conn.QueryContext(ctx, `SELECT c.name FROM sys.index_columns ic
 INNER JOIN sys.indexes i ON i.object_id = ic.object_id AND i.index_id = ic.index_id
 INNER JOIN sys.columns c ON c.object_id = ic.object_id AND c.column_id = ic.column_id
 WHERE ic.object_id = @p1 AND i.is_primary_key = 1
 ORDER BY ic.key_ordinal`, objectID.Int64)
	if err != nil {
		return schema, transferSQLFailure("Could not inspect the primary key", err)
	}
	defer result.Close()
	for result.Next() {
		var name string
		if err := result.Scan(&name); err != nil {
			return schema, transferSQLFailure("Could not read the primary key", err)
		}
		schema.Key = append(schema.Key, name)
	}
	return schema, transferOptionalError("Could not finish inspecting the primary key", result.Err())
}

func transferVerifyEndpoints(ctx context.Context, engine string, source, target *sql.Conn, sourceCfg, targetCfg connection) error {
	var a, b, sourceDB, targetDB string
	var err error
	switch engine {
	case "mysql":
		err = source.QueryRowContext(ctx, "SELECT @@server_uuid, DATABASE()").Scan(&a, &sourceDB)
		if err == nil {
			err = target.QueryRowContext(ctx, "SELECT @@server_uuid, DATABASE()").Scan(&b, &targetDB)
		}
	case "postgresql":
		err = source.QueryRowContext(ctx, "SELECT system_identifier::text, current_database() FROM pg_catalog.pg_control_system()").Scan(&a, &sourceDB)
		if err == nil {
			err = target.QueryRowContext(ctx, "SELECT system_identifier::text, current_database() FROM pg_catalog.pg_control_system()").Scan(&b, &targetDB)
		}
		if err == nil {
			sourceDB += "/" + transferSchemaName(engine, sourceCfg)
			targetDB += "/" + transferSchemaName(engine, targetCfg)
		}
	case "sqlserver":
		err = source.QueryRowContext(ctx, "SELECT CONVERT(varchar(64), SERVERPROPERTY('ServerName')), DB_NAME()").Scan(&a, &sourceDB)
		if err == nil {
			err = target.QueryRowContext(ctx, "SELECT CONVERT(varchar(64), SERVERPROPERTY('ServerName')), DB_NAME()").Scan(&b, &targetDB)
		}
		if err == nil {
			sourceDB += "/" + transferSchemaName(engine, sourceCfg)
			targetDB += "/" + transferSchemaName(engine, targetCfg)
		}
	default:
		return errors.New("unsupported transfer engine")
	}
	if err != nil {
		return transferSQLFailure("Could not verify the transfer endpoints", err)
	}
	if a == b && sourceDB == targetDB {
		return errors.New("choose a different destination database")
	}
	return nil
}

func transferPrepareDestination(ctx context.Context, engine string, target *sql.Conn) error {
	switch engine {
	case "mysql":
		_, err := target.ExecContext(ctx, `SET SESSION sql_mode = CONCAT_WS(',', NULLIF(@@SESSION.sql_mode,''), 'STRICT_ALL_TABLES', 'NO_AUTO_VALUE_ON_ZERO'),
		SESSION foreign_key_checks = 1, SESSION unique_checks = 1`)
		if err != nil {
			return transferSQLFailure("Could not set the destination SQL write mode", err)
		}
	case "postgresql":
		if _, err := target.ExecContext(ctx, "SET SESSION CHARACTERISTICS AS TRANSACTION ISOLATION LEVEL READ COMMITTED"); err != nil {
			return transferSQLFailure("Could not set the destination write mode", err)
		}
	case "sqlserver":
		if _, err := target.ExecContext(ctx, "SET XACT_ABORT ON"); err != nil {
			return transferSQLFailure("Could not set the destination write mode", err)
		}
	}
	return nil
}

func transferSampleCast(engine, quoted string) string {
	switch engine {
	case "mysql":
		return "LEFT(CAST(" + quoted + " AS BINARY),120)"
	case "postgresql":
		return "LEFT(CAST(" + quoted + " AS text),120)"
	case "sqlserver":
		return "LEFT(CONVERT(nvarchar(120), " + quoted + "),120)"
	default:
		return quoted
	}
}

func transferTimestampOK(engine string, col transferColumn) bool {
	if col.Nullable {
		return false
	}
	kind := strings.ToLower(col.DataType)
	switch engine {
	case "mysql":
		return kind == "timestamp" || kind == "datetime"
	case "postgresql":
		return kind == "timestamp" || kind == "timestamptz" || kind == "date" || strings.HasPrefix(kind, "timestamp")
	case "sqlserver":
		switch kind {
		case "datetime", "datetime2", "smalldatetime", "date", "datetimeoffset":
			return true
		}
	}
	return false
}

func transferUnsupportedType(engine, dataType string) bool {
	kind := strings.ToLower(dataType)
	switch engine {
	case "mysql":
		switch kind {
		case "geometry", "point", "linestring", "polygon", "multipoint", "multilinestring", "multipolygon", "geometrycollection", "vector":
			return true
		}
	case "postgresql":
		if strings.HasPrefix(kind, "_") || strings.HasSuffix(kind, "[]") {
			return true
		}
		switch kind {
		case "bytea", "json", "jsonb", "xml", "point", "line", "lseg", "box", "path", "polygon", "circle", "tsvector", "tsquery", "txid_snapshot", "pg_lsn":
			return true
		}
	case "sqlserver":
		switch kind {
		case "geography", "geometry", "hierarchyid", "image", "sql_variant", "xml", "timestamp", "rowversion":
			return true
		}
	}
	return false
}

func transferQualifiedTable(engine string, config connection, table string) string {
	schema := transferSchemaName(engine, config)
	switch engine {
	case "mysql":
		return transferQuoteIdent(engine, table)
	default:
		return transferQuoteIdent(engine, schema) + "." + transferQuoteIdent(engine, table)
	}
}

func transferLimitClause(engine string, limit int) string {
	switch engine {
	case "sqlserver":
		return " OFFSET 0 ROWS FETCH NEXT " + strconv.Itoa(limit) + " ROWS ONLY"
	default:
		return " LIMIT " + strconv.Itoa(limit)
	}
}

func transferSelectFor(engine string, plan transferPlan, config connection, fields []string, since string, cursor []any, limit int) (string, []any) {
	keys := make([]string, len(plan.Source.Key))
	for i, name := range plan.Source.Key {
		keys[i] = transferQuoteIdent(engine, name)
	}
	clause := []string{}
	args := []any{}
	next := 1
	if since != "" {
		clause = append(clause, transferQuoteIdent(engine, plan.Mapping.Timestamp)+" >= "+transferParam(engine, next))
		args = append(args, since)
		next++
	}
	if len(cursor) > 0 {
		if len(keys) == 1 {
			clause = append(clause, keys[0]+" > "+transferParam(engine, next))
			args = append(args, cursor...)
			next++
		} else {
			placeholders := make([]string, len(keys))
			for i := range keys {
				placeholders[i] = transferParam(engine, next)
				next++
			}
			clause = append(clause, "("+strings.Join(keys, ",")+") > ("+strings.Join(placeholders, ",")+")")
			args = append(args, cursor...)
		}
	}
	query := "SELECT " + strings.Join(fields, ",") + " FROM " + transferQualifiedTable(engine, config, plan.Mapping.Source)
	if engine == "sqlserver" {
		query = "SELECT " + strings.Join(fields, ",") + " FROM " + transferQualifiedTable(engine, config, plan.Mapping.Source)
	}
	if len(clause) > 0 {
		query += " WHERE " + strings.Join(clause, " AND ")
	}
	query += " ORDER BY " + strings.Join(keys, ",") + transferLimitClause(engine, limit)
	return query, args
}

func transferDefaultPort(engine string) string {
	switch engine {
	case "postgresql":
		return "5432"
	case "sqlserver":
		return "1433"
	default:
		return "3306"
	}
}

func transferEngineLabel(engine string) string {
	switch engine {
	case "postgresql":
		return "PostgreSQL"
	case "sqlserver":
		return "SQL Server"
	default:
		return "MySQL"
	}
}

func transferCursorValueFor(engine string, column transferColumn, value []byte) (any, error) {
	if value == nil {
		return nil, nil
	}
	switch column.DataType {
	case "tinyint", "smallint", "mediumint", "int", "bigint", "year", "int2", "int4", "int8", "integer", "smallserial", "serial", "bigserial":
		if strings.Contains(column.Type, "unsigned") || column.DataType == "year" {
			return strconv.ParseUint(string(value), 10, 64)
		}
		return strconv.ParseInt(string(value), 10, 64)
	default:
		return value, nil
	}
}

func transferSQLFailureMsg(action string, err error) error {
	var dbError *mysql.MySQLError
	if errors.As(err, &dbError) {
		return fmt.Errorf("%s (MySQL error %d)", action, dbError.Number)
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return fmt.Errorf("%s (PostgreSQL %s)", action, pgErr.Code)
	}
	var sqlErr mssql.Error
	if errors.As(err, &sqlErr) {
		return fmt.Errorf("%s (SQL Server error %d)", action, sqlErr.Number)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%s: operation timed out or was interrupted", action)
	}
	return errors.New(action)
}
