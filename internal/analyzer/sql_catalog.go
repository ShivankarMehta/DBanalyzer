package analyzer

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

func rows(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]record, error) {
	result, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer result.Close()
	columns, err := result.Columns()
	if err != nil {
		return nil, err
	}
	records := []record{}
	values := make([]any, len(columns))
	destinations := make([]any, len(columns))
	for i := range values {
		destinations[i] = &values[i]
	}
	for result.Next() {
		if err := result.Scan(destinations...); err != nil {
			return nil, err
		}
		item := record{}
		for i, key := range columns {
			if bytes, ok := values[i].([]byte); ok {
				item[key] = string(bytes)
			} else {
				item[key] = values[i]
			}
		}
		records = append(records, item)
	}
	return records, result.Err()
}

func openSQLite(ctx context.Context, request inspection) (string, *sql.DB, error) {
	demo, isDemo := demos[request.Engine]
	name, dsn := demo.Label, ":memory:"
	if !isDemo {
		if request.Config.Path == "" {
			return "", nil, errors.New("missing path")
		}
		absolute, err := filepath.Abs(request.Config.Path)
		if err != nil {
			return "", nil, err
		}
		name = filepath.Base(absolute)
		path := filepath.ToSlash(absolute)
		if filepath.VolumeName(absolute) != "" && !strings.HasPrefix(path, "/") {
			path = "/" + path
		}
		dsn = (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=query_only(ON)&_pragma=trusted_schema(OFF)"}).String()
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return "", nil, err
	}
	db.SetMaxOpenConns(1)
	if isDemo {
		err = seedDemoSQLite(ctx, db, request.Engine)
		if err != nil {
			db.Close()
			return "", nil, err
		}
	}
	if _, err = db.ExecContext(ctx, "PRAGMA trusted_schema = OFF; PRAGMA query_only = ON"); err != nil {
		db.Close()
		return "", nil, err
	}
	return name, db, nil
}

func seedDemoSQLite(ctx context.Context, db *sql.DB, engine string) error {
	if _, err := db.ExecContext(ctx, "PRAGMA foreign_keys = ON"); err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	script, volume, relations, complexity := storeDemoSQL, storeVolumeSQL, storeRelationshipsSQL, storeComplexitySQL
	switch engine {
	case "demo-mysql":
		script, volume, relations, complexity = inventoryDemoSQL, inventoryVolumeSQL, inventoryRelationshipsSQL, inventoryComplexitySQL
	case "demo-postgresql":
		script, volume, relations, complexity = subscriptionDemoSQL, subscriptionVolumeSQL, subscriptionRelationshipsSQL, subscriptionComplexitySQL
	case "demo-mongodb":
		script, volume, relations, complexity = "", eventVolumeSQL, "", eventComplexitySQL
		if err := seedDemoDocuments(ctx, tx); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, script+demoSequenceSQL+volume+relations+complexity+"DROP TABLE temp.demo_sequence;"); err != nil {
		return err
	}
	return tx.Commit()
}

const storeDemoSQL = `
   CREATE TABLE customers (id INTEGER PRIMARY KEY, name TEXT NOT NULL);
   CREATE TABLE products (id INTEGER PRIMARY KEY, name TEXT NOT NULL, price_cents INTEGER NOT NULL);
   CREATE TABLE orders (id INTEGER PRIMARY KEY, customer_id INTEGER NOT NULL REFERENCES customers(id),
                        placed_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP);
   CREATE TABLE order_items (order_id INTEGER REFERENCES orders(id), product_id INTEGER REFERENCES products(id),
                             quantity INTEGER NOT NULL, PRIMARY KEY (order_id, product_id));
   CREATE INDEX orders_customer ON orders(customer_id);
   CREATE VIEW order_totals AS SELECT order_id, SUM(quantity * price_cents) AS total_cents
    FROM order_items JOIN products ON products.id = product_id GROUP BY order_id;
   INSERT INTO customers VALUES (1,'Northwind Trading'),(2,'Central Supply Co'),(3,'West Harbor Retail');
   INSERT INTO products VALUES (1,'Harbor Notebook A5',500),(2,'Metro Gel Pen',200),(3,'Archive Folder Letter',350);
   INSERT INTO orders VALUES (1,1,'2026-01-01'),(2,2,'2026-01-02'),(3,1,'2026-01-03'),(4,3,'2026-01-03');
   INSERT INTO order_items VALUES (1,1,4),(1,2,8),(2,3,10),(3,2,6),(4,1,2);`

func inspectSQLite(ctx context.Context, request inspection) (string, []object, error) {
	name, db, release, err := leaseSQLite(ctx, request)
	if err != nil {
		return "", nil, err
	}
	defer release()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return "", nil, err
	}
	defer tx.Rollback()
	entries, err := rows(ctx, tx, `SELECT name,type FROM main.sqlite_schema
  WHERE type IN ('table','view') AND substr(name,1,7) <> 'sqlite_' ORDER BY type,name`)
	if err != nil {
		return "", nil, err
	}
	objects := []object{}
	for _, entry := range entries {
		obj := newObject(entry["name"].(string), entry["type"].(string))
		obj.Fields, err = rows(ctx, tx, `SELECT name,type,"notnull" AS not_null,pk AS primary_key_position,
   dflt_value AS default_value,hidden FROM pragma_table_xinfo(?, 'main')`, obj.Name)
		if err != nil {
			return "", nil, err
		}
		obj.References, err = rows(ctx, tx, `SELECT id AS constraint_id,seq AS position,"from" AS column_name,
   "table" AS target_table,"to" AS target_column,on_update,on_delete FROM pragma_foreign_key_list(?, 'main')`, obj.Name)
		if err != nil {
			return "", nil, err
		}
		obj.Indexes, err = rows(ctx, tx, `SELECT name,"unique" AS is_unique,origin,partial FROM pragma_index_list(?, 'main')`, obj.Name)
		if err != nil {
			return "", nil, err
		}
		for _, index := range obj.Indexes {
			index["columns"], err = rows(ctx, tx, `SELECT name,seqno AS position,"desc" AS descending
    FROM pragma_index_xinfo(?, 'main') WHERE key=1 ORDER BY seqno`, index["name"])
			if err != nil {
				return "", nil, err
			}
		}
		objects = append(objects, obj)
	}
	return name, objects, nil
}

