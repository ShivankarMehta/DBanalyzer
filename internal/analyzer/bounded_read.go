package analyzer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"database-analyzer/internal/domain"

	"github.com/gocql/gocql"
	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

var safeReadIdent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

type boundedSample struct {
	Language string   `json:"language"`
	Command  string   `json:"command"`
	Status   string   `json:"status"`
	Note     string   `json:"note,omitempty"`
	Headers  []string `json:"headers,omitempty"`
	Rows     [][]any  `json:"rows,omitempty"`
	Executed bool     `json:"executed"`
}

type boundedReadRequest struct {
	inspection
	Snapshot string `json:"snapshot_id"`
	Object   string `json:"object"`
	Limit    int    `json:"limit"`
}

type crossRead struct {
	Snapshot string   `json:"snapshot"`
	Engine   string   `json:"engine"`
	Database string   `json:"database,omitempty"`
	Object   string   `json:"object,omitempty"`
	Language string   `json:"language"`
	Command  string   `json:"command"`
	Status   string   `json:"status"`
	Note     string   `json:"note,omitempty"`
	Headers  []string `json:"headers,omitempty"`
	Rows     [][]any  `json:"rows,omitempty"`
	Score    int      `json:"score"`
}

func readBounded(ctx context.Context, input inspection, object string, limit int) boundedSample {
	engine := input.ConnectorID
	if engine == "" {
		engine = input.Engine
	}
	language, command := domain.BoundedCommand(engine, object, limit)
	limit = domain.ReadLimit(limit)
	object = strings.TrimSpace(object)
	if object == "" || (!safeReadIdent.MatchString(object) && input.Engine != "mongodb") {
		return previewRead(language, command, "Choose one inspected object name. The capped command was not sent.")
	}
	var headers []string
	var data [][]any
	var err error
	switch input.Engine {
	case "sqlite", "demo", "demo-mysql", "demo-postgresql", "mysql", "postgresql":
		headers, data, err = readBoundedSQL(ctx, input, object, limit)
	case "mongodb":
		headers, data, err = readBoundedMongo(ctx, input, object, limit)
	case "cassandra", "scylladb":
		headers, data, err = readBoundedCQL(ctx, input, object, limit)
	default:
		headers, data, err = readBoundedNative(ctx, input, object, limit)
		if errors.Is(err, errNativeReadUnsupported) {
			return previewRead(language, command, "The capped command was not sent.")
		}
	}
	if err != nil {
		return failedRead(language, command, err)
	}
	return cappedRead(language, command, headers, data)
}

func (s *appState) sampleConnection(ctx context.Context, input inspection, snapshot, object string, limit int) boundedSample {
	if input.Engine == "redis" || input.Engine == "valkey" {
		language, command := domain.BoundedCommand(input.Engine, object, limit)
		if s == nil || snapshot == "" {
			return previewRead(language, command, "The capped command was not sent.")
		}
		pattern := "*"
		if safeReadIdent.MatchString(object) {
			pattern = object + "*"
		}
		report, err := s.runKeyspaceReport(ctx, keyspaceReportRequest{
			inspection: input, Snapshot: snapshot, Pattern: pattern, Limit: domain.ReadLimit(limit),
		})
		if err != nil {
			return failedRead(language, command, err)
		}
		return cappedRead(language, command, report.Headers, report.Rows)
	}
	return readBounded(ctx, input, object, limit)
}

func cappedRead(language, command string, headers []string, rows [][]any) boundedSample {
	return boundedSample{
		Language: language, Command: command, Status: "read", Executed: true,
		Headers: headers, Rows: rows,
		Note: fmt.Sprintf("%d rows from a capped read. The read was not stored as a change.", len(rows)),
	}
}

func previewRead(language, command, note string) boundedSample {
	return boundedSample{Language: language, Command: command, Status: "preview", Note: note}
}

func failedRead(language, command string, err error) boundedSample {
	return boundedSample{Language: language, Command: command, Status: "failed", Note: clipText(err.Error(), 300)}
}

