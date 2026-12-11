package analyzer

import (
	"slices"
	"testing"
	"time"
)

func TestEnterprisePathViaFindsNonOverlappingRoute(t *testing.T) {
	objectWithLinks := func(name string, targets ...string) object {
		obj := newObject(name, "table")
		for _, target := range targets {
			obj.References = append(obj.References, record{"target_table": target, "column_name": target + "_id", "target_column": "id"})
		}
		return obj
	}
	c := catalog{Engine: "sqlite", Objects: []object{
		objectWithLinks("start", "hub"), objectWithLinks("hub", "waypoint", "end"),
		objectWithLinks("waypoint", "bridge"), objectWithLinks("bridge", "end"), objectWithLinks("end"),
	}}
	paths := findEnterprisePathsVia(c, nil, "start", "end", "waypoint")
	if len(paths) != 1 {
		t.Fatalf("expected one route through the waypoint, got %+v", paths)
	}
	var tables []string
	for _, edge := range paths[0] {
		tables = append(tables, edge.Table)
	}
	if !slices.Equal(tables, []string{"hub", "waypoint", "bridge", "end"}) {
		t.Fatalf("unexpected route %v", tables)
	}
}

func TestRevenuePolicyRequiresCompleteDefinition(t *testing.T) {
	for _, text := range []string{
		"Draft: revenue means settled payments by payment date.",
		"Revenue means settled payments by payment date only for retail orders.",
		"Revenue means gross order value by payment date.",
	} {
		if evidence := revenuePolicyPassages("Policy", 1, text); len(evidence) != 0 {
			t.Errorf("accepted an incomplete or mismatched definition in %q: %+v", text, evidence)
		}
	}
	if evidence := revenuePolicyPassages("Policy", 2, "Finance policy. Revenue means settled payments\nby payment date."); len(evidence) != 1 || evidence[0].Choice != "settled" {
		t.Fatalf("expected a complete wrapped definition: %+v", evidence)
	}
}

func TestEnterpriseFixtureSuite(t *testing.T) {
	db, err := openSQLFixtures(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	results, err := runEnterpriseFixtures(t.Context(), db)
	if err != nil || len(results) != 7 {
		t.Fatalf("results=%+v err=%v", results, err)
	}
	for _, result := range results {
		if result["passed"] != true {
			t.Errorf("check failed: %+v", result)
		}
	}
	c, err := sqlFixtureCatalog(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	if len(findEnterprisePaths(c, []string{"customers", "products"}, "customers", "products")) != 0 {
		t.Fatal("an unapproved bridge table was selected")
	}
	steps, err := refundWorkflowSteps(c, "sqlite", nil, time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	steps[1].SQL = "SELECT amount FROM absent_table"
	if executeEnterpriseSteps(t.Context(), db, steps, true) || steps[0].Status != "passed" || steps[1].Status != "failed" || steps[2].Status != "skipped" {
		t.Fatalf("unexpected step statuses: %+v", steps)
	}
}

func TestNLAnalyticsEnterpriseWorkflows(t *testing.T) {
	s, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.db.Close()
	ctx, c := testDemoCatalog(t, s)
	input := nlAnalyticsRequest{inspection: inspection{Engine: "demo"}, Action: "ask", Question: joinPathExample}
	c.SourceID = scopedSourceIdentity(ctx, input.inspection)
	c, err = s.saveCatalog(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	input.Snapshot = c.SnapshotID
	joined, err := s.runNLAnalytics(ctx, input)
	if err != nil || joined.Enterprise == nil || joined.Enterprise.Status != "passed" || len(joined.Enterprise.Path) != 3 || len(joined.Enterprise.Steps[0].Rows) == 0 {
		t.Fatalf("join result=%+v workflow=%+v err=%v", joined, joined.Enterprise, err)
	}
	input.Question = netWorkflowExample
	workflow, err := s.runNLAnalytics(ctx, input)
	if err != nil || workflow.Enterprise == nil || workflow.Enterprise.Status != "passed" || len(workflow.Enterprise.Steps) != 3 {
		t.Fatalf("workflow result=%+v details=%+v err=%v", workflow, workflow.Enterprise, err)
	}
	input.Action, input.Question = "plan", revenueExample
	if _, err = s.db.Exec(`INSERT INTO local_documents(id,workspace,name,chunks) VALUES ('other','other','Other policy.pdf',1),('ours','ws','Finance policy.pdf',1);
		INSERT INTO local_document_chunks VALUES ('other',0,1,'Revenue means gross order value by order date.',X'00'),
		('ours',0,2,'Revenue means settled payments by payment date.',X'00');`); err != nil {
		t.Fatal(err)
	}
	revenue, err := s.runNLAnalytics(ctx, input)
	if err != nil || revenue.Conversation == nil || revenue.Conversation.Choice != "settled" || revenue.Plan == nil || revenue.Plan.Group != "paid_at" ||
		len(revenue.Conversation.Policy) != 1 || revenue.Conversation.Policy[0].Page != 2 {
		t.Fatalf("expected cited payments plan: %+v conversation=%+v err=%v", revenue, revenue.Conversation, err)
	}
	if err = s.updateContext(ctx, contextRequest{Snapshot: input.Snapshot, Action: "save", contextDocument: contextDocument{Name: "Accounting note", Text: "Revenue means gross order value by order date."}}); err != nil {
		t.Fatal(err)
	}
	conflict, err := s.runNLAnalytics(ctx, input)
	if err != nil || conflict.Conversation == nil || conflict.Conversation.Status != "clarify" || len(conflict.Conversation.Policy) != 2 || conflict.Plan != nil {
		t.Fatalf("expected conflicting cited definitions: %+v conversation=%+v err=%v", conflict, conflict.Conversation, err)
	}
	input.ConversationChoice = "gross"
	gross, err := s.runNLAnalytics(ctx, input)
	if err != nil || gross.Plan == nil || gross.Plan.Group != "placed_at" {
		t.Fatalf("gross override=%+v err=%v", gross, err)
	}
}
