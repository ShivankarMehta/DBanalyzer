package analyzer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
)

type reportBucket struct {
	Group, DateGroup string
	Value            any
}

type drillRequest struct {
	reportInput
	Category json.RawMessage `json:"category"`
}

type sqlReportCategory struct {
	Value     json.RawMessage `json:"value"`
	Timestamp bool            `json:"timestamp,omitempty"`
}

func encodeReportCategory(engine string, value any) json.RawMessage {
	if fixture, ok := scaleFixtures[engine]; ok {
		engine = fixture.source().Engine
	}
	if engine == "mongodb" {
		if encoded, err := bson.MarshalExtJSON(bson.D{{Key: "value", Value: value}}, true, false); err == nil && len(encoded) <= 32768 {
			return encoded
		}
		return nil
	}
	display := reportCell(value)
	if number, ok := value.(uint64); ok {
		display = number
	}
	if number, ok := value.(int64); ok {
		display = number
	}
	raw, err := json.Marshal(display)
	if err != nil || len(raw) > 32000 {
		return nil
	}
	_, timestamp := value.(time.Time)
	encoded, _ := json.Marshal(sqlReportCategory{Value: raw, Timestamp: timestamp})
	return encoded
}

func (s *appState) drillReport(ctx context.Context, request drillRequest) (reportData, error) {
	input := request.reportInput
	if _, err := describeReport(input.reportPlan); err != nil {
		return reportData{}, err
	}
	if input.Operation == "detail" || input.Snapshot == "" || len(request.Category) == 0 || len(request.Category) > 32768 {
		return reportData{}, errors.New("choose a category from a dashboard summary")
	}
	if err := bindReport(ctx, s, &input); err != nil {
		return reportData{}, err
	}
	var value any
	var err error
	if scaleSource(input).Engine == "mongodb" {
		var wrapped bson.M
		err = bson.UnmarshalExtJSON(request.Category, true, &wrapped)
		var exists bool
		value, exists = wrapped["value"]
		if !exists || len(wrapped) != 1 {
			err = errors.New("invalid MongoDB category")
		}
	} else {
		var wrapped sqlReportCategory
		if json.Unmarshal(request.Category, &wrapped) != nil || len(wrapped.Value) == 0 {
			return reportData{}, errors.New("invalid SQL category")
		}
		decoder := json.NewDecoder(bytes.NewReader(wrapped.Value))
		decoder.UseNumber()
		err = decoder.Decode(&value)
		switch typed := value.(type) {
		case nil, bool:
		case string:
			if wrapped.Timestamp {
				value, err = time.Parse(time.RFC3339Nano, typed)
			}
		case json.Number:
			// PostgreSQL infers the parameter type from the column. pgx can encode
			// native numbers, and handles textual fallback for large numeric values.
			value, err = (reportFilter{Field: input.Group, Operator: "eq", Type: "number", Value: string(typed)}).ParsedValue()
		default:
			err = errors.New("invalid SQL category")
		}
	}
	if err != nil {
		return reportData{}, errors.New("this category cannot be used for drill-down")
	}
	c, err := s.reportCatalog(ctx, input.Snapshot, input.Table, input.Join != "")
	if err != nil {
		return reportData{}, err
	}
	columns := []string{input.Group}
	if input.Measure != "" && input.Measure != input.Group && input.Operation != "count" {
		columns = append(columns, input.Measure)
	}
	for _, obj := range c.Objects {
		if obj.Name != input.Table {
			continue
		}
		for _, field := range obj.Fields {
			name := recordString(field, "name")
			if !qualitySampleField(c.Engine, field) {
				continue
			}
			if name != input.Group && name != input.Measure && len(columns) < 8 {
				columns = append(columns, name)
			}
		}
	}
	input.bucket = &reportBucket{Group: input.Group, DateGroup: input.DateGroup, Value: value}
	input.RowLimit = 0
	input.Operation, input.Chart, input.DateGroup, input.Columns = "detail", "table", "", columns
	result, err := buildReport(ctx, input)
	result.Title = fmt.Sprintf("%s · contributing records", input.Table)
	return result, err
}