var errNativeReadUnsupported = errors.New("this connector has a capped command and no live read")

func readBoundedSQL(ctx context.Context, input inspection, object string, limit int) ([]string, [][]any, error) {
	var db *sql.DB
	var release func()
	var query string
	var err error
	switch input.Engine {
	case "mysql":
		db, release, err = leaseSQL(ctx, input)
		query = "SELECT * FROM " + quoteReportIdentifier("mysql", object) + " LIMIT ?"
	case "postgresql":
		db, release, err = leaseSQL(ctx, input)
		namespace := input.Config.Namespace
		if namespace == "" || !safeReadIdent.MatchString(namespace) {
			namespace = "public"
		}
		query = "SELECT * FROM " + quoteReportIdentifier("postgresql", namespace) + "." + quoteReportIdentifier("postgresql", object) + " LIMIT $1"
	default:
		_, db, release, err = leaseSQLite(ctx, input)
		query = "SELECT * FROM " + quoteReportIdentifier("sqlite", object) + " LIMIT ?"
	}
	if err != nil {
		return nil, nil, err
	}
	defer release()
	return queryTable(ctx, db, query, limit)
}

func queryTable(ctx context.Context, db *sql.DB, query string, args ...any) ([]string, [][]any, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, nil, err
	}
	return scanRows(rows)
}

func scanRows(rows *sql.Rows) ([]string, [][]any, error) {
	defer rows.Close()
	headers, err := rows.Columns()
	if err != nil {
		return nil, nil, err
	}
	data := [][]any{}
	for rows.Next() {
		values := make([]any, len(headers))
		targets := make([]any, len(headers))
		for i := range values {
			targets[i] = &values[i]
		}
		if err := rows.Scan(targets...); err != nil {
			return nil, nil, err
		}
		row := make([]any, len(headers))
		for i, value := range values {
			row[i] = clipValue(value)
		}
		data = append(data, row)
	}
	return headers, data, rows.Err()
}

func readBoundedMongo(ctx context.Context, input inspection, object string, limit int) ([]string, [][]any, error) {
	if strings.ContainsAny(object, "$./\x00") || len(object) > 200 {
		return nil, nil, errors.New("choose a collection name")
	}
	client, release, err := leaseMongo(ctx, input.Config)
	if err != nil {
		return nil, nil, err
	}
	defer release()
	probe, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cursor, err := client.Database(input.Config.Database).Collection(object).Find(probe, bson.D{}, options.Find().SetLimit(int64(limit)))
	if err != nil {
		return nil, nil, err
	}
	defer cursor.Close(probe)
	docs := []map[string]any{}
	for cursor.Next(probe) {
		var doc bson.M
		if err := cursor.Decode(&doc); err != nil {
			return nil, nil, err
		}
		flat := map[string]any{}
		for key, value := range doc {
			flat[key] = clipValue(value)
		}
		docs = append(docs, flat)
	}
	headers, rows := objectsToRows(docs, limit)
	return headers, rows, cursor.Err()
}

func readBoundedCQL(ctx context.Context, input inspection, object string, limit int) ([]string, [][]any, error) {
	if !safeReadIdent.MatchString(input.Config.Database) {
		return nil, nil, errors.New("enter a keyspace name")
	}
	cluster := gocql.NewCluster(input.Config.Host)
	cluster.Port, _ = strconv.Atoi(input.Config.Port)
	cluster.Timeout, cluster.ConnectTimeout = 5*time.Second, 5*time.Second
	cluster.DisableInitialHostLookup = true
	cluster.NumConns = 1
	if input.Config.User != "" {
		cluster.Authenticator = gocql.PasswordAuthenticator{Username: input.Config.User, Password: input.Config.Password}
	}
	session, err := cluster.CreateSession()
	if err != nil {
		return nil, nil, err
	}
	defer session.Close()
	query := fmt.Sprintf("SELECT * FROM %s.%s LIMIT %d", input.Config.Database, object, limit)
	iter := session.Query(query).WithContext(ctx).Iter()
	docs := []map[string]any{}
	for len(docs) < limit {
		row := map[string]any{}
		if !iter.MapScan(row) {
			break
		}
		docs = append(docs, row)
	}
	if err := iter.Close(); err != nil {
		return nil, nil, err
	}
	headers, data := objectsToRows(docs, limit)
	return headers, data, nil
}

