package analyzer

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestWorkspaceDatabaseLabelUsesTheCatalogName(t *testing.T) {
	label := workspaceDatabaseLabel(
		inspection{Engine: "postgresql", Config: connection{Host: "db.internal", Database: "ledger"}},
		catalog{Database: "ledger", Demo: &demoSpec{Label: "Finance ledger"}},
	)
	if label != "Finance ledger" {
		t.Fatal(label)
	}
	label = workspaceDatabaseLabel(inspection{Engine: "sqlite", Config: connection{Path: `C:\data\orders.db`}}, catalog{})
	if label != "orders.db" {
		t.Fatal(label)
	}
}

func TestWorkspaceKeepsEveryConfiguredDatabase(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	ctx := context.WithValue(t.Context(), workspaceScopeKey{}, workspaceScope{id: "sales-workspace", state: state})
	first := inspection{Engine: "mysql", ConnectorID: "mariadb", Config: connection{Host: "db.internal", Database: "sales", User: "reader", Password: "sales-secret"}}
	second := inspection{Engine: "postgresql", Config: connection{Host: "db.internal", Database: "ledger", User: "reader", Password: "ledger-secret"}}
	if err := state.rememberWorkspaceDatabase(ctx, first, catalog{SourceID: "sales", SnapshotID: "snap-sales", Database: "sales"}); err != nil {
		t.Fatal(err)
	}
	if err := state.rememberWorkspaceDatabase(ctx, second, catalog{SourceID: "ledger", SnapshotID: "snap-ledger", Database: "ledger"}); err != nil {
		t.Fatal(err)
	}
	if err := state.rememberWorkspaceDatabase(ctx, first, catalog{SourceID: "sales", SnapshotID: "snap-sales-2", Database: "sales"}); err != nil {
		t.Fatal(err)
	}
	list, err := state.listWorkspaceDatabases(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].Source != "sales" || list[0].Snapshot != "snap-sales-2" || list[1].Source != "ledger" {
		t.Fatalf("%+v", list)
	}
	encoded, _ := json.Marshal(list)
	if strings.Contains(string(encoded), "secret") || strings.Contains(string(encoded), "password") {
		t.Fatalf("list included a credential: %s", encoded)
	}
	opened, err := state.openWorkspaceDatabase(ctx, "ledger")
	if err != nil || opened.Config.Password != "ledger-secret" || opened.Snapshot != "snap-ledger" {
		t.Fatalf("%+v %v", opened, err)
	}
	other := context.WithValue(t.Context(), workspaceScopeKey{}, workspaceScope{id: "other-workspace", state: state})
	if foreign, err := state.listWorkspaceDatabases(other); err != nil || len(foreign) != 0 {
		t.Fatalf("other workspace saw %+v %v", foreign, err)
	}
	if _, err := state.openWorkspaceDatabase(other, "ledger"); err == nil {
		t.Fatal("other workspace opened a saved database")
	}
}
