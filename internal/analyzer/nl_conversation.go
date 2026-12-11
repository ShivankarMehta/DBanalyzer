package analyzer

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
)

const revenueExample = "How much revenue did we make in March 2026?"
const adCostExample = "What was our advertising cost per order?"

const monthPhrase = `(January|February|March|April|May|June|July|August|September|October|November|December) ([0-9]{4})(?: for customer ([0-9]{1,15}))?`

var (
	revenueQuestion = regexp.MustCompile(`(?i)^(?:how much revenue did we make|show revenue|what was our revenue) in ` + monthPhrase + `[?.]?$`)
	countQuestion   = regexp.MustCompile(`(?i)^how many orders were placed in ` + monthPhrase + `[?.]?$`)
	adCostQuestion  = regexp.MustCompile(`(?i)^(?:what was our|what is our|show) (?:advertising|ad) cost per order(?: in ` + monthPhrase + `)?[?.]?$`)
)

type nlChoice struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

type nlConversation struct {
	Status             string                 `json:"status"`
	Message            string                 `json:"message"`
	Definition         string                 `json:"definition,omitempty"`
	Choice             string                 `json:"choice,omitempty"`
	Choices            []nlChoice             `json:"choices,omitempty"`
	Parameters         []any                  `json:"parameters,omitempty"`
	Policy             []metricPolicyEvidence `json:"policy_evidence,omitempty"`
	plan               *reportPlan
	definitionConflict bool
}

