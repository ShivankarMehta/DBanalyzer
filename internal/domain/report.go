package domain

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"time"
)

// ReportPlan is a read-only report the user asked for.
type ReportPlan struct {
	Table       string         `json:"table"`
	Group       string         `json:"group"`
	Measure     string         `json:"measure"`
	Operation   string         `json:"operation"`
	Chart       string         `json:"chart"`
	Order       string         `json:"order"`
	Columns     []string       `json:"columns"`
	Filters     []ReportFilter `json:"filters,omitempty"`
	DateGroup   string         `json:"date_group,omitempty"`
	Unit        string         `json:"unit,omitempty"`
	Join        string         `json:"join,omitempty"`
	AllowFanout bool           `json:"allow_fanout,omitempty"`
	RowLimit    int            `json:"row_limit,omitempty"`
}

// ReportFilter is one bound predicate on a report plan.
type ReportFilter struct {
	Field    string `json:"field"`
	Operator string `json:"operator"`
	Type     string `json:"type"`
	Value    string `json:"value"`
}

var filterOperators = map[string]string{"eq": "=", "ne": "<>", "gt": ">", "gte": ">=", "lt": "<", "lte": "<="}

// FilterSQL returns the SQL operator for a report filter operator.
// An unknown operator returns an empty string.
func FilterSQL(operator string) string { return filterOperators[operator] }

// ValidReportName reports whether a catalog or report identifier can be used.
func ValidReportName(name string) bool {
	return name != "" && len(name) <= 512 && !strings.ContainsRune(name, 0)
}

// ParsedValue converts the filter text to the value a query can bind.
func (f ReportFilter) ParsedValue() (any, error) {
	if !ValidReportName(f.Field) || filterOperators[f.Operator] == "" || len(f.Value) > 1000 {
		return nil, errors.New("choose a valid filter field, operator, and value")
	}
	switch f.Type {
	case "", "text":
		return f.Value, nil
	case "number":
		if number, err := strconv.ParseInt(f.Value, 10, 64); err == nil {
			return number, nil
		}
		if number, err := strconv.ParseFloat(f.Value, 64); err == nil && !math.IsNaN(number) && !math.IsInf(number, 0) {
			return number, nil
		}
	case "date":
		if _, err := time.Parse(time.DateOnly, f.Value); err == nil {
			return f.Value, nil
		}
	}
	return nil, errors.New("enter a valid filter value for the selected type")
}
