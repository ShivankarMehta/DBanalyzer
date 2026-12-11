package analyzer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

type relationalVectorRequest struct {
	inspection
	Snapshot   string `json:"snapshot_id"`
	Table      string `json:"table"`
	Text       string `json:"text_column"`
	Vector     string `json:"vector_column"`
	Filter     string `json:"filter_column"`
	Value      string `json:"filter_value"`
	Query      string `json:"query"`
	Keyword    string `json:"keyword"`
	Model      string `json:"model"`
	InDatabase bool   `json:"in_database"`
	Confirm    bool   `json:"confirm"`
	Key        string `json:"key_column"`
	Index      string `json:"vector_index"`
}

type relationalVectorTable struct {
	engine, table, key, text, vector, filter, pgExtension string
}

func vectorLanguageType(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func relationalEmbeddingColumn(value string) bool {
	value = vectorLanguageType(value)
	if index := strings.LastIndexByte(value, '.'); index >= 0 {
		value = value[index+1:]
	}
	return value == "vector" || strings.HasPrefix(value, "vector(")
}

func relationalTextColumn(value string) bool {
	value = vectorLanguageType(value)
	return !strings.HasSuffix(value, "[]") && (strings.Contains(value, "char") || strings.HasSuffix(value, "text"))
}

func (s *appState) bindRelationalVector(ctx context.Context, input relationalVectorRequest) (relationalVectorTable, error) {
	var table relationalVectorTable
	if input.Snapshot == "" || (input.Engine != "postgresql" && !(input.Engine == "mysql" && input.ConnectorID == "mariadb")) {
		return table, errors.New("inspect a PostgreSQL pgvector or MariaDB vector database first")
	}
	catalog, err := s.reportCatalog(ctx, input.Snapshot, input.Table, false)
	if err != nil || catalog.SourceID != scopedSourceIdentity(ctx, input.inspection) || len(catalog.Objects) != 1 {
		return table, errors.New("select a table from the active connection")
	}
	object := catalog.Objects[0]
	if object.Kind != "table" {
		return table, errors.New("choose a base table")
	}
	fields := make(map[string]record, len(object.Fields))
	keys := []string{}
	for _, field := range object.Fields {
		name := recordString(field, "name")
		fields[name] = field
		position, _ := strconv.Atoi(fmt.Sprint(field["primary_key_position"]))
		if position > 0 || recordString(field, "column_key") == "PRI" {
			keys = append(keys, name)
		}
	}
	if len(keys) != 1 || !relationalTextColumn(recordString(fields[input.Text], "type")) ||
		!relationalEmbeddingColumn(recordString(fields[input.Vector], "type")) ||
		(input.Filter != "" && (fields[input.Filter] == nil || !qualitySampleField(catalog.Engine, fields[input.Filter]) || relationalEmbeddingColumn(recordString(fields[input.Filter], "type")))) {
		return table, errors.New("choose a table with one primary-key column, a text column, and a native VECTOR column")
	}
	quote := func(name string) string { return quoteReportIdentifier(input.Engine, name) }
	table = relationalVectorTable{engine: input.Engine, key: quote(keys[0]), text: quote(input.Text), vector: quote(input.Vector)}
	table.table = quote(input.Table)
	if input.Engine == "postgresql" {
		table.table = pgx.Identifier{object.Namespace, input.Table}.Sanitize()
	}
	if input.Filter != "" {
		table.filter = quote(input.Filter)
	}
	return table, nil
}

func (t relationalVectorTable) parameter(index int) string {
	if t.engine == "mysql" {
		return "?"
	}
	return fmt.Sprintf("$%d", index)
}

func (t relationalVectorTable) castText(column string) string {
	if t.engine == "mysql" {
		return "CAST(" + column + " AS CHAR)"
	}
	return "CAST(" + column + " AS text)"
}

func (t relationalVectorTable) vectorValue(index int) string {
	param := t.parameter(index)
	if t.engine == "mysql" {
		return "VEC_FromText(" + param + ")"
	}
	return param + "::text::" + t.pgExtension + ".vector"
}

func (t relationalVectorTable) searchSQL() string {
	distance := t.vector + " OPERATOR(" + t.pgExtension + ".<=>) " + t.vectorValue(1)
	if t.engine == "mysql" {
		distance = "VEC_DISTANCE_COSINE(" + t.vector + ", " + t.vectorValue(1) + ")"
	}
	// One candidate statement combines lexical preference, SQL equality and vector distance.
	keyword := "POSITION(LOWER(" + t.parameter(2) + ") IN LOWER(LEFT(" + t.castText(t.text) + ", 2400))) > 0"
	query := "SELECT " + t.castText(t.key) + " AS record_key, LEFT(" + t.castText(t.text) + ", 500) AS record_text, " + distance +
		" AS vector_distance, COALESCE(" + keyword + ", false) AS keyword_match FROM " + t.table + " WHERE " + t.vector + " IS NOT NULL"
	if t.filter != "" {
		query += " AND " + t.castText(t.filter) + " = " + t.parameter(3)
	}
	return query + " ORDER BY keyword_match DESC, vector_distance ASC, " + t.key + " LIMIT 20"
}

func relationalVectors(ctx context.Context, db *sql.DB, input relationalVectorRequest, texts []string) ([]string, error) {
	output := make([]string, 0, len(texts))
	if input.InDatabase {
		name := os.Getenv("ANALYZER_POSTGRES_EMBED_FUNCTION")
		if input.Engine == "mysql" {
			name = os.Getenv("ANALYZER_MARIADB_EMBED_FUNCTION")
		}
		schema, function, ok := strings.Cut(name, ".")
		if !ok || !validReportName(schema) || !validReportName(function) || strings.Contains(function, ".") {
			return nil, errors.New("the operator must configure a trusted schema-qualified embedding function")
		}
		t := relationalVectorTable{engine: input.Engine}
		qualified := quoteReportIdentifier(input.Engine, schema) + "." + quoteReportIdentifier(input.Engine, function)
		expression := t.castText(qualified + "(" + t.parameter(1) + ")")
		if input.Engine == "mysql" {
			expression = "VEC_ToText(" + qualified + "(?))"
		}
		tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return nil, errors.New("could not open a read-only embedding session")
		}
		defer tx.Rollback()
		for _, text := range texts {
			var vector string
			if err := tx.QueryRowContext(ctx, "SELECT "+expression, text).Scan(&vector); err != nil || len(vector) > 256<<10 {
				return nil, errors.New("the configured database embedding function could not generate a vector")
			}
			output = append(output, vector)
		}
		return output, nil
	}
	if !documentEmbeddingModel(input.Model) {
		return nil, errors.New("enter an installed local Ollama embedding model")
	}
	vectors, err := embedDocumentText(ctx, input.Model, texts)
	if err != nil {
		return nil, err
	}
	for _, vector := range vectors {
		encoded, err := json.Marshal(vector)
		if err != nil {
			return nil, errors.New("the model returned an invalid vector")
		}
		output = append(output, string(encoded))
	}
	return output, nil
}

