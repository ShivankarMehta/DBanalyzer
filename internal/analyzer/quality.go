package analyzer

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

const qualitySampleLimit = 25

type qualityCheck struct {
	Table     string   `json:"table"`
	Rule      string   `json:"rule"`
	Fields    []string `json:"fields"`
	Days      int      `json:"days,omitempty"`
	Allowed   []string `json:"allowed,omitempty"`
	ValueType string   `json:"value_type,omitempty"`
}

type qualityResult struct {
	Failing int64    `json:"failing"`
	Headers []string `json:"headers"`
	Rows    [][]any  `json:"rows"`
	Cutoff  string   `json:"cutoff,omitempty"`
}

func (s *appState) validateQuality(ctx context.Context, snapshot string, check qualityCheck) (catalog, error) {
	if len(check.Fields) == 0 || len(check.Fields) > 8 || (check.Rule != "duplicate" && len(check.Fields) != 1) {
		return catalog{}, errors.New("choose one field, or up to eight for a duplicate business key")
	}
	c, err := s.reportCatalog(ctx, snapshot, check.Table, false)
	if err != nil {
		return c, err
	}
	if _, err := validateReportCatalog(c, reportPlan{Table: check.Table, Operation: "detail", Columns: check.Fields}); err != nil {
		return c, err
	}
	if c.Engine == "mongodb" && strings.HasPrefix(check.Table, "system.") {
		return c, errors.New("choose a user collection or view")
	}
	seen := map[string]bool{}
	for _, field := range check.Fields {
		if seen[field] {
			return c, errors.New("choose distinct fields")
		}
		seen[field] = true
		for _, col := range c.Objects[0].Fields {
			if recordString(col, "name") != field {
				continue
			}
			if !qualitySampleField(c.Engine, col) {
				return c, errors.New("choose scalar fields")
			}
			if check.Rule == "stale" && c.Engine == "postgresql" {
				kind := recordString(col, "type")
				if kind != "date" && !strings.HasPrefix(kind, "timestamp") && c.DemoID == "" {
					return c, errors.New("choose a date or timestamp column for a PostgreSQL freshness check")
				}
			}
		}
	}
	switch check.Rule {
	case "missing", "duplicate":
	case "stale":
		if check.Days < 1 || check.Days > 36500 {
			return c, errors.New("enter a maximum age between 1 and 36,500 days")
		}
	case "unexpected":
		if len(check.Allowed) == 0 || len(check.Allowed) > 50 {
			return c, errors.New("enter one to fifty allowed values")
		}
		if _, err := qualityAllowed(check); err != nil {
			return c, err
		}
	default:
		return c, errors.New("choose a supported quality rule")
	}
	return c, nil
}

func qualitySampleField(engine string, field record) bool {
	name, kind := recordString(field, "name"), strings.ToLower(recordString(field, "type"))
	if name == "" || strings.Contains(name, "[]") || strings.HasSuffix(kind, "[]") {
		return false
	}
	for _, excluded := range []string{"array", "object", "json", "blob", "bytea", "binary", "geometry", "geography"} {
		if strings.HasPrefix(kind, excluded) {
			return false
		}
	}
	return engine != "mongodb" || mongoReportPath.MatchString(name)
}

