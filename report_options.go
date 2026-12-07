package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"
)

type reportFilter struct {
	Field    string `json:"field"`
	Operator string `json:"operator"`
	Type     string `json:"type"`
	Value    string `json:"value"`
}

var filterOperators = map[string]string{"eq": "=", "ne": "<>", "gt": ">", "gte": ">=", "lt": "<", "lte": "<="}

func (f reportFilter) value() (any, error) {
	if !validReportName(f.Field) || filterOperators[f.Operator] == "" || len(f.Value) > 1000 {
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

const joinedFieldPrefix = "join:"

type joinPair struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type reportJoin struct {
	ID          string     `json:"id"`
	Table       string     `json:"table"`
	Pairs       []joinPair `json:"pairs"`
	Fanout      bool       `json:"fanout"`
	Cardinality string     `json:"cardinality"`
}

func recordString(data record, key string) string { value, _ := data[key].(string); return value }

// Only catalog-declared foreign keys become available joins.
func declaredJoins(c catalog, table string) []reportJoin {
	if c.Engine == "mongodb" {
		return []reportJoin{}
	}
	objects := map[string]object{}
	for _, obj := range c.Objects {
		objects[obj.Name] = obj
	}
	out := []reportJoin{}
	for _, source := range c.Objects {
		type relation struct {
			target string
			pairs  []joinPair
		}
		groups := map[string]relation{}
		for _, fk := range source.References {
			target := recordString(fk, "target_table")
			if target == "" || (table != source.Name && table != target) {
				continue
			}
			targetObj, exists := objects[target]
			if !exists {
				continue
			}
			namespace := recordString(fk, "target_schema")
			if namespace != "" && namespace != targetObj.Namespace && !(c.Engine == "mysql" && namespace == c.Database) {
				continue
			}
			name := recordString(fk, "name")
			if name == "" && fk["constraint_id"] != nil {
				name = fmt.Sprint(fk["constraint_id"])
			}
			group := groups[target+"\x00"+name]
			group.target = target
			if packed := recordString(fk, "column_pairs"); packed != "" {
				var pairs [][2]string
				if json.Unmarshal([]byte(packed), &pairs) == nil {
					for _, pair := range pairs {
						group.pairs = append(group.pairs, joinPair{From: pair[0], To: pair[1]})
					}
				}
			} else {
				from, to := recordString(fk, "column_name"), recordString(fk, "target_column")
				if to == "" && c.Engine == "sqlite" {
					position, _ := strconv.Atoi(fmt.Sprint(fk["position"]))
					for _, field := range targetObj.Fields {
						if fmt.Sprint(field["primary_key_position"]) == strconv.Itoa(position+1) {
							to = recordString(field, "name")
							break
						}
					}
				}
				group.pairs = append(group.pairs, joinPair{From: from, To: to})
			}
			groups[target+"\x00"+name] = group
		}
		for key, group := range groups {
			if len(group.pairs) == 0 {
				continue
			}
			valid := true
			for _, pair := range group.pairs {
				if pair.From == "" || pair.To == "" {
					valid = false
				}
			}
			if !valid {
				continue
			}
			unique := foreignKeyUnique(source, group.pairs)
			targetUnique := c.Engine != "mysql" || foreignKeyUnique(objects[group.target], reverseJoinPairs(group.pairs))
			join := reportJoin{ID: contentID(source.Name, key), Table: group.target, Pairs: group.pairs, Cardinality: "many-to-one", Fanout: !targetUnique}
			if unique && targetUnique {
				join.Cardinality = "one-to-one"
			} else if !targetUnique {
				join.Cardinality = "cardinality undetermined"
			}
			if source.Name != table {
				join.ID = contentID(join.ID, "reverse")
				join.Table, join.Fanout = source.Name, !unique
				join.Pairs = reverseJoinPairs(group.pairs)
				if !unique && targetUnique {
					join.Cardinality = "one-to-many"
				}
			}
			out = append(out, join)
			if source.Name == group.target {
				reverse := reportJoin{ID: contentID(join.ID, "reverse"), Table: source.Name, Pairs: reverseJoinPairs(group.pairs), Fanout: !unique, Cardinality: join.Cardinality}
				if reverse.Cardinality == "many-to-one" {
					reverse.Cardinality = "one-to-many"
				}
				out = append(out, reverse)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Table != out[j].Table {
			return out[i].Table < out[j].Table
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func reverseJoinPairs(pairs []joinPair) []joinPair {
	reversed := make([]joinPair, len(pairs))
	for i, pair := range pairs {
		reversed[i] = joinPair{From: pair.To, To: pair.From}
	}
	return reversed
}

func foreignKeyUnique(obj object, pairs []joinPair) bool {
	fields := map[string]bool{}
	for _, pair := range pairs {
		fields[pair.From] = true
	}
	covered := func(columns []string) bool {
		if len(columns) == 0 {
			return false
		}
		for _, column := range columns {
			if !fields[column] {
				return false
			}
		}
		return true
	}
	primary := []string{}
	for _, field := range obj.Fields {
		position, _ := strconv.Atoi(fmt.Sprint(field["primary_key_position"]))
		if position > 0 || recordString(field, "column_key") == "PRI" {
			primary = append(primary, recordString(field, "name"))
		}
	}
	if covered(primary) {
		return true
	}
	indexes := map[string][]string{}
	for _, index := range obj.Indexes {
		unique := fmt.Sprint(index["is_unique"])
		partial := fmt.Sprint(index["partial"])
		if (unique != "true" && unique != "1") || partial == "true" || partial == "1" {
			continue
		}
		if column := recordString(index, "column_name"); column != "" || index["position"] != nil {
			name := recordString(index, "name")
			indexes[name] = append(indexes[name], column)
			continue
		}
		data, _ := json.Marshal(index["columns"])
		if keys := recordString(index, "key_columns"); keys != "" {
			data = []byte(keys)
		}
		var fields []record
		if json.Unmarshal(data, &fields) != nil {
			continue
		}
		names := make([]string, 0, len(fields))
		for _, field := range fields {
			names = append(names, recordString(field, "name"))
		}
		if covered(names) {
			return true
		}
	}
	for _, columns := range indexes {
		if covered(columns) {
			return true
		}
	}
	return false
}

func validateReportCatalog(c catalog, plan reportPlan) (*reportJoin, error) {
	fields := map[string]bool{}
	found := false
	for _, obj := range c.Objects {
		if obj.Name == plan.Table {
			found = true
			for _, field := range obj.Fields {
				fields[recordString(field, "name")] = true
			}
			break
		}
	}
	if !found {
		return nil, errors.New("report table is outside the current schema")
	}
	var selected *reportJoin
	if plan.Join != "" {
		for _, join := range declaredJoins(c, plan.Table) {
			if join.ID == plan.Join {
				selected = &join
				for _, obj := range c.Objects {
					if obj.Name == join.Table {
						for _, field := range obj.Fields {
							fields[joinedFieldPrefix+recordString(field, "name")] = true
						}
					}
				}
				break
			}
		}
		if selected == nil {
			return nil, errors.New("the selected join is no longer in the schema")
		}
		if selected.Fanout && plan.Operation != "detail" && !plan.AllowFanout {
			return nil, errors.New("this join may multiply rows; confirm it before running a summary")
		}
	}
	required := append([]string{}, plan.Columns...)
	if plan.Operation != "detail" {
		required = []string{plan.Group}
		if plan.Operation != "count" {
			required = append(required, plan.Measure)
		}
	}
	for _, filter := range plan.Filters {
		required = append(required, filter.Field)
	}
	for _, field := range required {
		if !fields[field] {
			return nil, fmt.Errorf("column %q is outside the selected report tables", field)
		}
	}
	return selected, nil
}

func bindReport(ctx context.Context, state *appState, input *reportInput) error {
	if len(input.SharedFilters) > 4 {
		return errors.New("use up to four dashboard filters")
	}
	for _, filter := range input.SharedFilters {
		if _, err := filter.value(); err != nil {
			return err
		}
	}
	if !governedMode() && input.Snapshot == "" && input.Join == "" && len(input.SharedFilters) == 0 {
		return nil
	}
	if state == nil || input.Snapshot == "" {
		return errors.New("inspect the database before choosing a join")
	}
	c, err := state.reportCatalog(ctx, input.Snapshot, input.Table, input.Join != "")
	if err != nil {
		return err
	}
	if c.SourceID != "" && c.SourceID != scopedSourceIdentity(ctx, input.inspection) {
		return errors.New("report snapshot belongs to another source")
	}
	plan := input.reportPlan
	plan.Filters = input.effectiveFilters()
	input.join, err = validateReportCatalog(c, plan)
	if err != nil {
		return err
	}
	return enforceReportPolicy(ctx, c, input)
}

func sqlDateGroup(engine, field, unit string) string {
	if usesSQLite(engine) {
		switch unit {
		case "week":
			return "date(" + field + ", '-' || ((CAST(strftime('%w', " + field + ") AS INTEGER) + 6) % 7) || ' days')"
		case "month":
			return "strftime('%Y-%m-01', CASE WHEN " + field + " GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]' THEN " + field + " || '-01' ELSE " + field + " END)"
		default:
			return "date(" + field + ")"
		}
	}
	if engine == "mysql" {
		switch unit {
		case "week":
			return "DATE_SUB(DATE(" + field + "), INTERVAL WEEKDAY(" + field + ") DAY)"
		case "month":
			return "DATE_FORMAT(CASE WHEN CAST(" + field + " AS CHAR) REGEXP '^[0-9]{4}-[0-9]{2}$' THEN CONCAT(" + field + ", '-01') ELSE " + field + " END, '%Y-%m-01')"
		default:
			return "DATE(" + field + ")"
		}
	}
	if unit == "month" {
		text := "CAST(" + field + " AS text)"
		field = "CASE WHEN " + text + " ~ '^[0-9]{4}-[0-9]{2}$' THEN " + text + " || '-01' ELSE " + text + " END"
	}
	return "to_char(date_trunc('" + unit + "', CAST(" + field + " AS timestamp)), 'YYYY-MM-DD')"
}
