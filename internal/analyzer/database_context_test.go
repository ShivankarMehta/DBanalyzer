package analyzer

import (
	"strings"
	"testing"
)

func TestDatabaseContextIsScopedAndRetrieved(t *testing.T) {
	ctx := t.Context()
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	saveCatalog := func(source string, objects ...object) catalog {
		t.Helper()
		entry, err := state.saveCatalog(ctx, catalog{Engine: "sqlite", Database: "test", SourceID: source, Objects: objects})
		if err != nil {
			t.Fatal(err)
		}
		return entry
	}
	first := saveCatalog("one", newObject("orders", "table"))
	second := saveCatalog("two", newObject("orders", "table"))
	rule := "Priority customers are tracked in orders."
	err = state.updateContext(ctx, contextRequest{
		Snapshot: first.SnapshotID, Action: "save",
		contextDocument: contextDocument{Name: "Business rules.md", Text: strings.Repeat("Unrelated descriptions. ", 95) + rule},
	})
	if err != nil {
		t.Fatal(err)
	}
	firstAgain := saveCatalog("one", newObject("orders", "table"), newObject("customers", "table"))
	matches, err := state.relevantContext(ctx, firstAgain.SnapshotID, "Explain priority customers")
	if err != nil || len(matches) != 1 || !strings.Contains(matches[0].Text, rule) || len(matches[0].Text) > 900 {
		t.Fatalf("expected saved relevant excerpt, got %+v (%v)", matches, err)
	}
	other, err := state.relevantContext(ctx, second.SnapshotID, "Explain priority customers")
	if err != nil || len(other) != 0 {
		t.Fatalf("cross-source context: %+v (%v)", other, err)
	}
	docs, err := state.contextDocuments(ctx, first.SnapshotID)
	if err != nil || len(docs) != 1 {
		t.Fatalf("expected one saved document: %+v (%v)", docs, err)
	}
	if err := state.updateContext(ctx, contextRequest{Snapshot: first.SnapshotID, Action: "remove", contextDocument: contextDocument{ID: docs[0].ID}}); err != nil {
		t.Fatal(err)
	}
	matches, err = state.relevantContext(ctx, firstAgain.SnapshotID, "Explain priority customers")
	if err != nil || len(matches) != 0 {
		t.Fatalf("removed context was still available: %+v (%v)", matches, err)
	}
}