func (s *appState) runQuality(ctx context.Context, input inspection, snapshot string, check qualityCheck) (qualityResult, error) {
	c, err := s.validateQuality(ctx, snapshot, check)
	if err != nil {
		return qualityResult{}, err
	}
	if c.SourceID == "" || c.SourceID != scopedSourceIdentity(ctx, input) {
		return qualityResult{}, errors.New("reconnect the source for this quality check")
	}
	result := qualityResult{Headers: append([]string{}, check.Fields...), Rows: [][]any{}}
	used := map[string]bool{}
	for _, name := range result.Headers {
		used[name] = true
	}
	for _, field := range c.Objects[0].Fields {
		name := recordString(field, "name")
		if len(result.Headers) >= 6 {
			break
		}
		if qualitySampleField(c.Engine, field) && !used[name] {
			used[name] = true
			result.Headers = append(result.Headers, name)
		}
	}
	if check.Rule == "stale" {
		result.Cutoff = time.Now().UTC().AddDate(0, 0, -check.Days).Format(time.DateOnly)
	}
	input = scaleSource(reportInput{inspection: input}).inspection
	if input.Engine == "mongodb" {
		err = mongoQuality(ctx, input, check, &result)
	} else if usesSQLite(input.Engine) || input.Engine == "mysql" || input.Engine == "postgresql" {
		err = sqlQuality(ctx, input, check, &result)
	} else {
		return result, errors.New("this connector does not support quality checks")
	}
	if err != nil {
		if ctx.Err() != nil {
			return result, errors.New("the quality check timed out")
		}
		return result, errors.New("could not run the read-only quality check; check field types and permissions")
	}
	return result, nil
}

func qualityAllowed(check qualityCheck) ([]any, error) {
	if check.ValueType != "text" && check.ValueType != "number" && check.ValueType != "" {
		return nil, errors.New("choose text or numeric allowed values")
	}
	values := make([]any, 0, len(check.Allowed))
	for _, value := range check.Allowed {
		parsed, err := (reportFilter{Field: check.Fields[0], Operator: "eq", Type: check.ValueType, Value: value}).ParsedValue()
		if err != nil {
			return nil, err
		}
		values = append(values, parsed)
	}
	return values, nil
}

func sqlQuality(ctx context.Context, input inspection, check qualityCheck, result *qualityResult) error {
	report := reportInput{inspection: input, reportPlan: reportPlan{Table: check.Table, Operation: "detail"}}
	source := reportStatementForLimit(report, qualitySampleLimit).Source
	column := func(field string) string { return "source_table." + quoteReportIdentifier(input.Engine, field) }
	parts, aliases := []string{}, []string{}
	for i, field := range result.Headers {
		alias := "sample_" + strconv.Itoa(i)
		parts = append(parts, column(field)+" AS "+alias)
		aliases = append(aliases, alias)
	}
	field := column(check.Fields[0])
	args := []any{}
	param := func(v any) string {
		args = append(args, v)
		if input.Engine == "postgresql" {
			return "$" + strconv.Itoa(len(args))
		}
		return "?"
	}
	var predicate string
	switch check.Rule {
	case "missing":
		predicate = field + " IS NULL"
	case "stale":
		predicate = sqlDateGroup(input.Engine, field, "day") + " < " + param(result.Cutoff)
	case "unexpected":
		params := []string{}
		values, _ := qualityAllowed(check)
		for _, value := range values {
			params = append(params, param(value))
		}
		predicate = field + " NOT IN (" + strings.Join(params, ", ") + ")"
	case "duplicate":
		keys, present := []string{}, []string{}
		for _, name := range check.Fields {
			key := column(name)
			keys = append(keys, key)
			present = append(present, key+" IS NOT NULL")
		}
		source = "(SELECT " + strings.Join(parts, ", ") + ", COUNT(*) OVER (PARTITION BY " + strings.Join(keys, ", ") +
			") AS key_count FROM " + source + " WHERE " + strings.Join(present, " AND ") + ") AS duplicate_keys"
		parts, predicate = aliases, "key_count > 1"
	}
	query := "SELECT " + strings.Join(parts, ", ") + ", COUNT(*) OVER () AS failing_count FROM " + source +
		" WHERE " + predicate + " LIMIT " + strconv.Itoa(qualitySampleLimit)
	return sqlReport(ctx, report, reportSQL{Query: query, Args: args}, func(row []any) error {
		count, err := strconv.ParseInt(fmt.Sprint(row[len(row)-1]), 10, 64)
		if err != nil {
			return err
		}
		result.Failing = count
		sample := row[:len(row)-1]
		for i, value := range sample {
			if text, ok := value.(string); ok {
				runes := []rune(text)
				if len(runes) > 1000 {
					sample[i] = string(runes[:1000]) + "…"
				}
			}
		}
		result.Rows = append(result.Rows, sample)
		return nil
	})
}

