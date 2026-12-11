package analyzer

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/gocql/gocql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	_ "github.com/microsoft/go-mssqldb"
	goora "github.com/sijms/go-ora/v2"
)

const catalogPreviewLimit = 500

func catalogObjects(names []string, kind string) []object {
	objects := make([]object, 0, min(len(names), catalogPreviewLimit))
	for _, name := range names {
		if name != "" {
			objects = append(objects, newObject(name, kind))
		}
		if len(objects) == catalogPreviewLimit {
			break
		}
	}
	return objects
}

func catalogObjectKind(kind string) string {
	switch strings.ToUpper(kind) {
	case "BASE TABLE", "TABLE", "T":
		return "table"
	case "VIEW", "V":
		return "view"
	case "MATERIALIZED VIEW", "MATERIALIZED_VIEW", "MATERIALIZEDVIEW", "S":
		return "materialized view"
	default:
		return strings.ToLower(kind)
	}
}

func catalogSQLConnector(id, label, category, port, namespace string) connector {
	fields := relationalFields(port, connectionField{Name: "namespace", Label: "Schema", Default: namespace, Required: true})
	return connector{ID: id, Label: label, Category: category, Mode: "metadata", Fields: fields, inspect: inspectCatalogSQL}
}

func catalogNetworkAddress(c connection) (string, error) {
	port, err := strconv.ParseUint(c.Port, 10, 16)
	if err != nil || port == 0 || c.Host == "" || strings.ContainsAny(c.Host, "/?#@ \t\r\n") {
		return "", errors.New("enter a valid host and port")
	}
	return net.JoinHostPort(c.Host, c.Port), nil
}

func openCatalogVectorSQL(input inspection) (*sql.DB, error) {
	c := input.Config
	address, err := catalogNetworkAddress(c)
	if err != nil || c.Database == "" || c.User == "" {
		return nil, errors.New("enter a valid database host, port, name and user")
	}
	switch input.Engine {
	case "sqlserver":
		params := url.Values{"database": {c.Database}, "encrypt": {"true"}, "TrustServerCertificate": {"false"}}
		if !c.UseTLS() {
			params.Set("encrypt", "disable")
		}
		dsn := url.URL{Scheme: "sqlserver", User: url.UserPassword(c.User, c.Password), Host: address, RawQuery: params.Encode()}
		return sql.Open("sqlserver", dsn.String())
	case "oracle":
		options := map[string]string{"CONNECT TIMEOUT": "5"}
		if c.UseTLS() {
			options["SSL"], options["SSL Verify"] = "true", "true"
		}
		port, _ := strconv.Atoi(c.Port)
		return sql.Open("oracle", goora.BuildUrl(c.Host, port, c.Database, c.User, c.Password, options))
	}
	return nil, errors.New("unsupported SQL vector connector")
}

func inspectCatalogSQL(ctx context.Context, input inspection) (string, []object, error) {
	c := input.Config
	if c.Namespace == "" {
		return "", nil, errors.New("enter a schema")
	}
	var db *sql.DB
	var query string
	var err error
	switch input.Engine {
	case "db2":
		db, err = openDb2Catalog(c)
		query = `SELECT TABNAME, TYPE FROM SYSCAT.TABLES
   WHERE TABSCHEMA = ? AND TYPE IN ('T','V','S') ORDER BY TABNAME FETCH FIRST 500 ROWS ONLY`
	default:
		if c.Database == "" || c.User == "" {
			return "", nil, errors.New("enter a database and read-only user")
		}
		address, addressErr := catalogNetworkAddress(c)
		if addressErr != nil {
			return "", nil, addressErr
		}
		credentials := url.UserPassword(c.User, c.Password)
		switch input.Engine {
		case "sqlserver":
			db, err = openCatalogVectorSQL(input)
			query = `SELECT TOP (500) o.name, CASE o.type WHEN 'V' THEN 'VIEW' ELSE 'TABLE' END
    FROM sys.objects o JOIN sys.schemas s ON o.schema_id=s.schema_id
    WHERE s.name=@p1 AND o.type IN ('U','V') ORDER BY o.name`
		case "oracle":
			db, err = openCatalogVectorSQL(input)
			query = `SELECT OBJECT_NAME,OBJECT_TYPE FROM ALL_OBJECTS
    WHERE OWNER = :1 AND OBJECT_TYPE IN ('TABLE','VIEW','MATERIALIZED VIEW')
    ORDER BY OBJECT_NAME FETCH FIRST 500 ROWS ONLY`
		case "redshift":
			params := url.Values{"sslmode": {"verify-full"}, "connect_timeout": {"5"}}
			if !c.UseTLS() {
				params.Set("sslmode", "disable")
			}
			dsn := url.URL{Scheme: "postgresql", User: credentials, Host: address, Path: "/" + c.Database, RawQuery: params.Encode()}
			config, parseErr := pgx.ParseConfig(dsn.String())
			if parseErr != nil {
				return "", nil, parseErr
			}
			config.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
			db = stdlib.OpenDB(*config)
			query = `SELECT table_name, table_type FROM svv_tables WHERE table_schema = $1
    AND table_catalog = current_database() ORDER BY table_name LIMIT 500`
		default:
			return "", nil, errors.New("unknown SQL catalog connector")
		}
	}
	if err != nil {
		return "", nil, err
	}
	defer db.Close()
	queryCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	rows, err := db.QueryContext(queryCtx, query, c.Namespace)
	if err != nil {
		return "", nil, err
	}
	defer rows.Close()
	objects := make([]object, 0)
	for rows.Next() {
		var name, kind string
		if err := rows.Scan(&name, &kind); err != nil {
			return "", nil, err
		}
		objects = append(objects, newObject(strings.TrimSpace(name), catalogObjectKind(kind)))
	}
	database := c.Database
	if input.Engine == "db2" {
		database = c.Path
	}
	return database + " / " + c.Namespace, objects, rows.Err()
}

