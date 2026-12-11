package analyzer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func catalogField(name, label string) connectionField {
	return connectionField{Name: name, Label: label, Required: true}
}

func catalogSecret(label string, required bool) connectionField {
	return connectionField{Name: "password", Label: label, Type: "password", Required: required}
}

func catalogAPIConnector(id, label, category, port string, fields ...connectionField) connector {
	if port != "" {
		fields = append([]connectionField{
			catalogField("host", "API host"),
			{Name: "port", Label: "API port", Type: "number", Default: port, Required: true},
			{Name: "tls", Label: "Use verified HTTPS", Type: "checkbox", Default: "on"},
		}, fields...)
	}
	return connector{ID: id, Label: label, Category: category, Mode: "metadata", Fields: fields, inspect: inspectCatalogAPI}
}

var catalogResourceName = regexp.MustCompile(`^[a-zA-Z0-9_().-]{1,255}$`)
var statementHandle = regexp.MustCompile(`^[a-zA-Z0-9-]{1,128}$`)

type catalogAPIRequest struct {
	endpoint   url.URL
	body       any
	auth       string
	user       string
	secret     string
	apiVersion string
}

func buildCatalogAPI(input inspection) (catalogAPIRequest, error) {
	c := input.Config
	req := catalogAPIRequest{endpoint: url.URL{Scheme: "https"}, secret: c.Password}
	limit := strconv.Itoa(catalogPreviewLimit)
	query := url.Values{}
	switch input.Engine {
	case "bigquery", "firestore", "pinecone":
	default:
		address, err := catalogNetworkAddress(c)
		if err != nil {
			return req, err
		}
		req.endpoint.Host = address
		if !c.UseTLS() {
			req.endpoint.Scheme = "http"
		}
	}
	switch input.Engine {
	case "bigquery", "firestore":
		if !catalogResourceName.MatchString(c.Database) || !catalogResourceName.MatchString(c.Namespace) || c.Password == "" {
			return req, errors.New("enter a project, dataset or database, and Google OAuth access token")
		}
		req.auth = "Bearer"
		if input.Engine == "bigquery" {
			req.endpoint.Host = "bigquery.googleapis.com"
			req.endpoint.Path = "/bigquery/v2/projects/" + c.Database + "/datasets/" + c.Namespace + "/tables"
			query.Set("maxResults", limit)
		} else {
			req.endpoint.Host = "firestore.googleapis.com"
			req.endpoint.Path = "/v1/projects/" + c.Database + "/databases/" + c.Namespace + "/documents:listCollectionIds"
			req.body = map[string]int{"pageSize": catalogPreviewLimit}
		}
	case "pinecone":
		if c.Password == "" || strings.TrimSpace(c.Database) == "" {
			return req, errors.New("enter a Pinecone project label and API key")
		}
		req.endpoint.Host, req.endpoint.Path = "api.pinecone.io", "/indexes"
		req.auth, req.apiVersion = "Api-Key", "2025-10"
	case "hbase":
		req.endpoint.Path = "/"
		req.user = c.User
		if c.Password != "" && c.User == "" {
			req.auth = "Bearer"
		}
	case "clickhouse":
		if c.Database == "" {
			return req, errors.New("enter a ClickHouse database")
		}
		req.endpoint.Path = "/"
		query.Set("database", c.Database)
		query.Set("readonly", "1")
		query.Set("query", "SELECT name, engine FROM system.tables WHERE database = currentDatabase() ORDER BY name LIMIT "+limit+" FORMAT JSON")
		req.user = c.User
	case "snowflake":
		host := strings.ToLower(c.Host)
		if (!strings.HasSuffix(host, ".snowflakecomputing.com") && !strings.HasSuffix(host, ".snowflakecomputing.cn")) ||
			!c.UseTLS() || c.Port != "443" || c.Database == "" || c.Namespace == "" || c.Password == "" {
			return req, errors.New("enter a Snowflake account host, warehouse, database, schema, and OAuth token")
		}
		req.endpoint.Path = "/api/v2/statements"
		query.Set("async", "true")
		req.auth = "OAUTH"
		statement := map[string]any{
			"statement": "SELECT TABLE_NAME, TABLE_TYPE FROM INFORMATION_SCHEMA.TABLES WHERE TABLE_SCHEMA = CURRENT_SCHEMA() ORDER BY TABLE_NAME LIMIT " + limit,
			"database":  c.Database, "schema": c.Namespace, "timeout": 15,
		}
		if c.User != "" {
			statement["warehouse"] = c.User
		}
		req.body = statement
	case "neo4j", "arangodb":
		if !catalogResourceName.MatchString(c.Database) {
			return req, errors.New("enter a valid database name")
		}
		req.user = c.User
		if c.User == "" && c.Password != "" {
			req.auth = "Bearer"
		}
		if input.Engine == "neo4j" {
			req.endpoint.Path = "/db/" + c.Database + "/query/v2"
			req.body = map[string]string{"statement": "CALL db.labels() YIELD label RETURN label ORDER BY label LIMIT " + limit}
		} else {
			req.endpoint.Path = "/_db/" + c.Database + "/_api/collection"
			query.Set("excludeSystem", "true")
		}
	case "influxdb":
		if c.Password == "" {
			return req, errors.New("enter an InfluxDB token")
		}
		req.endpoint.Path = "/api/v2/buckets"
		req.auth = "Token"
		if c.Namespace != "" {
			query.Set("org", c.Namespace)
		}
		query.Set("limit", "100")
	case "milvus":
		req.endpoint.Path = "/v2/vectordb/collections/list"
		req.body = map[string]string{"dbName": c.Database}
		req.auth = "Bearer"
	default:
		return req, errors.New("unknown API catalog connector")
	}
	req.endpoint.RawQuery = query.Encode()
	return req, nil
}

