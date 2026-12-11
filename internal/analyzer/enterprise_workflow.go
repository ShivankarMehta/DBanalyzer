package analyzer

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const joinPathExample = "Show join path from customers to products via orders"
const netWorkflowExample = "Reconcile settled payments and refunded merchandise in March 2026"

var joinPathQuestion = regexp.MustCompile(`(?i)^show join path from ([a-z][a-z0-9_]*) to ([a-z][a-z0-9_]*)(?: via ([a-z][a-z0-9_]*))?[?.]?$`)
var netWorkflowQuestion = regexp.MustCompile(`(?i)^reconcile settled payments and refunded merchandise in ([a-z]+ [0-9]{4})[?.]?$`)

type enterpriseEdge struct {
	From string `json:"from"`
	reportJoin
}

type enterpriseStep struct {
	Name       string  `json:"name"`
	Status     string  `json:"status"`
	SQL        string  `json:"sql,omitempty"`
	Parameters []any   `json:"parameters,omitempty"`
	Rows       [][]any `json:"rows,omitempty"`
	Message    string  `json:"message,omitempty"`
}

type enterpriseWorkflow struct {
	Status       string             `json:"status"`
	Path         []enterpriseEdge   `json:"path,omitempty"`
	Alternatives [][]enterpriseEdge `json:"alternatives,omitempty"`
	PathIDs      []string           `json:"path_ids,omitempty"`
	Steps        []enterpriseStep   `json:"steps,omitempty"`
}

func enterprisePathID(path []enterpriseEdge) string {
	parts := make([]string, 0, len(path))
	for _, edge := range path {
		parts = append(parts, edge.ID)
	}
	return contentID(parts...)
}

func findEnterprisePaths(c catalog, allowed []string, from, to string) [][]enterpriseEdge {
	return findEnterprisePathsVia(c, allowed, from, to, "")
}

func findEnterprisePathsVia(c catalog, allowed []string, from, to, via string) [][]enterpriseEdge {
	const maxHops, maxRoutes, maxAlternatives = 4, 2048, 2
	type route struct {
		table      string
		edges      []enterpriseEdge
		visitedVia bool
	}
	if from == to {
		return nil
	}
	queue := []route{{table: from, visitedVia: via == "" || via == from}}
	var paths [][]enterpriseEdge
	depth := map[string]int{from: 0}
	adjacency := make(map[string][]reportJoin)
	for i := 0; i < len(queue); i++ {
		current := queue[i]
		if len(current.edges) == maxHops || len(paths) > 0 && len(current.edges) >= len(paths[0]) {
			break
		}
		joins, cached := adjacency[current.table]
		if !cached {
			joins = declaredJoins(c, current.table)
			adjacency[current.table] = joins
		}
		for _, join := range joins {
			if len(allowed) > 0 && (!slices.Contains(allowed, current.table) || !slices.Contains(allowed, join.Table)) {
				continue
			}
			if join.Table == from || slices.ContainsFunc(current.edges, func(edge enterpriseEdge) bool { return edge.Table == join.Table }) {
				continue
			}
			n := len(current.edges) + 1
			if via == "" {
				if seen, ok := depth[join.Table]; ok && seen < n {
					continue
				}
				depth[join.Table] = n
			}
			visitedVia := current.visitedVia || join.Table == via
			if join.Table == to && !visitedVia || join.Table != to && len(queue) >= maxRoutes {
				continue
			}
			next := append(slices.Clone(current.edges), enterpriseEdge{current.table, join})
			if join.Table == to {
				paths = append(paths, next)
				if len(paths) == maxAlternatives {
					return paths
				}
			} else {
				queue = append(queue, route{join.Table, next, visitedVia})
			}
		}
	}
	return paths
}

func enterpriseFrom(c catalog, engine string, path []enterpriseEdge) string {
	quote := func(name string) string { return quoteReportIdentifier(engine, name) }
	table := func(name string, index int) string {
		namespace := "main"
		if engine == "mysql" {
			namespace = c.Database
		}
		if engine == "postgresql" {
			namespace = "public"
		}
		for _, obj := range c.Objects {
			if obj.Name == name && obj.Namespace != "" {
				namespace = obj.Namespace
				break
			}
		}
		return fmt.Sprintf("%s.%s AS j%d", quote(namespace), quote(name), index)
	}
	source := table(path[0].From, 0)
	for i, edge := range path {
		var conditions []string
		for _, pair := range edge.Pairs {
			conditions = append(conditions, fmt.Sprintf("j%d.%s = j%d.%s", i, quote(pair.From), i+1, quote(pair.To)))
		}
		source += "\nJOIN " + table(edge.Table, i+1) + " ON " + strings.Join(conditions, " AND ")
	}
	return source
}

