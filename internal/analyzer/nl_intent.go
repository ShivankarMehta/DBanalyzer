package analyzer

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type nlIntent struct {
	operation, measure, group, join string
	start, end                      string
	rowLimit                        int
	ranked                          bool
}

type nlIntentCheck struct {
	Requirement string `json:"requirement"`
	Passed      bool   `json:"passed"`
}

var (
	nlRankingPattern = regexp.MustCompile(`\b(top|limit)\s+([0-9]+|one|two|three|four|five|six|seven|eight|nine|ten)\b`)
	nlAggregate      = regexp.MustCompile(`\b(sum|average|avg|minimum|min|maximum|max|count)\b(?:\s+of)?(?:\s+([a-z][a-z0-9_]*))?`)
	nlExplicitGroup  = regexp.MustCompile(`\bgroup\s+by\s+([a-z][a-z0-9_]*)\b`)
	nlCountGroup     = regexp.MustCompile(`^\s*count\b.*?\bby\s+([a-z][a-z0-9_.]*)[?.]?\s*$`)
	nlExplicitJoin   = regexp.MustCompile(`\bjoin\s+(?:the\s+)?([a-z][a-z0-9_]*)\b`)
	nlExplicitFilter = regexp.MustCompile(`(?i)\b([a-z][a-z0-9_]*)\s*(=|>=|<=|>|<)\s*(?:'([^']+)'|"([^"]+)"|(-?[0-9]+(?:\.[0-9]+)?))`)
	nlExplicitDates  = regexp.MustCompile(`\b(?:between|from)\s+(\d{4}-\d{2}-\d{2})\s+(?:and|to|through)\s+(\d{4}-\d{2}-\d{2})\b`)
	previousQuarter  = regexp.MustCompile(`\b(?:last|previous) quarter\b`)
	completedOrders  = regexp.MustCompile(`\bcompleted[- ]orders?\b`)
)

func extractNLIntent(question string, now time.Time) (nlIntent, error) {
	var intent nlIntent
	q := strings.ToLower(question)
	if match := nlRankingPattern.FindStringSubmatch(q); match != nil {
		limit, err := strconv.Atoi(match[2])
		if err != nil {
			for index, word := range []string{"one", "two", "three", "four", "five", "six", "seven", "eight", "nine", "ten"} {
				if word == match[2] {
					limit, err = index+1, nil
					break
				}
			}
		}
		if err != nil || limit < 1 || limit > maxReportRows {
			return intent, fmt.Errorf("choose a row limit from 1 to %d", maxReportRows)
		}
		intent.rowLimit, intent.ranked = limit, match[1] == "top"
	}
	if match := nlAggregate.FindStringSubmatch(q); match != nil {
		intent.operation = match[1]
		if normalized := (map[string]string{"average": "avg", "minimum": "min", "maximum": "max"})[intent.operation]; normalized != "" {
			intent.operation = normalized
		}
		if intent.operation != "count" && strings.Contains(match[2], "_") {
			intent.measure = match[2]
		}
	}
	if match := nlExplicitGroup.FindStringSubmatch(q); match != nil {
		intent.group = match[1]
	} else if match := nlCountGroup.FindStringSubmatch(q); match != nil {
		intent.group = strings.TrimRight(match[1], ".")
	}
	if match := nlExplicitJoin.FindStringSubmatch(q); match != nil && match[1] != "with" && match[1] != "to" {
		intent.join = match[1]
	}
	if match := nlExplicitDates.FindStringSubmatch(q); match != nil {
		start, startErr := time.Parse(time.DateOnly, match[1])
		end, endErr := time.Parse(time.DateOnly, match[2])
		if startErr != nil || endErr != nil || end.Before(start) {
			return intent, fmt.Errorf("choose a valid start and end date")
		}
		intent.start, intent.end = match[1], end.AddDate(0, 0, 1).Format(time.DateOnly)
	} else if previousQuarter.MatchString(q) {
		utc := now.UTC()
		month := ((int(utc.Month())-1)/3)*3 + 1
		end := time.Date(utc.Year(), time.Month(month), 1, 0, 0, 0, 0, time.UTC)
		intent.start, intent.end = end.AddDate(0, -3, 0).Format(time.DateOnly), end.Format(time.DateOnly)
	}
	return intent, nil
}

func checkNLIntent(intent nlIntent, question string, plan reportPlan, join *reportJoin) []nlIntentCheck {
	var checks []nlIntentCheck
	add := func(label string, passed bool) { checks = append(checks, nlIntentCheck{label, passed}) }
	fieldName := func(field string) string { return strings.TrimPrefix(field, joinedFieldPrefix) }
	if intent.operation != "" {
		add("Requested aggregation: "+intent.operation, plan.Operation == intent.operation)
	}
	if intent.measure != "" {
		add("Requested measure: "+intent.measure, strings.EqualFold(fieldName(plan.Measure), intent.measure))
	}
	if intent.group != "" {
		add("Requested grouping: "+intent.group, strings.EqualFold(fieldName(plan.Group), intent.group))
	}
	if intent.join != "" {
		add("Join with "+intent.join, join != nil && (strings.EqualFold(join.Table, intent.join) || strings.EqualFold(plan.Table, intent.join)))
	}
	operators := map[string]string{"=": "eq", ">": "gt", ">=": "gte", "<": "lt", "<=": "lte"}
	explicitStatus := false
	for _, match := range nlExplicitFilter.FindAllStringSubmatch(question, -1) {
		explicitStatus = explicitStatus || strings.Contains(strings.ToLower(match[1]), "status")
		kind, value := "text", match[3]+match[4]
		if match[5] != "" {
			kind, value = "number", match[5]
		}
		passed := false
		for _, filter := range plan.Filters {
			if strings.EqualFold(fieldName(filter.Field), match[1]) && filter.Operator == operators[match[2]] &&
				(filter.Type == kind || kind == "text" && filter.Type == "") && filter.Value == value {
				passed = true
			}
		}
		add("Explicit filter on "+match[1], passed)
	}
	if completedOrders.MatchString(strings.ToLower(question)) && !explicitStatus {
		passed := false
		for _, filter := range plan.Filters {
			if strings.Contains(fieldName(filter.Field), "status") && filter.Operator == "eq" && strings.EqualFold(filter.Value, "completed") {
				passed = true
			}
		}
		add("Completed-order status (specify the stored status value if different)", passed)
	}
	if intent.start != "" {
		passed := false
		for _, lower := range plan.Filters {
			if lower.Type == "date" && lower.Operator == "gte" && lower.Value == intent.start {
				for _, upper := range plan.Filters {
					if upper.Field == lower.Field && upper.Type == "date" && upper.Operator == "lt" && upper.Value == intent.end {
						passed = true
					}
				}
			}
		}
		add("Date range: "+intent.start+" through the day before "+intent.end, passed)
	}
	if intent.rowLimit != 0 {
		add(fmt.Sprintf("Row limit: %d", intent.rowLimit), plan.RowLimit == intent.rowLimit)
	}
	if intent.ranked {
		add("Rank by descending measure", plan.Operation != "detail" && plan.Order == "value")
	}
	return checks
}