type sqlCatalogQueries struct{ relations, fields, references, indexes string }

var mysqlQueries = sqlCatalogQueries{
	`SELECT TABLE_NAME AS name, CASE WHEN TABLE_TYPE='VIEW' THEN 'view' ELSE 'table' END AS kind,TABLE_COMMENT AS description
   FROM information_schema.TABLES WHERE TABLE_SCHEMA=? ORDER BY TABLE_NAME`,
	`SELECT TABLE_NAME AS object_name, COLUMN_NAME AS name, COLUMN_TYPE AS type, IS_NULLABLE AS nullable,
   COLUMN_KEY AS column_key, COLUMN_DEFAULT AS default_value, EXTRA AS extra,COLUMN_COMMENT AS description
   FROM information_schema.COLUMNS WHERE TABLE_SCHEMA=? ORDER BY TABLE_NAME,ORDINAL_POSITION`,
	`SELECT TABLE_NAME AS object_name, CONSTRAINT_NAME AS name,COLUMN_NAME AS column_name,
   ORDINAL_POSITION AS position,REFERENCED_TABLE_SCHEMA AS target_schema,
   REFERENCED_TABLE_NAME AS target_table,REFERENCED_COLUMN_NAME AS target_column
   FROM information_schema.KEY_COLUMN_USAGE WHERE TABLE_SCHEMA=? AND REFERENCED_TABLE_NAME IS NOT NULL
   ORDER BY TABLE_NAME,CONSTRAINT_NAME,ORDINAL_POSITION`,
	`SELECT TABLE_NAME AS object_name, INDEX_NAME AS name,COLUMN_NAME AS column_name,
   SEQ_IN_INDEX AS position,NON_UNIQUE=0 AS is_unique,INDEX_TYPE AS type,SUB_PART AS prefix_length
   FROM information_schema.STATISTICS WHERE TABLE_SCHEMA=? ORDER BY TABLE_NAME,INDEX_NAME,SEQ_IN_INDEX`,
}

