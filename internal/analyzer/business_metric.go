package analyzer

import (
	"context"
	"errors"
	"strings"
)

func (s *appState) validateMetric(ctx context.Context, snapshot string, item *workspaceItem) error {
	if item.Plan == nil || len([]rune(item.Plan.Unit)) > 30 || len([]rune(item.Definition)) > 1200 {
		return errors.New("enter a measure, a definition up to 1,200 characters, and a unit up to 30 characters")
	}
	item.Definition = strings.TrimSpace(item.Definition)
	p := item.Plan
	metric := reportPlan{Table: p.Table, Measure: p.Measure, Operation: p.Operation, Filters: p.Filters, Unit: strings.TrimSpace(p.Unit)}
	if operations[metric.Operation] == "" {
		return errors.New("choose an aggregation for the metric")
	}
	c, err := s.reportCatalog(ctx, snapshot, metric.Table, false)
	if err != nil {
		return err
	}
	if len(c.Objects) == 0 || len(c.Objects[0].Fields) == 0 {
		return errors.New("choose a source table with fields")
	}
	if metric.Operation == "count" {
		metric.Measure = ""
	}
	validation := metric
	validation.Group, validation.Chart = recordString(c.Objects[0].Fields[0], "name"), "table"
	if _, err := describeReport(validation); err != nil {
		return err
	}
	if _, err := validateReportCatalog(c, validation); err != nil {
		return err
	}
	if metric.Operation != "count" {
		for _, field := range c.Objects[0].Fields {
			if recordString(field, "name") != metric.Measure {
				continue
			}
			kind := strings.ToLower(recordString(field, "type"))
			if strings.HasSuffix(kind, "[]") {
				return errors.New("choose a scalar numeric measure")
			}
			base, _, _ := strings.Cut(kind, "(")
			base, _, _ = strings.Cut(base, " ")
			switch base {
			case "", "tinyint", "smallint", "mediumint", "int", "integer", "bigint", "smallserial", "serial", "bigserial", "numeric", "decimal", "real", "float", "double", "long", "number":
			default:
				return errors.New("choose a numeric measure")
			}
		}
	}
	item.Plan = &metric
	return nil
}

func applyBusinessMetric(plan *reportPlan, glossary []workspaceItem) error {
	var metric *reportPlan
	for _, term := range glossary {
		if term.Plan == nil {
			continue
		}
		if metric != nil {
			return errors.New("choose one saved business metric per report")
		}
		metric = term.Plan
	}
	if metric == nil {
		return nil
	}
	if plan.Table != metric.Table || plan.Group == "" {
		return errors.New("choose a category from the saved business metric's source table")
	}
	plan.Operation, plan.Measure, plan.Unit, plan.Columns = metric.Operation, metric.Measure, metric.Unit, nil
	filters := append([]reportFilter{}, metric.Filters...)
	for _, filter := range plan.Filters {
		duplicate := false
		for _, required := range metric.Filters {
			if filter.Field == required.Field && filter != required {
				return errors.New("the draft changed a required business metric filter")
			}
			duplicate = duplicate || filter == required
		}
		if !duplicate {
			filters = append(filters, filter)
		}
	}
	plan.Filters = filters
	return nil
}