func runCatalogAPI(ctx context.Context, spec catalogAPIRequest) ([]byte, int, error) {
	method := http.MethodGet
	var body io.Reader
	if spec.body != nil {
		data, err := json.Marshal(spec.body)
		if err != nil {
			return nil, 0, err
		}
		body, method = bytes.NewReader(data), http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, spec.endpoint.String(), body)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/json")
	if spec.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	switch {
	case spec.user != "":
		req.SetBasicAuth(spec.user, spec.secret)
	case spec.auth == "Api-Key":
		req.Header.Set("Api-Key", spec.secret)
		req.Header.Set("X-Pinecone-API-Version", spec.apiVersion)
	case spec.auth == "OAUTH":
		req.Header.Set("X-Snowflake-Authorization-Token-Type", "OAUTH")
		req.Header.Set("Authorization", "Bearer "+spec.secret)
	case spec.auth != "" && spec.secret != "":
		req.Header.Set("Authorization", spec.auth+" "+spec.secret)
	}
	reply, err := metadataHTTPClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer reply.Body.Close()
	if reply.StatusCode != http.StatusOK && reply.StatusCode != http.StatusAccepted {
		return nil, reply.StatusCode, errors.New("the catalog endpoint rejected the request")
	}
	const maxResponse = 2 << 20
	data, err := io.ReadAll(io.LimitReader(reply.Body, maxResponse+1))
	if err != nil || len(data) > maxResponse {
		return nil, 0, errors.New("catalog response exceeded the preview limit")
	}
	return data, reply.StatusCode, nil
}

func inspectCatalogAPI(ctx context.Context, input inspection) (string, []object, error) {
	spec, err := buildCatalogAPI(input)
	if err != nil {
		return "", nil, err
	}
	data, status, err := runCatalogAPI(ctx, spec)
	if err != nil {
		return "", nil, err
	}
	if status == http.StatusAccepted && input.Engine == "snowflake" {
		var pending struct{ StatementHandle string }
		if json.Unmarshal(data, &pending) != nil || !statementHandle.MatchString(pending.StatementHandle) {
			return "", nil, errors.New("Snowflake did not return a statement handle")
		}
		spec.endpoint.Path += "/" + pending.StatementHandle
		spec.endpoint.RawQuery = ""
		spec.body = nil
		for attempt := 0; status == http.StatusAccepted && attempt < 20; attempt++ {
			select {
			case <-time.After(750 * time.Millisecond):
			case <-ctx.Done():
				return "", nil, ctx.Err()
			}
			data, status, err = runCatalogAPI(ctx, spec)
			if err != nil {
				return "", nil, err
			}
		}
	}
	if status != http.StatusOK && !(input.Engine == "neo4j" && status == http.StatusAccepted) {
		return "", nil, errors.New("the catalog request is still pending")
	}
	name := input.Config.Database
	if input.Engine == "bigquery" || input.Engine == "firestore" || input.Engine == "snowflake" {
		name += " / " + input.Config.Namespace
	}
	if name == "" {
		name = spec.endpoint.Hostname()
	}
	objects, err := decodeCatalogAPI(input.Engine, data)
	return name, objects, err
}