const postgresRelations = `FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
 WHERE n.nspname=$1 AND c.relkind IN ('r','p','v','m','f') AND has_schema_privilege(n.oid,'USAGE')
 AND (has_table_privilege(c.oid,'SELECT') OR has_any_column_privilege(c.oid,'SELECT'))`
const postgresObjects = `WITH relations AS (SELECT c.oid,c.relname ` + postgresRelations + `) `

var postgresQueries = sqlCatalogQueries{
	`SELECT c.relname AS name,CASE c.relkind WHEN 'v' THEN 'view' WHEN 'm' THEN 'materialized view'
  WHEN 'f' THEN 'foreign table' ELSE 'table' END AS kind,obj_description(c.oid,'pg_class') AS description ` + postgresRelations + ` ORDER BY c.relname`,
	postgresObjects + `SELECT r.relname AS object_name,a.attname AS name,format_type(a.atttypid,a.atttypmod) AS type,
  a.attnotnull AS not_null,pg_get_expr(d.adbin,d.adrelid) AS default_value,
  array_position(p.conkey,a.attnum) AS primary_key_position,col_description(r.oid,a.attnum) AS description FROM relations r
  JOIN pg_attribute a ON a.attrelid=r.oid
  LEFT JOIN pg_attrdef d ON d.adrelid=r.oid AND d.adnum=a.attnum
  LEFT JOIN pg_constraint p ON p.conrelid=r.oid AND p.contype='p'
  WHERE a.attnum>0 AND NOT a.attisdropped AND has_column_privilege(r.oid,a.attnum,'SELECT')
  ORDER BY r.relname,a.attnum`,
	postgresObjects + `SELECT r.relname AS object_name,p.conname AS name,p.contype::text AS type,
  pg_get_constraintdef(p.oid) AS definition,target.relname AS target_table,target_schema.nspname AS target_schema,
  (SELECT json_agg(json_build_array(src.attname,dst.attname) ORDER BY keys.ord)::text
   FROM unnest(p.conkey,p.confkey) WITH ORDINALITY AS keys(srcnum,dstnum,ord)
   JOIN pg_attribute src ON src.attrelid=p.conrelid AND src.attnum=keys.srcnum
   JOIN pg_attribute dst ON dst.attrelid=p.confrelid AND dst.attnum=keys.dstnum) AS column_pairs
  FROM relations r JOIN pg_constraint p ON p.conrelid=r.oid
  LEFT JOIN pg_class target ON target.oid=p.confrelid
  LEFT JOIN pg_namespace target_schema ON target_schema.oid=target.relnamespace
  ORDER BY r.relname,p.conname`,
	postgresObjects + `SELECT r.relname AS object_name,c.relname AS name,i.indisunique AS is_unique,
  pg_get_indexdef(i.indexrelid) AS definition,am.amname AS method,
  i.indpred IS NOT NULL OR NOT i.indisvalid AS partial,
  (SELECT json_agg(json_build_object('name',a.attname) ORDER BY k.ord)::text
   FROM unnest(i.indkey) WITH ORDINALITY AS k(num,ord)
   LEFT JOIN pg_attribute a ON a.attrelid=i.indrelid AND a.attnum=k.num
   WHERE k.ord <= i.indnkeyatts) AS key_columns FROM relations r JOIN pg_index i ON i.indrelid=r.oid
  JOIN pg_class c ON c.oid=i.indexrelid JOIN pg_am am ON am.oid=c.relam ORDER BY r.relname,c.relname`,
}