func storeConversation(c catalog, allowed []string, glossary []workspaceItem, question, choice string) (*nlConversation, error) {
	match := revenueQuestion.FindStringSubmatch(question)
	kind := "revenue"
	if match == nil {
		match, kind = countQuestion.FindStringSubmatch(question), "count"
	}
	if match == nil {
		match, kind = adCostQuestion.FindStringSubmatch(question), "ad-cost"
	}
	if match == nil {
		return nil, nil
	}
	var start time.Time
	if match[1] != "" {
		var err error
		start, err = time.Parse("January 2006", match[1]+" "+match[2])
		if err != nil || start.Year() == 0 || start.Year() == 9999 {
			return nil, errors.New("choose a valid month and year")
		}
	}
	customer := match[3]
	type candidate struct {
		nlChoice
		plan reportPlan
	}
	makePlan := func(table, date, measure string) reportPlan {
		plan := reportPlan{Table: table, Group: date, DateGroup: "month", Operation: "sum", Measure: measure, Order: "category", Chart: "bar", Unit: "cents"}
		if measure == "" {
			plan.Operation, plan.Unit = "count", ""
		}
		if !start.IsZero() {
			plan.Filters = []reportFilter{
				{Field: date, Operator: "gte", Type: "date", Value: start.Format(time.DateOnly)},
				{Field: date, Operator: "lt", Type: "date", Value: start.AddDate(0, 1, 0).Format(time.DateOnly)},
			}
		}
		return plan
	}
	addCustomer := func(plan *reportPlan, field string) {
		if customer != "" {
			plan.Filters = append(plan.Filters, reportFilter{Field: field, Operator: "eq", Type: "number", Value: customer})
		}
	}
	valid := func(plan reportPlan) bool {
		_, err := validateReportCatalog(c, plan)
		return err == nil && enforceAllowedTables(&plan, allowed, c.Objects) == nil
	}
	if kind != "revenue" {
		plan := makePlan("orders", "placed_at", "")
		addCustomer(&plan, "customer_id")
		result := &nlConversation{Status: "unavailable", Message: "Store orders has order records but no advertising spend data. Cost per order needs spend for the same period. Cost per ad-attributed order also needs attribution data."}
		if kind == "count" || choice == "order-count" {
			if !valid(plan) {
				return &nlConversation{Status: "unavailable", Message: "The orders table and its date fields are needed for this count. Check the confirmed tables."}, nil
			}
			return &nlConversation{Status: "ready", Message: "Count orders by the date they were placed.", Choice: choice, plan: &plan}, nil
		}
		if choice != "" {
			return nil, errors.New("choose an available answer option")
		}
		if valid(plan) {
			result.Choices = []nlChoice{{"order-count", "Show order count", "Count the available orders without calculating advertising cost."}}
		}
		return result, nil
	}
	gross := makePlan("order_payment_summary", "placed_at", "total_cents")
	addCustomer(&gross, "customer_id")
	paid := makePlan("order_payments", "paid_at", "amount_cents")
	paid.Filters = append(paid.Filters, reportFilter{Field: "status", Operator: "eq", Type: "text", Value: "settled"})
	if customer != "" {
		for _, join := range declaredJoins(c, paid.Table) {
			if join.Table == "orders" && !join.Fanout {
				paid.Join = join.ID
				break
			}
		}
		addCustomer(&paid, joinedFieldPrefix+"customer_id")
	}
	candidates := []candidate{
		{nlChoice{"gross", "Gross order value", "Sum order totals by order date, regardless of payment status."}, gross},
		{nlChoice{"settled", "Settled payments", "Sum settled payments by the date they were paid."}, paid},
	}
	result := &nlConversation{Status: "clarify", Message: "Which definition of revenue should I use?"}
	for _, option := range candidates {
		if valid(option.plan) {
			result.Choices = append(result.Choices, option.nlChoice)
		}
	}
	if len(result.Choices) == 0 {
		result.Status, result.Message = "unavailable", "The confirmed tables do not provide a supported revenue measure and date for this question."
	}
	selected := choice
	var metric *workspaceItem
	if choice == "" {
		var savedTerm *workspaceItem
		multiple := false
		for _, term := range glossary {
			if strings.EqualFold(strings.TrimSpace(term.Label), "revenue") {
				if savedTerm != nil {
					multiple = true
					break
				}
				copy := term
				savedTerm = &copy
			}
		}
		if multiple {
			result.definitionConflict = true
			result.Message = "The workspace has multiple Revenue definitions. Which should I use?"
		} else if savedTerm != nil {
			result.Definition = savedTerm.Definition
			definition := strings.TrimSuffix(strings.ToLower(strings.TrimRight(strings.TrimSpace(savedTerm.Definition), ".")), " only")
			for _, candidate := range candidates {
				if !valid(candidate.plan) {
					continue
				}
				if savedTerm.Plan == nil && strings.EqualFold(definition, candidate.Label) {
					selected = candidate.ID
				} else if savedTerm.Plan != nil && savedTerm.Plan.Operation == "sum" &&
					savedTerm.Plan.Table == candidate.plan.Table && savedTerm.Plan.Measure == candidate.plan.Measure {
					selected, metric = candidate.ID, savedTerm
				}
			}
		}
	}
	for _, candidate := range candidates {
		if selected != candidate.ID || !valid(candidate.plan) {
			continue
		}
		if metric != nil {
			if err := applyBusinessMetric(&candidate.plan, []workspaceItem{*metric}); err != nil || !valid(candidate.plan) {
				result.definitionConflict = true
				result.Message = "The saved Revenue metric conflicts with this request. Choose a definition for this question."
				return result, nil
			}
		}
		result.Status, result.Message, result.Choice, result.plan = "ready", candidate.Description, selected, &candidate.plan
		return result, nil
	}
	if choice != "" {
		return nil, errors.New("choose a revenue definition available through the confirmed tables")
	}
	return result, nil
}

func runConversationFixtures(ctx context.Context, db *sql.DB) ([]record, error) {
	c, err := sqlFixtureCatalog(ctx, db)
	if err != nil {
		return nil, err
	}
	cases := []struct {
		question, initial, choice string
		expected                  [][]any
	}{
		{revenueExample, "clarify", "gross", [][]any{{"2026-03-01", 14000}}},
		{revenueExample, "clarify", "settled", [][]any{{"2026-03-01", 10000}}},
		{"How much revenue did we make in March 2026 for customer 1?", "clarify", "gross", [][]any{{"2026-03-01", 6000}}},
		{"How much revenue did we make in March 2026 for customer 1?", "clarify", "settled", [][]any{{"2026-03-01", 10000}}},
		{"How many orders were placed in March 2026?", "ready", "", [][]any{{"2026-03-01", 2}}},
		{"How many orders were placed in May 2026?", "ready", "", [][]any{}},
		{adCostExample, "unavailable", "", nil},
		{"What was our advertising cost per order in March 2026?", "unavailable", "order-count", [][]any{{"2026-03-01", 2}}},
	}
	results := make([]record, 0, len(cases))
	for _, test := range cases {
		initial, err := storeConversation(c, nil, nil, test.question, "")
		if err != nil {
			return nil, err
		}
		passed := initial.Status == test.initial
		if test.initial != "ready" {
			passed = passed && initial.plan == nil
		}
		if test.choice != "" {
			passed = passed && slices.ContainsFunc(initial.Choices, func(choice nlChoice) bool { return choice.ID == test.choice })
		}
		result := record{"question": test.question, "expected_first": test.initial, "first": initial.Status, "message": initial.Message, "choice": test.choice}
		if test.expected != nil {
			next, err := storeConversation(c, nil, nil, test.question, test.choice)
			if err != nil {
				return nil, err
			}
			if next.plan == nil {
				passed = false
			} else {
				join, err := validateReportCatalog(c, *next.plan)
				if err != nil {
					return nil, err
				}
				f := sqlFixture{id: "conversation", question: test.question, expected: test.expected}
				check := f.evaluatePlan(ctx, db, *next.plan, join, time.Now())
				passed = passed && check.Status == "passed"
				result["query"] = check
			}
		}
		result["passed"] = passed
		results = append(results, result)
	}
	return results, nil
}