func mongoQuality(ctx context.Context, input inspection, check qualityCheck, result *qualityResult) error {
	doc := func(k string, v any) bson.D { return bson.D{{Key: k, Value: v}} }
	field := "$" + check.Fields[0]
	pipeline := mongo.Pipeline{}
	switch check.Rule {
	case "missing":
		pipeline = append(pipeline, doc("$match", doc("$expr", doc("$eq", bson.A{doc("$ifNull", bson.A{field, nil}), nil}))))
	case "stale":
		date := doc("$convert", bson.D{{Key: "input", Value: field}, {Key: "to", Value: "date"}, {Key: "onError", Value: nil}, {Key: "onNull", Value: nil}})
		cutoff, _ := time.Parse(time.DateOnly, result.Cutoff)
		pipeline = append(pipeline, doc("$match", doc("$expr", doc("$and", bson.A{
			doc("$in", bson.A{doc("$type", field), bson.A{"date", "string"}}),
			doc("$ne", bson.A{date, nil}), doc("$lt", bson.A{date, cutoff}),
		}))))
	case "unexpected":
		values, _ := qualityAllowed(check)
		pipeline = append(pipeline, doc("$match", doc("$expr", doc("$and", bson.A{
			doc("$ne", bson.A{doc("$ifNull", bson.A{field, nil}), nil}),
			doc("$not", bson.A{doc("$in", bson.A{field, doc("$literal", values)})}),
		}))))
	}
	projection := bson.D{{Key: "_id", Value: 0}}
	for i, name := range result.Headers {
		ref := "$" + name
		display := doc("$cond", bson.A{doc("$eq", bson.A{doc("$type", ref), "string"}), doc("$substrCP", bson.A{ref, 0, 1000}), ref})
		projection = append(projection, bson.E{Key: "sample_" + strconv.Itoa(i), Value: display})
	}
	if check.Rule == "duplicate" {
		keys := bson.D{}
		present := bson.A{}
		for i, name := range check.Fields {
			ref := "$" + name
			keys = append(keys, bson.E{Key: "key_" + strconv.Itoa(i), Value: ref})
			present = append(present, doc("$ne", bson.A{doc("$ifNull", bson.A{ref, nil}), nil}))
		}
		projection = append(projection, bson.E{Key: "quality_key", Value: keys})
		pipeline = append(pipeline, doc("$match", doc("$expr", doc("$and", present))), doc("$project", projection),
			doc("$setWindowFields", bson.D{{Key: "partitionBy", Value: "$quality_key"}, {Key: "output", Value: doc("quality_count", doc("$count", bson.D{}))}}),
			doc("$match", doc("quality_count", doc("$gt", 1))))
	} else {
		pipeline = append(pipeline, doc("$project", projection))
	}
	pipeline = append(pipeline, doc("$facet", bson.D{
		{Key: "total", Value: mongo.Pipeline{doc("$count", "failing")}},
		{Key: "samples", Value: mongo.Pipeline{doc("$limit", qualitySampleLimit)}},
	}))
	client, release, err := leaseMongo(ctx, input.Config)
	if err != nil {
		return err
	}
	defer release()
	cursor, err := client.Database(input.Config.Database).Collection(check.Table).Aggregate(ctx, pipeline)
	if err != nil {
		return err
	}
	defer cursor.Close(ctx)
	if !cursor.Next(ctx) {
		return cursor.Err()
	}
	var response struct {
		Total   []struct{ Failing int64 } `bson:"total"`
		Samples []bson.M                  `bson:"samples"`
	}
	if err := cursor.Decode(&response); err != nil {
		return err
	}
	if len(response.Total) > 0 {
		result.Failing = response.Total[0].Failing
	}
	for _, sample := range response.Samples {
		row := make([]any, len(result.Headers))
		for i := range row {
			row[i] = reportCell(sample["sample_"+strconv.Itoa(i)])
		}
		result.Rows = append(result.Rows, row)
	}
	return nil
}
