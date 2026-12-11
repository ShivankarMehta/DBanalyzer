package analyzer

import (
	"context"
	"testing"
	"time"
)

func TestAssistantMemoryIsPrivateAndExpires(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	user := func(id, workspace string) context.Context {
		return context.WithValue(t.Context(), workspaceScopeKey{}, workspaceScope{state: state, id: workspace, user: id})
	}
	owner := user("alice", "shared")
	items, err := state.agentMemory(owner, agentMemoryRequest{Action: "save", agentMemoryItem: agentMemoryItem{
		Kind: "short", Title: "Terminology", Text: "Use the approved store glossary.",
	}})
	if err != nil || len(items) != 1 || time.Until(time.Unix(items[0].Expires, 0)) > 24*time.Hour {
		t.Fatalf("short-term save: %+v, %v", items, err)
	}
	note := items[0]
	note.Kind, note.Text = "long", "Use the reviewed glossary."
	for _, outsider := range []context.Context{user("bob", "shared"), user("alice", "other")} {
		if items, err := state.listAgentMemory(outsider, 4); err != nil || len(items) != 0 {
			t.Fatalf("memory leaked across scopes: %+v, %v", items, err)
		}
		if _, err := state.agentMemory(outsider, agentMemoryRequest{Action: "save", agentMemoryItem: note}); err == nil {
			t.Fatal("unrelated scope edited a note")
		}
	}
	items, err = state.agentMemory(owner, agentMemoryRequest{Action: "save", agentMemoryItem: note})
	if err != nil || len(items) != 1 || items[0].Text != note.Text || time.Until(time.Unix(items[0].Expires, 0)) < 29*24*time.Hour {
		t.Fatalf("long-term update: %+v, %v", items, err)
	}
	if _, err := state.db.Exec("UPDATE assistant_memory SET expires=0"); err != nil {
		t.Fatal(err)
	}
	if items, err := state.listAgentMemory(owner, 4); err != nil || len(items) != 0 {
		t.Fatalf("expired notes entered prompt context: %+v, %v", items, err)
	}
	if err := state.purgeAgentMemory(owner); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := state.db.QueryRow("SELECT COUNT(*) FROM assistant_memory").Scan(&count); err != nil || count != 0 {
		t.Fatalf("expired notes were retained: %d, %v", count, err)
	}
}

func TestCachedDemoReportUsesValidatedPlanAndUserScope(t *testing.T) {
	ctx := t.Context()
	input := reportInput{inspection: inspection{Engine: "demo"}, Snapshot: t.Name(),
		reportPlan: reportPlan{Table: "orders", Group: "customer_id", Operation: "count", Chart: "bar", Order: "value"}}
	first, err := cachedDemoReport(ctx, input)
	if err != nil || first.CacheHit || len(first.Rows) == 0 {
		t.Fatalf("first report: %v, %v", first.CacheHit, err)
	}
	repeat, err := cachedDemoReport(ctx, input)
	if err != nil || !repeat.CacheHit || len(repeat.Rows) != len(first.Rows) {
		t.Fatalf("reused report: %v, %v", repeat.CacheHit, err)
	}
	other := context.WithValue(ctx, workspaceScopeKey{}, workspaceScope{user: "another"})
	if result, err := cachedDemoReport(other, input); err != nil || result.CacheHit {
		t.Fatalf("cross-user cache reuse: %v, %v", result.CacheHit, err)
	}
}