func (s *appState) runStoreConversation(ctx context.Context, input nlAnalyticsRequest, result nlAnalyticsResult) (nlAnalyticsResult, bool, error) {
	if !revenueQuestion.MatchString(result.Question) && !countQuestion.MatchString(result.Question) && !adCostQuestion.MatchString(result.Question) {
		return result, false, nil
	}
	c, err := s.loadCatalog(ctx, input.Snapshot)
	if err != nil {
		return result, true, err
	}
	if c.DemoID != "demo" {
		if !revenueQuestion.MatchString(result.Question) || (c.Engine != "sqlite" && c.Engine != "mysql" && c.Engine != "postgresql") {
			return result, false, nil
		}
		available, err := storeConversation(c, nil, nil, result.Question, "")
		if err != nil {
			return result, true, err
		}
		if len(available.Choices) == 0 {
			return result, false, nil
		}
	}
	if c.SourceID != "" && c.SourceID != scopedSourceIdentity(ctx, input.inspection) {
		return result, true, errors.New("the inspected snapshot belongs to another source")
	}
	conversation, err := storeConversation(c, input.AllowedTables, result.Glossary, result.Question, input.ConversationChoice)
	if err != nil {
		return result, true, err
	}
	if revenueQuestion.MatchString(result.Question) && !governedMode() && !input.publicDemo {
		policies, policyErr := s.revenuePolicies(ctx, input.Snapshot)
		if policyErr != nil {
			return result, true, errors.New("could not read workspace revenue definitions")
		}
		conversation, err = applyRevenuePolicies(c, input.AllowedTables, result.Glossary, result.Question, input.ConversationChoice, conversation, policies)
		if err != nil {
			return result, true, err
		}
	}
	result.Conversation, result.Answer = conversation, conversation.Message
	result.Ambiguous, result.ClarifyQuestion = conversation.Status == "clarify", ""
	if result.Ambiguous {
		result.ClarifyQuestion = conversation.Message
	}
	if conversation.plan != nil {
		plan := *conversation.plan
		report := reportInput{inspection: input.inspection, Snapshot: input.Snapshot, reportPlan: plan}
		if err := bindReport(ctx, s, &report); err != nil {
			return result, true, err
		}
		result.Plan, result.Chart = &plan, plan.Chart
		result.Dialect = c.Engine
		result.UsedObjects = []string{plan.Table}
		if report.join != nil {
			result.UsedObjects = append(result.UsedObjects, report.join.Table)
		}
		if input.Execute {
			queryCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			data, err := buildReport(queryCtx, report)
			if err != nil {
				return result, true, err
			}
			result.Evidence, result.SQL = &data, data.SQL
			conversation.Parameters = data.Parameters
			if len(data.Rows) == 0 {
				conversation.Status, result.Answer = "empty", "No records matched the selected definition and filters."
			} else {
				conversation.Status = "answered"
			}
		} else {
			command, err := previewReportCommand(report)
			if err != nil {
				return result, true, err
			}
			result.SQL = command.SQL
			conversation.Parameters = command.Parameters
		}
	}
	if !input.publicDemo && (input.Action != "link" || conversation.plan == nil) {
		result.SessionID, result.Turns, _ = s.saveNLAnalyticsTurn(ctx, input, result)
	}
	return result, true, nil
}