func openRelational(request inspection) (*sql.DB, error) {
	return openRelationalWithMode(request, false)
}

func openRelationalWithMode(request inspection, inferParameterTypes bool) (*sql.DB, error) {
	c := request.Config
	port := c.Port
	if port == "" {
		port = "3306"
		if request.Engine == "postgresql" {
			port = "5432"
		}
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 || c.Host == "" || c.Database == "" || c.User == "" {
		return nil, errors.New("invalid connection parameters")
	}
	var db *sql.DB
	if request.Engine == "mysql" {
		config := mysql.NewConfig()
		config.User, config.Passwd, config.DBName = c.User, c.Password, c.Database
		config.Net, config.Addr = "tcp", net.JoinHostPort(c.Host, port)
		config.Timeout, config.ReadTimeout, config.WriteTimeout = 5*time.Second, 15*time.Second, 15*time.Second
		if c.UseTLS() {
			config.TLSConfig = "true"
		}
		connector, err := mysql.NewConnector(config)
		if err != nil {
			return nil, err
		}
		db = sql.OpenDB(connector)
	} else {
		uri := &url.URL{Scheme: "postgresql", User: url.UserPassword(c.User, c.Password), Host: net.JoinHostPort(c.Host, port), Path: "/" + c.Database}
		params := url.Values{"connect_timeout": {"5"}, "sslmode": {"disable"}}
		if c.UseTLS() {
			params.Set("sslmode", "verify-full")
		}
		uri.RawQuery = params.Encode()
		config, err := pgx.ParseConfig(uri.String())
		if err != nil {
			return nil, err
		}
		config.RuntimeParams["search_path"] = "pg_catalog"
		config.RuntimeParams["statement_timeout"] = "10000"
		if inferParameterTypes {
			config.DefaultQueryExecMode = pgx.QueryExecModeExec
		}
		db = stdlib.OpenDB(*config)
	}
	return db, nil
}

func inspectSQL(ctx context.Context, request inspection) ([]object, error) {
	db, release, err := leaseSQL(ctx, request)
	if err != nil {
		return nil, err
	}
	defer release()
	namespace, queries := request.Config.Database, mysqlQueries
	if request.Engine == "postgresql" {
		namespace, queries = request.Config.Namespace, postgresQueries
		if namespace == "" {
			namespace = "public"
		}
	}
	opts := &sql.TxOptions{ReadOnly: true}
	if request.Engine == "postgresql" {
		opts.Isolation = sql.LevelRepeatableRead
	}
	tx, err := db.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	relations, err := rows(ctx, tx, queries.relations, namespace)
	if err != nil {
		return nil, err
	}
	objects := make([]object, 0, len(relations))
	positions := make(map[string]int, len(relations))
	for _, entry := range relations {
		obj := newObject(entry["name"].(string), entry["kind"].(string))
		obj.Description, _ = entry["description"].(string)
		if request.Engine == "postgresql" {
			obj.Namespace = namespace
		}
		positions[obj.Name] = len(objects)
		objects = append(objects, obj)
	}
	for _, group := range []struct{ name, query string }{
		{"fields", queries.fields}, {"references", queries.references}, {"indexes", queries.indexes},
	} {
		entries, err := rows(ctx, tx, group.query, namespace)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			position, ok := positions[entry["object_name"].(string)]
			if !ok {
				continue
			}
			delete(entry, "object_name")
			obj := &objects[position]
			switch group.name {
			case "fields":
				obj.Fields = append(obj.Fields, entry)
			case "indexes":
				obj.Indexes = append(obj.Indexes, entry)
			case "references":
				if request.Engine == "postgresql" && entry["type"] != "f" {
					obj.Constraints = append(obj.Constraints, entry)
				} else {
					obj.References = append(obj.References, entry)
				}
			}
		}
	}
	return objects, nil
}