func readBoundedNative(ctx context.Context, input inspection, object string, limit int) ([]string, [][]any, error) {
	switch input.Engine {
	case "neo4j", "clickhouse", "arangodb", "influxdb":
		return readCatalogSample(ctx, input, object, limit)
	case "prometheus", "qdrant", "elasticsearch", "opensearch", "weaviate":
		return readMetadataSample(ctx, input, object, limit)
	default:
		return nil, nil, errNativeReadUnsupported
	}
}

func readCatalogSample(ctx context.Context, input inspection, object string, limit int) ([]string, [][]any, error) {
	spec, err := buildCatalogAPI(input)
	if err != nil {
		return nil, nil, err
	}
	switch input.Engine {
	case "neo4j":
		spec.body = map[string]string{"statement": fmt.Sprintf("MATCH (n:`%s`) RETURN n LIMIT %d", strings.ReplaceAll(object, "`", "``"), limit)}
		spec.endpoint.RawQuery = ""
	case "clickhouse":
		query := spec.endpoint.Query()
		query.Set("query", fmt.Sprintf("SELECT * FROM %s LIMIT %d FORMAT JSON", quoteReportIdentifier("mysql", object), limit))
		spec.endpoint.RawQuery = query.Encode()
		spec.body = nil
	case "arangodb":
		if !safeReadIdent.MatchString(input.Config.Database) {
			return nil, nil, errors.New("enter a database name")
		}
		spec.endpoint.Path = "/_db/" + input.Config.Database + "/_api/cursor"
		spec.endpoint.RawQuery = ""
		spec.body = map[string]string{"query": fmt.Sprintf("FOR doc IN %s LIMIT %d RETURN doc", object, limit)}
	case "influxdb":
		return readInfluxSample(ctx, input, object, limit)
	}
	data, _, err := runCatalogAPI(ctx, spec)
	if err != nil {
		return nil, nil, err
	}
	headers, rows := tableFromJSON(data, limit)
	return headers, rows, nil
}

func readInfluxSample(ctx context.Context, input inspection, object string, limit int) ([]string, [][]any, error) {
	endpoint, err := catalogNetworkAddress(input.Config)
	if err != nil {
		return nil, nil, err
	}
	scheme := "https"
	if !input.Config.UseTLS() {
		scheme = "http"
	}
	flux := fmt.Sprintf("from(bucket: %s)\n  |> range(start: -1h)\n  |> limit(n: %d)", strconv.Quote(object), limit)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, scheme+"://"+endpoint+"/api/v2/query", strings.NewReader(flux))
	if err != nil {
		return nil, nil, err
	}
	if input.Config.Namespace != "" {
		request.URL.RawQuery = "org=" + input.Config.Namespace
	}
	request.Header.Set("Authorization", "Token "+input.Config.Password)
	request.Header.Set("Content-Type", "application/vnd.flux")
	request.Header.Set("Accept", "application/csv")
	response, err := metadataHTTPClient.Do(request)
	if err != nil {
		return nil, nil, err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, nil, err
	}
	if response.StatusCode != http.StatusOK {
		return nil, nil, errors.New("the Flux query was rejected")
	}
	headers, rows := csvTable(data, limit)
	return headers, rows, nil
}