func joinPreviewStep(c catalog, engine string, path []enterpriseEdge) enterpriseStep {
	first, last := path[0], path[len(path)-1]
	quote := func(name string) string { return quoteReportIdentifier(engine, name) }
	var columns []string
	for i, pair := range first.Pairs {
		columns = append(columns, fmt.Sprintf("j0.%s AS start_key_%d", quote(pair.From), i+1))
	}
	for i, pair := range last.Pairs {
		columns = append(columns, fmt.Sprintf("j%d.%s AS end_key_%d", len(path), quote(pair.To), i+1))
	}
	order := make([]string, len(columns))
	for i := range order {
		order[i] = strconv.Itoa(i + 1)
	}
	return enterpriseStep{Name: "Preview distinct linked keys (up to 100)", Status: "ready",
		SQL: "SELECT DISTINCT " + strings.Join(columns, ", ") + "\nFROM " + enterpriseFrom(c, engine, path) +
			"\nORDER BY " + strings.Join(order, ", ") + "\nLIMIT 100"}
}

func refundWorkflowSteps(c catalog, engine string, allowed []string, month time.Time) ([]enterpriseStep, error) {
	for table, fields := range map[string][]string{
		"order_payments": {"amount_cents", "paid_at", "status"},
		"order_returns":  {"quantity", "requested_on", "status"},
		"products":       {"price_cents"},
	} {
		if _, err := validateReportCatalog(c, reportPlan{Table: table, Operation: "detail", Columns: fields}); err != nil {
			return nil, fmt.Errorf("the reconciliation needs %s and its expected amount, date, or status fields", table)
		}
	}
	paths := findEnterprisePaths(c, allowed, "order_returns", "products")
	if len(paths) != 1 || len(paths[0]) != 2 || paths[0][0].Table != "order_items" ||
		(len(allowed) > 0 && !slices.Contains(allowed, "order_payments")) {
		return nil, errors.New("confirm order_payments, order_returns, order_items and products with their declared joins")
	}
	params := []any{month.Format(time.DateOnly), month.AddDate(0, 1, 0).Format(time.DateOnly)}
	args := []string{"?", "?", "?"}
	if engine == "postgresql" {
		args = []string{"$1", "$2", "$3"}
	}
	refunds := "SELECT COALESCE(SUM(j0.quantity * j2.price_cents), 0)\nFROM " + enterpriseFrom(c, engine, paths[0]) +
		"\nWHERE j0.requested_on >= " + args[0] + " AND j0.requested_on < " + args[1] + " AND j0.status = " + args[2]
	quote := func(name string) string { return quoteReportIdentifier(engine, name) }
	ns := "main"
	if engine == "postgresql" {
		ns = "public"
	}
	if engine == "mysql" {
		ns = c.Database
	}
	for _, o := range c.Objects {
		if o.Name == "order_payments" && o.Namespace != "" {
			ns = o.Namespace
		}
	}
	paid := "SELECT COALESCE(SUM(amount_cents), 0)\nFROM " + quote(ns) + "." + quote("order_payments") +
		"\nWHERE paid_at >= " + args[0] + " AND paid_at < " + args[1] + " AND status = " + args[2]
	return []enterpriseStep{
		{Name: "Settled payments by payment date", Status: "ready", SQL: paid, Parameters: append(slices.Clone(params), "settled")},
		{Name: "Refunded merchandise by return request date", Status: "ready", SQL: refunds, Parameters: append(slices.Clone(params), "refunded")},
		{Name: "Subtract merchandise value from settled payments", Status: "waiting", Message: "Uses both verified totals. This reconciles merchandise value and settled payments. Cash refund amounts require a separate measure."},
	}, nil
}

