package analyzer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"go.mongodb.org/mongo-driver/v2/bson"
)

func explainReportPlan(ctx context.Context, input reportInput) (record, error) {
	input = scaleSource(input)
	if _, err := previewReportCommand(input); err != nil {
		return nil, err
	}
	var plan string
	if input.Engine == "mongodb" {
		statement, err := buildMongoStatement(input)
		if err != nil {
			return nil, err
		}
		client, release, err := leaseMongo(ctx, input.Config)
		if err != nil {
			return nil, errors.New("could not connect to the report source")
		}
		defer release()
		db := client.Database(input.Config.Database)
		var result bson.Raw
		err = db.RunCommand(ctx, bson.D{{Key: "explain", Value: bson.D{{Key: "aggregate", Value: input.Table},
			{Key: "pipeline", Value: statement.pipeline}, {Key: "cursor", Value: bson.D{}}}}, {Key: "verbosity", Value: "queryPlanner"}}).Decode(&result)
		if err != nil {
			return nil, errors.New("could not preview the read-only MongoDB query plan")
		}
		plan = result.String()
	} else {
		statement := reportStatement(input)
		prefix := "EXPLAIN QUERY PLAN "
		var db *sql.DB
		var release func()
		var err error
		if usesSQLite(input.Engine) {
			_, db, release, err = leaseSQLite(ctx, input.inspection)
		} else {
			db, release, err = leaseSQL(ctx, input.inspection)
			prefix = "EXPLAIN (FORMAT JSON) "
			if input.Engine == "mysql" {
				prefix = "EXPLAIN FORMAT=JSON "
			}
		}
		if err != nil {
			return nil, errors.New("could not connect to the report source")
		}
		defer release()
		tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return nil, errors.New("could not open a read-only plan preview")
		}
		defer tx.Rollback()
		data, err := rows(ctx, tx, prefix+statement.Query, statement.Args...)
		if err != nil {
			return nil, errors.New("could not preview the query plan; check permissions and selected fields")
		}
		if len(data) == 1 && len(data[0]) == 1 {
			for _, value := range data[0] {
				plan, _ = value.(string)
			}
		}
		if plan == "" {
			raw, _ := json.MarshalIndent(data, "", "  ")
			plan = string(raw)
		}
	}
	lower := strings.ToLower(plan)
	flags := []string{}
	if strings.Contains(lower, "seq scan") || strings.Contains(lower, "collscan") ||
		strings.Contains(lower, "scan source_table") || strings.Contains(lower, "scan joined_table") ||
		strings.Contains(lower, `"access_type": "all"`) {
		flags = append(flags, "The plan includes a table or collection scan. Check the expected rows and selected filters.")
	}
	if strings.Contains(lower, "ixscan") || strings.Contains(lower, "index scan") || strings.Contains(lower, "using index") ||
		strings.Contains(lower, "using covering index") || strings.Contains(lower, `"access_type": "range"`) {
		flags = append(flags, "The plan shows index access.")
	}
	if strings.Contains(lower, `"sort"`) || strings.Contains(lower, "filesort") || strings.Contains(lower, "temp b-tree") {
		flags = append(flags, "The plan shows sorting or temporary work.")
	}
	runes := []rune(plan)
	if len(runes) > 32000 {
		plan = string(runes[:32000]) + "\n… plan truncated"
	}
	return record{"plan": plan, "notes": flags}, nil
}