func readMetadataSample(ctx context.Context, input inspection, object string, limit int) ([]string, [][]any, error) {
	endpoint, err := metadataEndpoint(input)
	if err != nil {
		return nil, nil, err
	}
	method := http.MethodGet
	var body io.Reader
	switch input.Engine {
	case "prometheus":
		endpoint.Path = "/api/v1/query"
		endpoint.RawQuery = "query=" + object
	case "qdrant":
		method = http.MethodPost
		endpoint.Path = "/collections/" + object + "/points/scroll"
		body = strings.NewReader(fmt.Sprintf(`{"limit":%d,"with_payload":true}`, limit))
	case "elasticsearch", "opensearch":
		method = http.MethodPost
		endpoint.Path = "/" + object + "/_search"
		body = strings.NewReader(fmt.Sprintf(`{"size":%d,"query":{"match_all":{}}}`, limit))
	case "weaviate":
		method = http.MethodPost
		endpoint.Path = "/v1/graphql"
		body = strings.NewReader(fmt.Sprintf(`{"query":"{ Get { %s(limit: %d) { _additional { id } } } }"}`, object, limit))
	default:
		return nil, nil, errNativeReadUnsupported
	}
	request, err := http.NewRequestWithContext(ctx, method, endpoint.String(), body)
	if err != nil {
		return nil, nil, err
	}
	request.Header.Set("Accept", "application/json")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	setMetadataAuth(request, input)
	response, err := metadataHTTPClient.Do(request)
	if err != nil {
		return nil, nil, err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, nil, err
	}
	if response.StatusCode != http.StatusOK {
		return nil, nil, errors.New("the capped read was rejected")
	}
	headers, rows := tableFromJSON(data, limit)
	return headers, rows, nil
}

func tableFromJSON(data []byte, limit int) ([]string, [][]any) {
	var root any
	if json.Unmarshal(data, &root) != nil {
		return []string{"value"}, [][]any{{clipText(string(data), 500)}}
	}
	if headers, rows, ok := namedTable(root, limit); ok {
		return headers, rows
	}
	docs := findObjects(root, 0, limit)
	if len(docs) == 0 {
		return []string{"value"}, [][]any{{clipText(string(data), 500)}}
	}
	return objectsToRows(docs, limit)
}

func namedTable(root any, limit int) ([]string, [][]any, bool) {
	doc, ok := root.(map[string]any)
	if !ok {
		return nil, nil, false
	}
	data, _ := doc["data"].(map[string]any)
	fields, _ := data["fields"].([]any)
	values, _ := data["values"].([]any)
	if len(fields) == 0 || len(values) == 0 {
		return nil, nil, false
	}
	headers := []string{}
	for _, field := range fields {
		name := ""
		switch item := field.(type) {
		case map[string]any:
			name = fmt.Sprint(item["name"])
		default:
			name = fmt.Sprint(field)
		}
		headers = append(headers, name)
	}
	rows := [][]any{}
	for _, value := range values {
		if len(rows) == limit {
			break
		}
		list, ok := value.([]any)
		if !ok {
			continue
		}
		row := make([]any, len(headers))
		for i := range headers {
			if i < len(list) {
				row[i] = clipValue(list[i])
			}
		}
		rows = append(rows, row)
	}
	return headers, rows, true
}

func findObjects(value any, depth, limit int) []map[string]any {
	if depth > 5 || limit < 1 {
		return nil
	}
	switch value := value.(type) {
	case []any:
		docs := []map[string]any{}
		for _, item := range value {
			doc, ok := item.(map[string]any)
			if !ok {
				return findObjects(item, depth+1, limit)
			}
			docs = append(docs, doc)
			if len(docs) == limit {
				break
			}
		}
		if len(docs) > 0 {
			return docs
		}
	case map[string]any:
		for _, key := range []string{"data", "result", "points", "hits", "results", "buckets"} {
			if found := findObjects(value[key], depth+1, limit); len(found) > 0 {
				return found
			}
		}
		for _, nested := range value {
			if found := findObjects(nested, depth+1, limit); len(found) > 0 {
				return found
			}
		}
	}
	return nil
}