func cassandraCatalogConnector(id, label string) connector {
	return connector{ID: id, Label: label, Category: "Wide-column", Mode: "metadata",
		Fields: []connectionField{
			{Name: "host", Label: "Contact point", Required: true},
			{Name: "port", Label: "CQL port", Type: "number", Default: "9042", Required: true},
			{Name: "database", Label: "Keyspace", Required: true},
			{Name: "user", Label: "Read-only user (optional)"},
			{Name: "password", Label: "Password", Type: "password"},
			{Name: "tls", Label: "Require verified TLS", Type: "checkbox", Default: "on"},
		}, inspect: inspectCassandraCatalog}
}

func inspectCassandraCatalog(ctx context.Context, input inspection) (string, []object, error) {
	c := input.Config
	if _, err := catalogNetworkAddress(c); err != nil {
		return "", nil, err
	}
	if c.Database == "" {
		return "", nil, errors.New("enter a keyspace")
	}
	cluster := gocql.NewCluster(c.Host)
	cluster.Port, _ = strconv.Atoi(c.Port)
	cluster.Timeout, cluster.ConnectTimeout = 5*time.Second, 5*time.Second
	cluster.DisableInitialHostLookup = true
	cluster.NumConns = 1
	if c.User != "" {
		cluster.Authenticator = gocql.PasswordAuthenticator{Username: c.User, Password: c.Password}
	}
	if c.UseTLS() {
		cluster.SslOpts = &gocql.SslOptions{Config: &tls.Config{MinVersion: tls.VersionTLS12, ServerName: c.Host}, EnableHostVerification: true}
	}
	session, err := cluster.CreateSession()
	if err != nil {
		return "", nil, err
	}
	defer session.Close()
	iter := session.Query("SELECT table_name FROM system_schema.tables WHERE keyspace_name = ? LIMIT 500", c.Database).WithContext(ctx).Iter()
	var names []string
	var name string
	for iter.Scan(&name) {
		names = append(names, name)
	}
	if err := iter.Close(); err != nil {
		return "", nil, err
	}
	return c.Database, catalogObjects(names, "table"), nil
}

func inspectDynamoCatalog(ctx context.Context, input inspection) (string, []object, error) {
	c := input.Config
	if c.Namespace == "" {
		return "", nil, errors.New("enter an AWS region")
	}
	deadline, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	options := []func(*awsconfig.LoadOptions) error{awsconfig.WithRegion(c.Namespace)}
	if c.User != "" {
		options = append(options, awsconfig.WithSharedConfigProfile(c.User))
	}
	config, err := awsconfig.LoadDefaultConfig(deadline, options...)
	if err != nil {
		return "", nil, err
	}
	pager := dynamodb.NewListTablesPaginator(dynamodb.NewFromConfig(config), &dynamodb.ListTablesInput{}, func(o *dynamodb.ListTablesPaginatorOptions) { o.Limit = 100; o.StopOnDuplicateToken = true })
	var names []string
	for len(names) < catalogPreviewLimit && pager.HasMorePages() {
		page, err := pager.NextPage(deadline)
		if err != nil {
			return "", nil, err
		}
		names = append(names, page.TableNames...)
	}
	return c.Namespace, catalogObjects(names, "table"), nil
}

func inspectDuckDBCatalog(ctx context.Context, input inspection) (string, []object, error) {
	path, err := filepath.Abs(input.Config.Path)
	if err != nil || input.Config.Path == "" {
		return "", nil, errors.New("choose an existing DuckDB file")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || strings.HasPrefix(path, "\\\\") {
		return "", nil, errors.New("choose an existing local DuckDB file")
	}
	binary, err := exec.LookPath("duckdb")
	if err != nil {
		return "", nil, errDuckDBCLI
	}
	deadline, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	const query = `SELECT table_schema AS schema_name,table_name,table_type
  FROM information_schema.tables WHERE table_catalog=current_database()
  ORDER BY table_schema,table_name LIMIT 500`
	command := exec.CommandContext(deadline, binary, "-safe", "-no-init", "-no-stdin", "-readonly", "-json", path, "-c", query)
	data, err := command.Output()
	if err != nil {
		return "", nil, err
	}
	if len(strings.TrimSpace(string(data))) == 0 {
		return filepath.Base(path), []object{}, nil
	}
	var tables []struct {
		Schema string `json:"schema_name"`
		Name   string `json:"table_name"`
		Kind   string `json:"table_type"`
	}
	if err := json.Unmarshal(data, &tables); err != nil {
		return "", nil, err
	}
	objects := make([]object, 0, len(tables))
	for _, table := range tables {
		objects = append(objects, newObject(table.Schema+"."+table.Name, catalogObjectKind(table.Kind)))
	}
	return filepath.Base(path), objects, nil
}
