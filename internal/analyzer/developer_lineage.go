package analyzer

import (
	"context"
	"errors"
	"strings"
)

func (s *appState) developerLineage(ctx context.Context, input devRequest) (record, error) {
	catalog, err := s.reportCatalog(ctx, input.Snapshot, input.Table, true)
	if err != nil {
		return nil, err
	}
	var target *object
	for i := range catalog.Objects {
		if catalog.Objects[i].Name == input.Table {
			target = &catalog.Objects[i]
			break
		}
	}
	if target == nil {
		return nil, errors.New("choose a table from the inspected schema")
	}
	if input.Column != "" {
		found := false
		for _, field := range target.Fields {
			found = found || recordString(field, "name") == input.Column
		}
		if !found {
			return nil, errors.New("choose a column from the inspected table")
		}
	}
	if input.Action == "register-dependency" {
		name, owner := strings.TrimSpace(input.AppName), strings.TrimSpace(input.Owner)
		if catalog.SourceID == "" || name == "" || owner == "" || len(name) > 100 || len(owner) > 100 {
			return nil, errors.New("enter an application and owner, each up to 100 characters")
		}
		if _, err := s.db.ExecContext(ctx, `INSERT INTO dev_dependency VALUES(?,?,?,?,?)
			ON CONFLICT(source,table_name,column_name,name) DO UPDATE SET owner=excluded.owner`,
			catalog.SourceID, input.Table, input.Column, name, owner); err != nil {
			return nil, err
		}
	}
	items, err := s.workspaceItems(ctx, input.Snapshot)
	if err != nil {
		return nil, err
	}
	result := []record{}
	matched := map[string]bool{}
	for _, item := range items {
		plan := item.Plan
		if plan == nil {
			continue
		}
		prefix := ""
		if plan.Table != input.Table {
			if plan.Join == "" {
				continue
			}
			joined, err := s.reportCatalog(ctx, input.Snapshot, plan.Table, true)
			if err != nil {
				return nil, err
			}
			match := false
			for _, join := range declaredJoins(joined, plan.Table) {
				if join.ID == plan.Join && join.Table == input.Table {
					match = true
					break
				}
			}
			if !match {
				continue
			}
			prefix = joinedFieldPrefix
		}
		if input.Column != "" && !usesLineageColumn(plan, prefix+input.Column) && plan.Join == "" {
			continue
		}
		matched[item.ID] = true
		result = append(result, record{"kind": item.Kind, "name": item.Label, "detail": "Saved query or metric"})
	}
	for _, item := range items {
		for _, id := range item.Reports {
			if matched[id] {
				result = append(result, record{"kind": item.Kind, "name": item.Label, "detail": "Uses a matching saved report"})
				break
			}
		}
	}
	transfers, err := s.listTransfers(ctx)
	if err != nil {
		return nil, err
	}
	if catalog.Engine == "mysql" {
		for _, run := range transfers {
			for _, table := range run.Tables {
				if (table.Source == input.Table && strings.EqualFold(run.Source, catalog.Database)) ||
					(table.Destination == input.Table && strings.EqualFold(run.Destination, catalog.Database)) {
					result = append(result, record{"kind": "transfer", "name": run.Source + " → " + run.Destination, "detail": "Table mapping in " + run.Status + " run"})
					break
				}
			}
		}
	}
	apps, err := s.db.QueryContext(ctx, `SELECT name,owner,column_name FROM dev_dependency WHERE source=? AND table_name=?
		AND (?='' OR column_name='' OR column_name=?) ORDER BY name LIMIT 100`, catalog.SourceID, input.Table, input.Column, input.Column)
	if err != nil {
		return nil, err
	}
	defer apps.Close()
	for apps.Next() {
		var name, owner, column string
		if err := apps.Scan(&name, &owner, &column); err != nil {
			return nil, err
		}
		detail := "Owner: " + owner
		if column != "" {
			detail += " · Column: " + column
		}
		result = append(result, record{"kind": "application", "name": name, "detail": detail})
	}
	return record{"dependencies": result}, apps.Err()
}

func usesLineageColumn(plan *reportPlan, column string) bool {
	if plan.Group == column || plan.Measure == column {
		return true
	}
	for _, selected := range plan.Columns {
		if selected == column {
			return true
		}
	}
	for _, filter := range plan.Filters {
		if filter.Field == column {
			return true
		}
	}
	return false
}
