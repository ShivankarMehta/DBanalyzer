package analyzer

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
)

type sourceCompareRequest struct {
	LeftSnapshot  string     `json:"left_snapshot_id"`
	RightSnapshot string     `json:"right_snapshot_id"`
	Left          inspection `json:"left,omitempty"`
	Right         inspection `json:"right,omitempty"`
	SampleRows    int        `json:"sample_rows,omitempty"`
	MaxObjects    int        `json:"max_objects,omitempty"`
}

type sourceCompareDiff struct {
	Object string `json:"object"`
	Change string `json:"change"`
	Detail string `json:"detail"`
}

type sourceCompareResult struct {
	LeftSource  string              `json:"left_source"`
	RightSource string              `json:"right_source"`
	SchemaDiffs []sourceCompareDiff `json:"schema_diffs"`
	DataDiffs   []sourceCompareDiff `json:"data_diffs"`
	Truncated   bool                `json:"truncated,omitempty"`
}

func (s *appState) compareSources(ctx context.Context, input sourceCompareRequest) (sourceCompareResult, error) {
	result := sourceCompareResult{SchemaDiffs: []sourceCompareDiff{}, DataDiffs: []sourceCompareDiff{}}
	if input.LeftSnapshot == "" || input.RightSnapshot == "" || input.LeftSnapshot == input.RightSnapshot {
		return result, errors.New("choose two different inspected sources")
	}
	leftMeta, err := s.catalogMeta(ctx, input.LeftSnapshot)
	if err != nil {
		return result, err
	}
	rightMeta, err := s.catalogMeta(ctx, input.RightSnapshot)
	if err != nil {
		return result, err
	}
	result.LeftSource, result.RightSource = leftMeta.SourceID, rightMeta.SourceID
	if leftMeta.Engine != rightMeta.Engine {
		return result, errors.New("compare sources that use the same engine")
	}
	left, err := s.loadCatalog(ctx, input.LeftSnapshot)
	if err != nil {
		return result, err
	}
	right, err := s.loadCatalog(ctx, input.RightSnapshot)
	if err != nil {
		return result, err
	}
	maxObjects := input.MaxObjects
	if maxObjects <= 0 || maxObjects > 200 {
		maxObjects = 80
	}
	sampleRows := input.SampleRows
	if sampleRows <= 0 || sampleRows > 25 {
		sampleRows = 5
	}
	leftMap := map[string]object{}
	rightMap := map[string]object{}
	for _, obj := range left.Objects {
		leftMap[obj.Name] = obj
	}
	for _, obj := range right.Objects {
		rightMap[obj.Name] = obj
	}
	names := map[string]bool{}
	for name := range leftMap {
		names[name] = true
	}
	for name := range rightMap {
		names[name] = true
	}
	ordered := make([]string, 0, len(names))
	for name := range names {
		ordered = append(ordered, name)
	}
	sort.Strings(ordered)
	if len(ordered) > maxObjects {
		ordered = ordered[:maxObjects]
		result.Truncated = true
	}
	live := input.Left.Engine != "" && input.Right.Engine != "" &&
		input.Left.Engine == leftMeta.Engine && input.Right.Engine == rightMeta.Engine
	for _, name := range ordered {
		l, haveL := leftMap[name]
		r, haveR := rightMap[name]
		switch {
		case haveL && !haveR:
			result.SchemaDiffs = append(result.SchemaDiffs, sourceCompareDiff{Object: name, Change: "removed", Detail: "present only on left"})
		case !haveL && haveR:
			result.SchemaDiffs = append(result.SchemaDiffs, sourceCompareDiff{Object: name, Change: "added", Detail: "present only on right"})
		default:
			if fieldSignature(l) != fieldSignature(r) {
				result.SchemaDiffs = append(result.SchemaDiffs, sourceCompareDiff{
					Object: name, Change: "columns", Detail: "field names or types differ",
				})
			} else if live && sampleRows > 0 && relationalCompareEngine(leftMeta.Engine) {
				if diff, ok := sampleRowDrift(ctx, input.Left, input.Right, name, l, sampleRows); ok && diff != "" {
					result.DataDiffs = append(result.DataDiffs, sourceCompareDiff{Object: name, Change: "rows", Detail: diff})
				}
			}
		}
		if len(result.SchemaDiffs)+len(result.DataDiffs) >= 200 {
			result.Truncated = true
			break
		}
	}
	return result, nil
}

func relationalCompareEngine(engine string) bool {
	switch engine {
	case "sqlite", "mysql", "mariadb", "postgresql", "demo", "demo-mysql", "demo-postgresql":
		return true
	default:
		return false
	}
}

func fieldSignature(obj object) string {
	parts := make([]string, 0, len(obj.Fields))
	for _, field := range obj.Fields {
		parts = append(parts, recordString(field, "name")+"|"+strings.ToLower(recordString(field, "type")))
	}
	sort.Strings(parts)
	return strings.Join(parts, ";")
}

func sampleRowDrift(ctx context.Context, left, right inspection, table string, obj object, limit int) (string, bool) {
	fields := []string{}
	for _, field := range obj.Fields {
		name := recordString(field, "name")
		if name != "" && qualitySampleField(left.Engine, field) {
			fields = append(fields, name)
		}
		if len(fields) == 4 {
			break
		}
	}
	if len(fields) == 0 {
		return "", false
	}
	leftPlan := reportInput{inspection: left, reportPlan: reportPlan{Table: table, Operation: "detail", Chart: "table", Columns: fields}}
	rightPlan := reportInput{inspection: right, reportPlan: reportPlan{Table: table, Operation: "detail", Chart: "table", Columns: fields}}
	leftRows, err := collectReportRows(ctx, leftPlan, limit)
	if err != nil {
		return "", false
	}
	rightRows, err := collectReportRows(ctx, rightPlan, limit)
	if err != nil {
		return "", false
	}
	leftSet := map[string]bool{}
	for _, row := range leftRows {
		leftSet[fmt.Sprint(row)] = true
	}
	mismatch := 0
	for _, row := range rightRows {
		if !leftSet[fmt.Sprint(row)] {
			mismatch++
		}
	}
	if mismatch == 0 && len(leftRows) == len(rightRows) {
		return "", true
	}
	return fmt.Sprintf("%d of %d sampled right rows absent from left sample", mismatch, len(rightRows)), true
}

func collectReportRows(ctx context.Context, input reportInput, limit int) ([][]any, error) {
	rows := [][]any{}
	_, err := readReport(ctx, input, limit, func(row []any) error {
		if len(rows) >= limit {
			return errPreviewComplete
		}
		rows = append(rows, row)
		return nil
	})
	if errors.Is(err, errPreviewComplete) {
		err = nil
	}
	return rows, err
}
