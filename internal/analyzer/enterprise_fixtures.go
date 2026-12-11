package analyzer

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

func runEnterpriseFixtures(ctx context.Context, db *sql.DB) ([]record, error) {
	c, err := sqlFixtureCatalog(ctx, db)
	if err != nil {
		return nil, err
	}
	var results []record
	question := revenueExample
	for _, example := range []struct {
		policy, choice string
		total          int64
	}{
		{"Revenue means gross order value by order date.", "gross", 14000},
		{"Revenue means settled payments by payment date.", "settled", 10000},
	} {
		base, err := storeConversation(c, nil, nil, question, "")
		if err != nil {
			return nil, err
		}
		grounded, err := applyRevenuePolicies(c, nil, nil, question, "", base, revenuePolicyPassages("Finance policy", 1, example.policy))
		if err != nil {
			return nil, err
		}
		f := sqlFixture{id: "enterprise-policy", question: question, expected: [][]any{{"2026-03-01", example.total}}}
		passed := grounded.Choice == example.choice && len(grounded.Policy) > 0 && grounded.plan != nil
		var check sqlFixtureResult
		if passed {
			check = f.evaluatePlan(ctx, db, *grounded.plan, nil, time.Now())
			passed = check.Status == "passed"
		}
		results = append(results, record{"name": "Apply cited policy: " + example.choice, "passed": passed, "policy": grounded.Policy, "query": check})
	}
	metric := workspaceItem{Label: "Revenue", Definition: "Gross order value."}
	base, err := storeConversation(c, nil, []workspaceItem{metric}, question, "")
	if err != nil {
		return nil, err
	}
	conflict, err := applyRevenuePolicies(c, nil, []workspaceItem{metric}, question, "", base, revenuePolicyPassages("Finance policy", 1, "Revenue means settled payments by payment date."))
	if err != nil {
		return nil, err
	}
	results = append(results, record{"name": "Conflicting policy and glossary require a choice", "passed": conflict.Status == "clarify" && conflict.plan == nil})
	paths := findEnterprisePaths(c, nil, "customers", "products")
	var step enterpriseStep
	passed := len(paths) == 1 && len(paths[0]) == 3 && paths[0][0].Table == "orders" && paths[0][1].Table == "order_items"
	if passed {
		steps := []enterpriseStep{joinPreviewStep(c, "sqlite", paths[0])}
		passed = executeEnterpriseSteps(ctx, db, steps, false) && len(steps[0].Rows) == 4
		step = steps[0]
	}
	results = append(results, record{"name": "Discover bridge tables and run the joined-key preview", "passed": passed, "path": paths, "steps": []enterpriseStep{step}})
	month := time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC)
	steps, err := refundWorkflowSteps(c, "sqlite", nil, month)
	if err != nil {
		return nil, err
	}
	passed = executeEnterpriseSteps(ctx, db, steps, true) && fmt.Sprint(steps[2].Rows) == "[[6000]]"
	results = append(results, record{"name": "Validate both inputs and reconcile the March totals", "passed": passed, "steps": steps})
	for _, dialect := range []string{"mysql", "postgresql"} {
		copy := c
		copy.Database = "store"
		steps, err := refundWorkflowSteps(copy, dialect, nil, month)
		if err != nil {
			return nil, err
		}
		placeholder, qualifier := "?", "`store`."
		if dialect == "postgresql" {
			placeholder, qualifier = "$3", `"public".`
		}
		passed := strings.Contains(steps[0].SQL, qualifier) && strings.Contains(steps[1].SQL, placeholder) && len(steps[1].Parameters) == 3
		results = append(results, record{"name": dialect + " SQL generation (compile check)", "passed": passed, "steps": steps})
	}
	return results, nil
}