func (s *appState) runRelationalVector(ctx context.Context, input relationalVectorRequest, index bool) (record, error) {
	if index && !input.Confirm {
		return nil, errors.New("confirm writing embeddings into empty vector cells")
	}
	input.Query, input.Keyword = strings.TrimSpace(input.Query), strings.TrimSpace(input.Keyword)
	if !index && (input.Query == "" || len(input.Query) > 2400 || len(input.Keyword) > 200 || len(input.Value) > 1000) {
		return nil, errors.New("enter a search question and keep the optional keyword and filter value short")
	}
	if extendedVectorEngine(input.Engine) {
		if index || input.InDatabase {
			return nil, errors.New("this connector searches existing vectors with a local Ollama model")
		}
		return s.searchExtendedVector(ctx, input)
	}
	t, err := s.bindRelationalVector(ctx, input)
	if err != nil {
		return nil, err
	}
	db, err := openRelational(input.inspection)
	if err != nil {
		return nil, errors.New("check the active database connection")
	}
	defer db.Close()
	if t.engine == "postgresql" {
		_, t.pgExtension, err = documentStore(ctx, db, input.Config.Namespace)
		if err != nil {
			return nil, err
		}
	}
	if index {
		return indexRelationalVectors(ctx, db, t, input)
	}
	vectors, err := relationalVectors(ctx, db, input, []string{input.Query})
	if err != nil {
		return nil, err
	}
	args := []any{vectors[0], input.Keyword}
	if t.filter != "" {
		args = append(args, input.Value)
	}
	// An empty keyword does not influence ordering, and is reported as no keyword match.
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, errors.New("could not open a read-only search session")
	}
	defer tx.Rollback()
	result, err := rows(ctx, tx, t.searchSQL(), args...)
	if err != nil {
		return nil, errors.New("vector search failed; check database permissions, vector support, and model dimensions")
	}
	data := make([][]any, 0, len(result))
	for _, row := range result {
		matched := row["keyword_match"]
		if input.Keyword == "" {
			matched = false
		}
		data = append(data, []any{row["record_key"], row["record_text"], row["vector_distance"], matched})
	}
	return record{"headers": []string{"Primary key", "Text", "Cosine distance", "Keyword match"}, "rows": data}, nil
}

