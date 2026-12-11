package analyzer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

var vectorDocumentPath = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)*$`)
var vectorCloudName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]{0,254}$`)

func extendedVectorEngine(engine string) bool {
	switch engine {
	case "sqlserver", "oracle", "mongodb", "bigquery":
		return true
	}
	return false
}

func (s *appState) searchExtendedVector(ctx context.Context, input relationalVectorRequest) (record, error) {
	if input.Snapshot == "" || !validReportName(input.Table) || !validReportName(input.Text) || !validReportName(input.Vector) ||
		(input.Engine != "mongodb" && !validReportName(input.Key)) || (input.Filter != "" && !validReportName(input.Filter)) {
		return nil, errors.New("choose an inspected table or collection and enter its field names")
	}
	catalog, err := s.reportCatalog(ctx, input.Snapshot, input.Table, false)
	if err != nil || catalog.SourceID != scopedSourceIdentity(ctx, input.inspection) || len(catalog.Objects) != 1 {
		return nil, errors.New("select a table or collection from the active connection")
	}
	if !documentEmbeddingModel(input.Model) {
		return nil, errors.New("enter an installed local Ollama embedding model")
	}
	switch input.Engine {
	case "mongodb":
		if catalog.Objects[0].Kind != "collection" || !vectorDocumentPath.MatchString(input.Text) ||
			!vectorDocumentPath.MatchString(input.Vector) || !validReportName(input.Index) ||
			(input.Filter != "" && !vectorDocumentPath.MatchString(input.Filter)) {
			return nil, errors.New("enter a collection, vector index, and valid MongoDB field paths")
		}
		return mongoHybridVector(ctx, input)
	case "bigquery":
		return bigQueryHybridVector(ctx, input)
	default:
		return sqlHybridVector(ctx, input)
	}
}

func extendedVectorResult(data [][]any, rankLabel string) record {
	return record{"headers": []string{"Record ID", "Text", rankLabel, "Keyword match"}, "rows": data}
}