func executeEnterpriseSteps(ctx context.Context, db sqlRowQuerier, steps []enterpriseStep, reconcile bool) bool {
	var totals []int64
	for i := range steps {
		step := &steps[i]
		if step.SQL == "" {
			break
		}
		rows, err := querySQLRows(ctx, db, step.SQL, step.Parameters...)
		if err == nil && reconcile {
			if len(rows) != 1 || len(rows[0]) != 1 {
				err = errors.New("expected one total")
			} else {
				value, parseErr := strconv.ParseInt(fmt.Sprint(reportCell(rows[0][0])), 10, 64)
				if parseErr != nil || value < 0 {
					err = errors.New("expected a nonnegative total in cents")
				} else {
					totals = append(totals, value)
				}
			}
		}
		if err != nil {
			step.Status, step.Message = "failed", "The query or result check failed. Later steps were skipped."
			for j := i + 1; j < len(steps); j++ {
				steps[j].Status = "skipped"
			}
			return false
		}
		for _, row := range rows {
			for i, value := range row {
				row[i] = reportCell(value)
			}
		}
		step.Status, step.Rows = "passed", rows
	}
	if reconcile {
		last := &steps[len(steps)-1]
		if len(totals) != 2 {
			last.Status, last.Message = "failed", "Reconciliation requires two verified totals."
			return false
		}
		last.Status, last.Rows = "passed", [][]any{{totals[0] - totals[1]}}
	}
	return true
}

func (s *appState) runEnterpriseWorkflow(ctx context.Context, input nlAnalyticsRequest, result nlAnalyticsResult) (nlAnalyticsResult, bool, error) {
	match, monthly := joinPathQuestion.FindStringSubmatch(result.Question), netWorkflowQuestion.FindStringSubmatch(result.Question)
	if match == nil && monthly == nil {
		return result, false, nil
	}
	if governedMode() {
		return result, true, errors.New("multi-table workflows are unavailable under the active data policy")
	}
	c, err := s.loadCatalog(ctx, input.Snapshot)
	if err != nil {
		return result, true, err
	}
	if input.Engine == "" && c.DemoID != "" {
		input.Engine = c.DemoID
	}
	if c.SourceID == "" || c.SourceID != scopedSourceIdentity(ctx, input.inspection) {
		return result, true, errors.New("the inspected snapshot belongs to another source")
	}
	engine := c.Engine
	if engine != "sqlite" && engine != "mysql" && engine != "postgresql" {
		return result, true, errors.New("this workflow requires a SQLite, MySQL, or PostgreSQL source")
	}
	workflow := &enterpriseWorkflow{Status: "ready"}
	result.Enterprise, result.Dialect, result.ClarifyQuestion, result.Ambiguous = workflow, engine, "", false
	if match != nil {
		from, to, via := strings.ToLower(match[1]), strings.ToLower(match[2]), strings.ToLower(match[3])
		paths := findEnterprisePathsVia(c, input.AllowedTables, from, to, via)
		if input.EnterprisePath != "" {
			index := slices.IndexFunc(paths, func(path []enterpriseEdge) bool { return enterprisePathID(path) == input.EnterprisePath })
			if index < 0 {
				return result, true, errors.New("the selected path is no longer available through the confirmed tables")
			}
			paths = paths[index : index+1]
		}
		switch len(paths) {
		case 0:
			workflow.Status, result.Answer = "unavailable", "No permitted declared join path was found within four joins."
		case 1:
			workflow.Path, workflow.Steps = paths[0], []enterpriseStep{joinPreviewStep(c, engine, paths[0])}
			result.Answer = "Found a declared join path. The preview shows distinct linked keys."
		default:
			workflow.Status, workflow.Alternatives = "clarify", paths
			for _, path := range paths {
				workflow.PathIDs = append(workflow.PathIDs, enterprisePathID(path))
			}
			result.Answer = "More than one join path is available. Choose the relationships that match your question."
		}
	} else {
		month, err := time.Parse("January 2006", monthly[1])
		if err != nil || month.Year() == 0 || month.Year() == 9999 {
			return result, true, errors.New("enter a month and year")
		}
		workflow.Steps, err = refundWorkflowSteps(c, engine, input.AllowedTables, month)
		if err != nil {
			return result, true, err
		}
		result.Answer = "Review the two totals and their reconciliation. Amounts are in cents."
	}
	if input.Execute && len(workflow.Steps) > 0 {
		queryCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		var db *sql.DB
		var release func()
		if usesSQLite(input.Engine) {
			_, db, release, err = leaseSQLite(queryCtx, input.inspection)
		} else {
			db, release, err = leaseSQL(queryCtx, input.inspection)
		}
		if err != nil {
			return result, true, err
		}
		defer release()
		tx, err := db.BeginTx(queryCtx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return result, true, err
		}
		defer tx.Rollback()
		workflow.Status = "passed"
		if !executeEnterpriseSteps(queryCtx, tx, workflow.Steps, monthly != nil) {
			workflow.Status = "failed"
		}
	}
	return result, true, nil
}
