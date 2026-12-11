package analyzer

import (
	"bytes"
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
)

var mongoReportPath = regexp.MustCompile(`^[^.$\[\]\x00]+(\.[^.$\[\]\x00]+)*$`)

type mongoStatement struct {
	pipeline mongo.Pipeline
	keys     []string
}

func buildMongoStatement(input reportInput) (mongoStatement, error) {
	return mongoStatementForLimit(input, maxReportRows)
}

func mongoStatementForLimit(input reportInput, limit int) (mongoStatement, error) {
	if input.Join != "" {
		return mongoStatement{}, reportValidationError("declared foreign-key joins require a relational source")
	}
	if strings.HasPrefix(input.Table, "system.") {
		return mongoStatement{}, reportValidationError("choose a user collection or view")
	}
	fields := input.Columns
	if input.Operation != "detail" {
		fields = []string{input.Group}
		if input.Operation != "count" {
			fields = append(fields, input.Measure)
		}
	}
	for _, field := range fields {
		if !mongoReportPath.MatchString(field) {
			return mongoStatement{}, reportValidationError("choose fields outside arrays for MongoDB reports")
		}
	}
	doc := func(key string, value any) bson.D { return bson.D{{Key: key, Value: value}} }
	pipeline := mongo.Pipeline{}
	dateValue := func(field string, month bool) bson.D {
		var value any = "$" + field
		if month {
			ref := "$" + field
			value = doc("$cond", bson.A{doc("$eq", bson.A{doc("$type", ref), "string"}),
				doc("$cond", bson.A{doc("$regexMatch", bson.D{{Key: "input", Value: ref}, {Key: "regex", Value: "^[0-9]{4}-[0-9]{2}$"}}),
					doc("$concat", bson.A{ref, "-01"}), ref}), ref})
		}
		return doc("$convert", bson.D{{Key: "input", Value: value}, {Key: "to", Value: "date"}, {Key: "onError", Value: nil}, {Key: "onNull", Value: nil}})
	}
	dateLabel := func(value any) bson.D {
		return doc("$dateToString", bson.D{{Key: "date", Value: value}, {Key: "format", Value: "%Y-%m-%d"}, {Key: "timezone", Value: "UTC"}, {Key: "onNull", Value: nil}})
	}
	if filters := input.effectiveFilters(); len(filters) > 0 {
		conditions := bson.A{}
		for _, filter := range filters {
			if !mongoReportPath.MatchString(filter.Field) {
				return mongoStatement{}, reportValidationError("choose filter fields outside arrays")
			}
			value, err := filter.ParsedValue()
			if err != nil {
				return mongoStatement{}, err
			}
			if filter.Type == "date" {
				label := dateLabel(dateValue(filter.Field, false))
				conditions = append(conditions, doc("$expr", doc("$and", bson.A{doc("$ne", bson.A{label, nil}), doc("$"+filter.Operator, bson.A{label, value})})))
			} else if filter.Operator == "ne" {
				conditions = append(conditions, doc(filter.Field, bson.D{
					{Key: "$exists", Value: true}, {Key: "$nin", Value: bson.A{nil, value}},
				}))
			} else {
				conditions = append(conditions, doc(filter.Field, doc("$"+filter.Operator, value)))
			}
		}
		pipeline = append(pipeline, doc("$match", doc("$and", conditions)))
	}
	groupCategory := func(field, grouping string) any {
		if grouping == "" {
			return "$" + field
		}
		unit := bson.D{{Key: "date", Value: dateValue(field, grouping == "month")}, {Key: "unit", Value: grouping}, {Key: "timezone", Value: "UTC"}}
		if grouping == "week" {
			unit = append(unit, bson.E{Key: "startOfWeek", Value: "monday"})
		}
		return dateLabel(doc("$dateTrunc", unit))
	}
	if input.bucket != nil {
		if !mongoReportPath.MatchString(input.bucket.Group) {
			return mongoStatement{}, reportValidationError("choose a valid drill-down field")
		}
		category := groupCategory(input.bucket.Group, input.bucket.DateGroup)
		category = doc("$ifNull", bson.A{category, nil})
		pipeline = append(pipeline, doc("$match", doc("$expr", doc("$eq", bson.A{category, doc("$literal", input.bucket.Value)}))))
	}
	keys := []string{"_id", "report_value"}
	if input.Operation == "detail" {
		keys = make([]string, len(fields))
		projection := bson.D{{Key: "_id", Value: 0}}
		for i, field := range fields {
			keys[i] = "field_" + strconv.Itoa(i)
			projection = append(projection, bson.E{Key: keys[i], Value: "$" + field})
		}
		if len(input.pageOrder) > 0 {
			order := bson.D{}
			for _, field := range input.pageOrder {
				order = append(order, bson.E{Key: field, Value: 1})
			}
			pipeline = append(pipeline, doc("$sort", order))
			if input.pageOffset > 0 {
				pipeline = append(pipeline, doc("$skip", input.pageOffset))
			}
			pipeline = append(pipeline, doc("$limit", reportQueryLimit(input.reportPlan, limit)), doc("$project", projection))
			return mongoStatement{pipeline: pipeline, keys: keys}, nil
		}
		pipeline = append(pipeline, doc("$project", projection), doc("$sort", doc(keys[0], 1)))
	} else {
		accumulator := doc("$sum", 1)
		if input.Operation != "count" {
			measure := "$" + input.Measure
			numeric := doc("$cond", bson.A{doc("$isNumber", measure), measure, nil})
			accumulator = doc("$"+input.Operation, numeric)
		}
		category := groupCategory(input.Group, input.DateGroup)
		group := bson.D{{Key: "_id", Value: category}, {Key: "report_value", Value: accumulator}}
		order := doc("_id", 1)
		if input.Order == "value" {
			order = bson.D{{Key: "report_value", Value: -1}, {Key: "_id", Value: 1}}
		}
		pipeline = append(pipeline, doc("$group", group), doc("$sort", order))
	}
	pipeline = append(pipeline, doc("$limit", reportQueryLimit(input.reportPlan, limit)))
	return mongoStatement{pipeline: pipeline, keys: keys}, nil
}