func indexRelationalVectors(ctx context.Context, db *sql.DB, t relationalVectorTable, input relationalVectorRequest) (record, error) {
	query := "SELECT " + t.castText(t.key) + ", " + t.castText(t.text) + " FROM " + t.table + " WHERE " +
		t.vector + " IS NULL AND " + t.text + " IS NOT NULL AND TRIM(" + t.castText(t.text) + ") <> '' AND CHAR_LENGTH(" +
		t.castText(t.text) + ") <= 1200 ORDER BY " + t.key + " LIMIT 24"
	result, err := db.QueryContext(ctx, query)
	if err != nil {
		return nil, errors.New("could not read rows with empty vector cells")
	}
	var keys, texts []string
	for result.Next() {
		var key, text string
		if err := result.Scan(&key, &text); err != nil {
			result.Close()
			return nil, errors.New("could not read the selected text")
		}
		keys, texts = append(keys, key), append(texts, text)
	}
	result.Close()
	if result.Err() != nil {
		return nil, errors.New("could not complete the text scan")
	}
	if len(texts) == 0 {
		return record{"indexed": 0, "selected": 0}, nil
	}
	vectors, err := relationalVectors(ctx, db, input, texts)
	if err != nil {
		return nil, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, errors.New("could not start the embedding update")
	}
	defer tx.Rollback()
	text, original := t.castText(t.text), t.parameter(3)
	if t.engine == "mysql" {
		text, original = "CAST("+text+" AS BINARY)", "CAST("+original+" AS BINARY)"
	}
	update := "UPDATE " + t.table + " SET " + t.vector + " = " + t.vectorValue(1) + " WHERE " +
		t.castText(t.key) + " = " + t.parameter(2) + " AND " + t.vector + " IS NULL AND " + text + " = " + original
	var indexed int64
	for i, vector := range vectors {
		result, err := tx.ExecContext(ctx, update, vector, keys[i], texts[i])
		if err != nil {
			return nil, errors.New("embedding batch rolled back; check UPDATE privileges and vector dimensions")
		}
		count, err := result.RowsAffected()
		if err != nil {
			return nil, errors.New("could not verify the embedding update")
		}
		indexed += count
	}
	if err := tx.Commit(); err != nil {
		return nil, errors.New("could not confirm the embedding batch")
	}
	return record{"indexed": indexed, "selected": len(keys)}, nil
}
