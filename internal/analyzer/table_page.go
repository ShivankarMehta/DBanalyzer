package analyzer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
)

type tablePageRequest struct {
	inspection
	Snapshot string `json:"snapshot_id"`
	Table    string `json:"table"`
	Offset   int    `json:"offset"`
	Size     int    `json:"size"`
}

type tablePage struct {
	Headers     []string `json:"headers"`
	Rows        [][]any  `json:"rows"`
	More        bool     `json:"more"`
	ColumnLimit bool     `json:"column_limit"`
}

func (s *appState) browseTablePage(ctx context.Context, request tablePageRequest) (tablePage, error) {
	result := tablePage{Rows: [][]any{}}
	if request.Offset < 0 || request.Offset > 1000000 || (request.Size != 25 && request.Size != 50 && request.Size != 100) {
		return result, errors.New("choose a valid table page")
	}
	c, err := s.reportCatalog(ctx, request.Snapshot, request.Table, false)
	if err != nil {
		return result, err
	}
	if c.SourceID != scopedSourceIdentity(ctx, request.inspection) || len(c.Objects) != 1 {
		return result, errors.New("select a table from the currently connected source")
	}
	var keys []string
	for _, field := range c.Objects[0].Fields {
		if !qualitySampleField(c.Engine, field) {
			continue
		}
		name := recordString(field, "name")
		position, _ := strconv.Atoi(fmt.Sprint(field["primary_key_position"]))
		if position > 0 || recordString(field, "column_key") == "PRI" {
			keys = append(keys, name)
		}
		if len(result.Headers) < 24 {
			result.Headers = append(result.Headers, name)
		} else {
			result.ColumnLimit = true
		}
	}
	if len(result.Headers) == 0 {
		return result, errors.New("this table has no supported scalar fields")
	}
	if (c.Engine == "mongodb" || request.Engine == "demo-mongodb") && c.Objects[0].Kind == "collection" {
		keys = []string{"_id"}
	}
	if len(keys) == 0 {
		keys = result.Headers
	}
	input := reportInput{inspection: request.inspection, reportPlan: reportPlan{Table: request.Table, Operation: "detail", Columns: result.Headers},
		pageOffset: request.Offset, pageOrder: keys}
	total := 0
	_, err = readReport(ctx, input, request.Size, func(row []any) error {
		if len(result.Rows) == request.Size {
			result.More = true
			return errPreviewComplete
		}
		encoded, err := json.Marshal(row)
		if err != nil {
			return err
		}
		total += len(encoded) + 1
		if total > 4<<20 {
			// Keep fixed offsets accurate. A smaller page can still fit.
			return reportValidationError("this page exceeds the 4 MiB limit; choose fewer rows per page")
		}
		result.Rows = append(result.Rows, row)
		return nil
	})
	return result, err
}