func objectsToRows(docs []map[string]any, limit int) ([]string, [][]any) {
	if len(docs) > limit {
		docs = docs[:limit]
	}
	headers := []string{}
	seen := map[string]bool{}
	for _, doc := range docs {
		for key := range doc {
			if !seen[key] && len(headers) < 12 {
				seen[key] = true
				headers = append(headers, key)
			}
		}
	}
	rows := [][]any{}
	for _, doc := range docs {
		row := make([]any, len(headers))
		for i, header := range headers {
			row[i] = clipValue(doc[header])
		}
		rows = append(rows, row)
	}
	return headers, rows
}

func csvTable(data []byte, limit int) ([]string, [][]any) {
	lines := strings.Split(string(data), "\n")
	headers := []string{}
	rows := [][]any{}
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		cells := strings.Split(line, ",")
		if len(headers) == 0 {
			headers = cells
			continue
		}
		row := make([]any, len(headers))
		for i := range headers {
			if i < len(cells) {
				row[i] = clipText(cells[i], 200)
			}
		}
		rows = append(rows, row)
		if len(rows) == limit {
			break
		}
	}
	if len(headers) == 0 {
		return []string{"value"}, [][]any{{clipText(string(data), 500)}}
	}
	return headers, rows
}

func clipValue(value any) any {
	switch value := value.(type) {
	case []byte:
		return clipText(string(value), 200)
	case string:
		return clipText(value, 200)
	case map[string]any, []any, bson.M, bson.D:
		data, err := json.Marshal(value)
		if err != nil {
			return ""
		}
		return clipText(string(data), 200)
	default:
		return value
	}
}

func clipText(value string, limit int) string {
	value = strings.TrimSpace(value)
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	return string(runes[:limit]) + "…"
}

func (s *appState) saveBoundedSample(ctx context.Context, snapshot string, sample boundedSample) error {
	if s == nil || snapshot == "" {
		return nil
	}
	payload, err := json.Marshal(sample)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO bounded_samples(snapshot, payload) VALUES(?,?)
		ON CONFLICT(snapshot) DO UPDATE SET payload=excluded.payload`, snapshot, payload)
	return err
}

func (s *appState) rememberQuestion(ctx context.Context, workspace, source, question string, objects []string) error {
	question = strings.TrimSpace(question)
	if s == nil || source == "" || question == "" {
		return nil
	}
	question = clipText(question, 500)
	_, err := s.db.ExecContext(ctx, `INSERT INTO nl_questions(workspace, source, question, objects, updated) VALUES(?,?,?,?,?)
		ON CONFLICT(workspace, source, question) DO UPDATE SET objects=excluded.objects, updated=excluded.updated`,
		workspace, source, question, strings.Join(objects, " "), time.Now().UnixMilli())
	return err
}

func (s *appState) crossSourceReads(ctx context.Context, workspace, current string, keywords []string) ([]crossRead, error) {
	if s == nil {
		return nil, nil
	}
	saved, err := s.workspaceSnapshots(ctx, workspace, current)
	if err != nil {
		return nil, err
	}
	candidates := []domain.SourceCandidate{}
	seen := map[string]bool{}
	for _, item := range saved {
		if seen[item.snapshot] {
			continue
		}
		seen[item.snapshot] = true
		var header catalog
		if json.Unmarshal([]byte(item.meta), &header) != nil {
			continue
		}
		names, err := s.objectNames(ctx, item.snapshot)
		if err != nil {
			return nil, err
		}
		object := ""
		if len(names) > 0 {
			object = names[0]
		}
		candidates = append(candidates, domain.SourceCandidate{
			Snapshot: item.snapshot, Engine: header.EngineID(header.Engine), Database: header.Database, Object: object,
			Body: strings.Join(names, " "),
		})
	}
	reads := []crossRead{}
	for _, item := range domain.RankSources(keywords, candidates) {
		language, command := domain.BoundedCommand(item.Engine, item.Object, 10)
		read := crossRead{
			Snapshot: item.Snapshot, Engine: item.Engine, Database: item.Database, Object: item.Object,
			Language: language, Command: command, Status: "preview", Score: item.Score,
			Note: "Capped command from the saved catalog. Rows appear after that database is inspected.",
		}
		sample, found, err := s.savedSample(ctx, item.Snapshot)
		if err != nil {
			return nil, err
		}
		if found {
			read.Language, read.Command, read.Status = sample.Language, sample.Command, sample.Status
			read.Headers, read.Rows, read.Note = sample.Headers, sample.Rows, sample.Note
		}
		reads = append(reads, read)
	}
	return reads, nil
}

type savedSnapshot struct {
	snapshot string
	meta     string
}

func (s *appState) workspaceSnapshots(ctx context.Context, workspace, current string) ([]savedSnapshot, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT sv.snapshot, sn.meta FROM source_versions sv
		JOIN snapshots sn ON sn.id = sv.snapshot
		WHERE COALESCE(json_extract(sn.meta,'$.workspace_id'),'') = ?
		ORDER BY sv.created DESC LIMIT 40`, workspace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	saved := []savedSnapshot{}
	for rows.Next() {
		var item savedSnapshot
		if err := rows.Scan(&item.snapshot, &item.meta); err != nil {
			return nil, err
		}
		if item.snapshot == current {
			continue
		}
		saved = append(saved, item)
	}
	return saved, rows.Err()
}