func decodeCatalogAPI(engine string, data []byte) ([]object, error) {
	type named struct{ Name string }
	var names []string
	kind := ""
	switch engine {
	case "bigquery":
		var payload struct {
			Tables []struct {
				TableReference struct{ TableID string }
				Type           string
			}
		}
		if err := json.Unmarshal(data, &payload); err != nil {
			return nil, err
		}
		objects := make([]object, 0, min(len(payload.Tables), catalogPreviewLimit))
		for _, table := range payload.Tables[:min(len(payload.Tables), catalogPreviewLimit)] {
			if table.TableReference.TableID != "" {
				objects = append(objects, newObject(table.TableReference.TableID, catalogObjectKind(table.Type)))
			}
		}
		return objects, nil
	case "firestore":
		var payload struct{ CollectionIDs []string }
		if err := json.Unmarshal(data, &payload); err != nil {
			return nil, err
		}
		names, kind = payload.CollectionIDs, "collection"
	case "hbase", "pinecone", "arangodb", "influxdb", "clickhouse":
		var payload struct {
			Table   []named
			Indexes []named
			Result  []named
			Buckets []named
			Data    []struct{ Name, Engine string }
			Error   json.RawMessage
		}
		if err := json.Unmarshal(data, &payload); err != nil {
			return nil, err
		}
		var list []named
		switch engine {
		case "hbase":
			list, kind = payload.Table, "table"
		case "pinecone":
			list, kind = payload.Indexes, "vector index"
		case "arangodb":
			if string(payload.Error) == "true" {
				return nil, errors.New("ArangoDB returned a catalog error")
			}
			list, kind = payload.Result, "collection"
		case "influxdb":
			list, kind = payload.Buckets, "bucket"
		case "clickhouse":
			objects := make([]object, 0, min(len(payload.Data), catalogPreviewLimit))
			for _, row := range payload.Data[:min(len(payload.Data), catalogPreviewLimit)] {
				if row.Name == "" {
					continue
				}
				kind := catalogObjectKind(row.Engine)
				if kind != "view" && kind != "materialized view" {
					kind = "table"
				}
				obj := newObject(row.Name, kind)
				obj.Description = row.Engine
				objects = append(objects, obj)
			}
			return objects, nil
		}
		for _, item := range list {
			names = append(names, item.Name)
		}
	case "milvus":
		var payload struct {
			Code *int
			Data []string
		}
		if err := json.Unmarshal(data, &payload); err != nil {
			return nil, err
		}
		if payload.Code == nil || *payload.Code != 0 {
			return nil, errors.New("Milvus returned a catalog error")
		}
		names, kind = payload.Data, "vector collection"
	case "neo4j":
		var payload struct {
			Data   *struct{ Values [][]string }
			Errors []json.RawMessage
		}
		if err := json.Unmarshal(data, &payload); err != nil {
			return nil, err
		}
		if payload.Data == nil || len(payload.Errors) > 0 {
			return nil, errors.New("Neo4j returned a catalog error")
		}
		for _, row := range payload.Data.Values {
			if len(row) == 1 {
				names = append(names, row[0])
			}
		}
		kind = "node label"
	case "snowflake":
		var payload struct {
			Data              [][]string
			ResultSetMetaData json.RawMessage
		}
		if err := json.Unmarshal(data, &payload); err != nil {
			return nil, err
		}
		if len(payload.ResultSetMetaData) == 0 {
			return nil, errors.New("Snowflake returned no result metadata")
		}
		objects := make([]object, 0, min(len(payload.Data), catalogPreviewLimit))
		for _, row := range payload.Data[:min(len(payload.Data), catalogPreviewLimit)] {
			if len(row) == 2 && row[0] != "" {
				objects = append(objects, newObject(row[0], catalogObjectKind(row[1])))
			}
		}
		return objects, nil
	}
	return catalogObjects(names, kind), nil
}
