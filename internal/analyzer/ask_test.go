package analyzer

import (
	"strings"
	"testing"
)

func TestUnifiedAskRejectsMixedInputs(t *testing.T) {
	state, _, _ := workflowSource(t)
	input := askRequest{Mode: "sql", Report: &reportDraftInput{Snapshot: "example"}, Document: &documentQuestion{Engine: "mariadb"}}
	if _, err := state.askWorkspace(t.Context(), input); err == nil {
		t.Fatal("mixed question payload was accepted")
	}
	t.Setenv("ANALYZER_DATA_POLICIES", `[]`)
	if _, err := state.askWorkspace(t.Context(), askRequest{Mode: "document", Document: &documentQuestion{}}); err == nil || !strings.Contains(err.Error(), "data policy") {
		t.Fatalf("governed document access: %v", err)
	}
}

func TestSemanticMapDerivesMeaningsAndProtectsDatabaseComments(t *testing.T) {
	state, _, c := workflowSource(t)
	result, err := state.semanticMap(t.Context(), c.SnapshotID, "orders", false)
	if err != nil {
		t.Fatal(err)
	}
	fields := result["columns"].([]semanticMeaning)
	if len(fields) == 0 || result["table"].(semanticMeaning).Origin != "inferred" {
		t.Fatal("expected automatic descriptions")
	}
	table := semanticMeaning{Name: "orders", Origin: "inferred"}
	known := []semanticMeaning{{Name: "region", Origin: "database comment"}, {Name: "amount", Origin: "inferred"}}
	output, err := parseSemanticSuggestions(`{"table":"Order records","columns":{"region":"Overwrite","amount":"Order amount","unknown":"Fake"}}`, table, known)
	if err != nil || output.Table != "Order records" || len(output.Columns) != 1 || output.Columns["amount"] != "Order amount" {
		t.Fatalf("unexpected vetted semantic suggestions: %+v %v", output, err)
	}
}

func TestMariaDocumentPartitionUsesValidatedDimension(t *testing.T) {
	table, err := mariaDocumentTable(768)
	if err != nil || table != "`dbanalyzer_document_chunks_768`" {
		t.Fatalf("unexpected vector table %q: %v", table, err)
	}
	for _, dimension := range []int{-1, 0, 20000} {
		if _, err := mariaDocumentTable(dimension); err == nil {
			t.Fatalf("accepted dimension %d", dimension)
		}
	}
}