func (s *appState) savedSample(ctx context.Context, snapshot string) (boundedSample, bool, error) {
	var payload []byte
	err := s.db.QueryRowContext(ctx, "SELECT payload FROM bounded_samples WHERE snapshot=?", snapshot).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return boundedSample{}, false, nil
	}
	if err != nil {
		return boundedSample{}, false, err
	}
	var sample boundedSample
	if json.Unmarshal(payload, &sample) != nil {
		return boundedSample{}, false, nil
	}
	return sample, true, nil
}

func (s *appState) objectNames(ctx context.Context, snapshot string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT name FROM catalog_objects WHERE snapshot=? ORDER BY pos LIMIT 40", snapshot)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		if name != "" {
			names = append(names, name)
		}
	}
	return names, rows.Err()
}

func (s *appState) schemaImpacts(ctx context.Context, after catalog, edits []domain.SchemaEdit) ([]domain.WorkImpact, error) {
	if s == nil || after.SourceID == "" {
		return nil, nil
	}
	reports, err := s.savedReportWork(ctx, after.SourceID)
	if err != nil {
		return nil, err
	}
	questions, err := s.savedQuestionWork(ctx, after.SourceID)
	if err != nil {
		return nil, err
	}
	return domain.ImpactedWork(edits, append(reports, questions...)), nil
}

func (s *appState) savedReportWork(ctx context.Context, source string) ([]domain.SavedWork, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT label, payload FROM workspace_items WHERE source=? AND kind='report'", source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	work := []domain.SavedWork{}
	for rows.Next() {
		var label string
		var payload []byte
		if err := rows.Scan(&label, &payload); err != nil {
			return nil, err
		}
		var item workspaceItem
		if json.Unmarshal(payload, &item) != nil || item.Plan == nil {
			continue
		}
		body := item.Plan.Table + " " + item.Plan.Group + " " + item.Plan.Measure + " " + strings.Join(item.Plan.Columns, " ")
		work = append(work, domain.SavedWork{Kind: "report", Label: label, Body: body})
	}
	return work, rows.Err()
}

func (s *appState) savedQuestionWork(ctx context.Context, source string) ([]domain.SavedWork, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT question, objects FROM nl_questions WHERE source=?", source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	work := []domain.SavedWork{}
	for rows.Next() {
		var question, objects string
		if err := rows.Scan(&question, &objects); err != nil {
			return nil, err
		}
		work = append(work, domain.SavedWork{Kind: "question", Label: question, Body: objects + " " + question})
	}
	return work, rows.Err()
}