func (statement mongoStatement) shell(input reportInput) (string, error) {
	stages := make([]string, 0, len(statement.pipeline))
	for _, stage := range statement.pipeline {
		encoded, err := bson.MarshalExtJSON(stage, false, false)
		if err != nil {
			return "", err
		}
		stages = append(stages, string(encoded))
	}
	var formatted bytes.Buffer
	if err := json.Indent(&formatted, []byte("["+strings.Join(stages, ",")+"]"), "", "  "); err != nil {
		return "", err
	}
	table, _ := json.Marshal(input.Table)
	database := "db"
	if input.Engine == "mongodb" && input.Config.Database != "" {
		name, _ := json.Marshal(input.Config.Database)
		database += ".getSiblingDB(" + string(name) + ")"
	}
	return database + ".getCollection(" + string(table) + ").aggregate(" + formatted.String() + ");", nil
}

func mongoReport(ctx context.Context, input reportInput, statement mongoStatement, emit func([]any) error) error {
	client, release, err := leaseMongo(ctx, input.Config)
	if err != nil {
		return err
	}
	defer release()
	collection := client.Database(input.Config.Database).Collection(input.Table)
	cursor, err := collection.Aggregate(ctx, statement.pipeline)
	if err != nil {
		return err
	}
	defer cursor.Close(ctx)
	for cursor.Next(ctx) {
		var item bson.M
		if err := cursor.Decode(&item); err != nil {
			return err
		}
		if input.category != nil {
			input.category(item[statement.keys[0]])
		}
		values := make([]any, len(statement.keys))
		for i, key := range statement.keys {
			value := item[key]
			if input.Operation != "detail" && i == 1 && value != nil {
				number, ok := reportNumber(value)
				if !ok {
					return reportValidationError("the selected measure did not produce numeric results")
				}
				values[i] = number
			} else {
				values[i] = reportCell(value)
			}
		}
		if err := emit(values); err != nil {
			return err
		}
	}
	return cursor.Err()
}
