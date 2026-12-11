package analyzer

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestAnalysisBatchesAndSynthesis(t *testing.T) {
	c := catalog{Engine: "sqlite", Database: "Test", Objects: []object{}}
	for _, name := range []string{"accounts", "customers", "invoices", "orders", "products"} {
		item := newObject(name, "table")
		item.Fields = append(item.Fields, record{"description": strings.Repeat("表", 5500)})
		c.Objects = append(c.Objects, item)
	}
	batches, err := analysisBatches(c)
	if err != nil || len(batches) != 10 {
		t.Fatalf("unexpected batches: %d %v", len(batches), err)
	}
	for _, batch := range batches {
		if len(batch) > batchBytes || !utf8.ValidString(batch) {
			t.Fatal("invalid batch")
		}
	}
	calls := 0
	events := []analysisEvent{}
	report, err := analyze(context.Background(), c, batches, func(_ context.Context, messages []message) (string, error) {
		if calls < len(batches) && !strings.Contains(messages[1].Content, batches[calls]) {
			t.Fatal("batch omitted")
		}
		calls++
		return "Expected finding", nil
	}, func(event analysisEvent) error {
		events = append(events, event)
		return nil
	})
	if err != nil || !strings.Contains(report, "Expected finding") || calls != 14 {
		t.Fatalf("unexpected analysis result: %q, %d calls, %v", report, calls, err)
	}
	if len(events) != 11 || events[9].Completed != 10 || events[10].Phase != "synthesis" {
		t.Fatalf("unexpected progress: %+v", events)
	}
}

func TestSingleBatchUsesOneCallAndCountsCompositeKeys(t *testing.T) {
	item := newObject("orders", "table")
	item.References = []record{{"name": "customer_fk"}, {"name": "customer_fk"}, {"name": "store_fk"}}
	item.Indexes = []record{{"name": "customer_index"}, {"name": "customer_index"}}
	c := catalog{Engine: "mysql", Database: "Store", Objects: []object{item}}
	batches, err := analysisBatches(c)
	if err != nil || len(batches) != 1 {
		t.Fatalf("unexpected batching: %v", err)
	}
	calls := 0
	report, err := analyze(context.Background(), c, batches, func(_ context.Context, messages []message) (string, error) {
		calls++
		if !strings.Contains(messages[1].Content, batches[0]) {
			t.Fatal("full catalog missing from prompt")
		}
		return "Analysis result", nil
	}, func(event analysisEvent) error {
		t.Fatalf("unexpected extra stage: %+v", event)
		return nil
	})
	if err != nil || calls != 1 || !strings.Contains(report, "Declared foreign keys: 2") ||
		!strings.Contains(report, "Catalog indexes: 1") {
		t.Fatalf("unexpected report after %d calls: %q, %v", calls, report, err)
	}
}