func quotedExtendedSQL(engine, name string) string {
	if engine == "sqlserver" {
		return "[" + strings.ReplaceAll(name, "]", "]]") + "]"
	}
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func extendedVectorSQL(input relationalVectorRequest, dimensions int) string {
	quote := func(name string) string { return quotedExtendedSQL(input.Engine, name) }
	table := quote(input.Config.Namespace) + "." + quote(input.Table)
	key, text, vector, filter := quote(input.Key), quote(input.Text), quote(input.Vector), quote(input.Filter)
	if input.Engine == "sqlserver" {
		query := fmt.Sprintf("SELECT TOP (20) CAST(%s AS nvarchar(512)), LEFT(CAST(%s AS nvarchar(max)), 500), "+
			"VECTOR_DISTANCE('cosine', %s, CAST(@p1 AS VECTOR(%d))) AS vector_distance, "+
			"CASE WHEN @p2 <> N'' AND CHARINDEX(LOWER(@p2), LOWER(LEFT(CAST(%s AS nvarchar(max)), 2400))) > 0 THEN 1 ELSE 0 END AS keyword_match "+
			"FROM %s WHERE %s IS NOT NULL", key, text, vector, dimensions, text, table, vector)
		if input.Filter != "" {
			query += " AND CAST(" + filter + " AS nvarchar(max)) = @p3"
		}
		return query + " ORDER BY keyword_match DESC, vector_distance ASC, " + key
	}
	query := "SELECT CAST(" + key + " AS VARCHAR2(512)), CAST(SUBSTR(" + text + ", 1, 500) AS VARCHAR2(2000)), " +
		"VECTOR_DISTANCE(" + vector + ", TO_VECTOR(:1), COSINE) AS vector_distance, " +
		"CASE WHEN INSTR(LOWER(SUBSTR(" + text + ", 1, 2400)), LOWER(:2)) > 0 THEN 1 ELSE 0 END AS keyword_match " +
		"FROM " + table + " WHERE " + vector + " IS NOT NULL"
	if input.Filter != "" {
		query += " AND CAST(" + filter + " AS VARCHAR2(4000)) = :3"
	}
	return query + " ORDER BY keyword_match DESC, vector_distance ASC, " + key + " FETCH FIRST 20 ROWS ONLY"
}

func sqlHybridVector(ctx context.Context, input relationalVectorRequest) (record, error) {
	if !validReportName(input.Config.Namespace) {
		return nil, errors.New("choose a database schema")
	}
	db, err := openCatalogVectorSQL(input.inspection)
	if err != nil {
		return nil, errors.New("could not open the SQL connection")
	}
	defer db.Close()
	vectors, err := embedDocumentText(ctx, input.Model, []string{input.Query})
	if err != nil {
		return nil, err
	}
	if input.Engine == "sqlserver" && len(vectors[0]) > 1998 {
		return nil, errors.New("the embedding is too wide for SQL Server VECTOR")
	}
	encoded, err := json.Marshal(vectors[0])
	if err != nil {
		return nil, errors.New("the model returned an invalid vector")
	}
	args := []any{string(encoded), input.Keyword}
	if input.Filter != "" {
		args = append(args, input.Value)
	}
	results, err := db.QueryContext(ctx, extendedVectorSQL(input, len(vectors[0])), args...)
	if err != nil {
		return nil, errors.New("vector search failed; check the column names, reader privileges, native VECTOR support, and model dimensions")
	}
	defer results.Close()
	data := [][]any{}
	for results.Next() {
		var key, preview sql.NullString
		var distance sql.NullFloat64
		var matched int
		if err := results.Scan(&key, &preview, &distance, &matched); err != nil {
			return nil, errors.New("could not read vector results")
		}
		if distance.Valid {
			data = append(data, []any{key.String, preview.String, distance.Float64, matched == 1})
		}
	}
	return extendedVectorResult(data, "Cosine distance"), results.Err()
}

func mongoHybridPipeline(input relationalVectorRequest, vector []float32) bson.A {
	neighbors := bson.D{{Key: "index", Value: input.Index}, {Key: "path", Value: input.Vector},
		{Key: "queryVector", Value: vector}, {Key: "numCandidates", Value: 1000}, {Key: "limit", Value: 100}}
	if input.Filter != "" {
		neighbors = append(neighbors, bson.E{Key: "filter", Value: bson.D{{Key: input.Filter, Value: bson.M{"$eq": input.Value}}}})
	}
	text := bson.M{"$substrCP": bson.A{bson.M{"$convert": bson.M{"input": "$" + input.Text, "to": "string", "onError": "", "onNull": ""}}, 0, 2400}}
	var matches any = bson.M{"$literal": false}
	if input.Keyword != "" {
		matches = bson.M{"$gte": bson.A{bson.M{"$indexOfCP": bson.A{bson.M{"$toLower": text},
			bson.M{"$literal": strings.ToLower(input.Keyword)}}}, 0}}
	}
	return bson.A{
		bson.D{{Key: "$vectorSearch", Value: neighbors}},
		bson.D{{Key: "$project", Value: bson.D{
			{Key: "record_text", Value: bson.M{"$substrCP": bson.A{text, 0, 500}}},
			{Key: "score", Value: bson.M{"$meta": "vectorSearchScore"}}, {Key: "keyword_match", Value: matches},
		}}},
		bson.D{{Key: "$sort", Value: bson.D{{Key: "keyword_match", Value: -1}, {Key: "score", Value: -1}, {Key: "_id", Value: 1}}}},
		bson.D{{Key: "$limit", Value: 20}},
	}
}

func mongoHybridVector(ctx context.Context, input relationalVectorRequest) (record, error) {
	vectors, err := embedDocumentText(ctx, input.Model, []string{input.Query})
	if err != nil {
		return nil, err
	}
	client, done, err := leaseMongo(ctx, input.Config)
	if err != nil {
		return nil, errors.New("could not open the MongoDB connection")
	}
	defer done()
	cursor, err := client.Database(input.Config.Database).Collection(input.Table).Aggregate(ctx, mongoHybridPipeline(input, vectors[0]))
	if err != nil {
		return nil, errors.New("MongoDB vector search failed; check index name, dimensions, and whether the filter field is indexed")
	}
	defer cursor.Close(ctx)
	data := [][]any{}
	for cursor.Next(ctx) {
		var row struct {
			ID    any     `bson:"_id"`
			Text  string  `bson:"record_text"`
			Score float64 `bson:"score"`
			Match bool    `bson:"keyword_match"`
		}
		if err := cursor.Decode(&row); err != nil {
			return nil, errors.New("could not read MongoDB vector results")
		}
		data = append(data, []any{fmt.Sprint(row.ID), row.Text, row.Score, row.Match})
	}
	return extendedVectorResult(data, "Vector score"), cursor.Err()
}

func bigQueryVectorSQL(input relationalVectorRequest) (string, error) {
	for _, name := range []string{input.Config.Database, input.Config.Namespace, input.Table, input.Key, input.Text, input.Vector} {
		if !vectorCloudName.MatchString(name) {
			return "", errors.New("use standard BigQuery project, dataset, table and field identifiers")
		}
	}
	quote := func(field string) string { return "`" + field + "`" }
	table := quote(input.Config.Database + "." + input.Config.Namespace + "." + input.Table)
	key, text, vector := quote(input.Key), quote(input.Text), quote(input.Vector)
	stmt := "SELECT CAST(" + key + " AS STRING) AS record_id, SUBSTR(" + text + ",1,500) AS record_text, " +
		"SAFE.COSINE_DISTANCE(" + vector + ", @embedding) AS vector_distance, " +
		"COALESCE(@keyword != '' AND STRPOS(LOWER(SUBSTR(" + text + ",1,2400)),LOWER(@keyword)) > 0, FALSE) AS keyword_match " +
		"FROM " + table + " WHERE " + vector + " IS NOT NULL"
	if input.Filter != "" {
		if !vectorCloudName.MatchString(input.Filter) {
			return "", errors.New("use a standard BigQuery filter field identifier")
		}
		stmt += " AND CAST(" + quote(input.Filter) + " AS STRING) = @filter"
	}
	return "SELECT record_id, record_text, vector_distance, keyword_match FROM (" + stmt +
		") WHERE vector_distance IS NOT NULL ORDER BY keyword_match DESC, vector_distance ASC, record_id LIMIT 20", nil
}

func bigQueryHybridVector(ctx context.Context, input relationalVectorRequest) (record, error) {
	query, err := bigQueryVectorSQL(input)
	if err != nil {
		return nil, err
	}
	spec, err := buildCatalogAPI(input.inspection)
	if err != nil {
		return nil, err
	}
	vectors, err := embedDocumentText(ctx, input.Model, []string{input.Query})
	if err != nil {
		return nil, err
	}
	values := make([]record, len(vectors[0]))
	for i, value := range vectors[0] {
		values[i] = record{"value": strconv.FormatFloat(float64(value), 'g', -1, 32)}
	}
	params := []record{{"name": "embedding", "parameterType": record{"type": "ARRAY", "arrayType": record{"type": "FLOAT64"}},
		"parameterValue": record{"arrayValues": values}}}
	addText := func(name, value string) {
		params = append(params, record{"name": name, "parameterType": record{"type": "STRING"}, "parameterValue": record{"value": value}})
	}
	addText("keyword", input.Keyword)
	if input.Filter != "" {
		addText("filter", input.Value)
	}
	project := "/bigquery/v2/projects/" + input.Config.Database
	spec.endpoint.Path, spec.endpoint.RawQuery = project+"/queries", ""
	spec.body = record{"query": query, "useLegacySql": false, "parameterMode": "NAMED", "queryParameters": params,
		"maximumBytesBilled": "1073741824", "timeoutMs": 10000, "maxResults": 20}
	for {
		payload, _, err := runCatalogAPI(ctx, spec)
		if err != nil {
			return nil, errors.New("BigQuery vector search failed; check query permissions, column types, and the 1 GiB scan limit")
		}
		var response struct {
			Complete bool                             `json:"jobComplete"`
			Job      struct{ JobID, Location string } `json:"jobReference"`
			Rows     []struct {
				Cells []struct {
					Value any `json:"v"`
				} `json:"f"`
			}
		}
		if err := json.Unmarshal(payload, &response); err != nil {
			return nil, errors.New("could not read BigQuery vector results")
		}
		if response.Complete {
			data := [][]any{}
			for _, row := range response.Rows {
				if len(row.Cells) != 4 {
					return nil, errors.New("unexpected result shape from BigQuery")
				}
				if row.Cells[2].Value != nil {
					data = append(data, []any{row.Cells[0].Value, row.Cells[1].Value, row.Cells[2].Value, row.Cells[3].Value})
				}
			}
			return extendedVectorResult(data, "Cosine distance"), nil
		}
		if !vectorCloudName.MatchString(response.Job.JobID) || (response.Job.Location != "" && !vectorCloudName.MatchString(response.Job.Location)) {
			return nil, errors.New("BigQuery did not return a valid query job")
		}
		spec.endpoint.Path = project + "/queries/" + response.Job.JobID
		spec.endpoint.RawQuery = (url.Values{"location": {response.Job.Location}, "maxResults": {"20"}}).Encode()
		spec.body = nil
		select {
		case <-ctx.Done():
			return nil, errors.New("BigQuery search took too long")
		case <-time.After(500 * time.Millisecond):
		}
	}
}
