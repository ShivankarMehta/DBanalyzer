package analyzer

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestTransferReviewContract(t *testing.T) {
	request := transferRequest{
		Engine: "mysql",
		Source: connection{Database: "source"}, Destination: connection{Database: "target"},
		Since: "2026-01-02T03:04:05+09:00", Tables: []transferMapping{{Source: "orders", Destination: "archived_orders", Timestamp: "updated_at"}},
	}
	cutoff, err := transferCutoff(request)
	if err != nil || cutoff != "2026-01-01 18:04:05" {
		t.Fatalf("cutoff = %q, %v", cutoff, err)
	}
	schema := transferSchema{Key: []string{"region", "id"}, Columns: []transferColumn{
		{Name: "region", Type: "varchar(9)", DataType: "varchar", Collation: "utf8mb4_bin"},
		{Name: "id", Type: "bigint unsigned", DataType: "bigint"},
		{Name: "updated_at", Type: "datetime", DataType: "datetime"},
		{Name: "derived", Type: "int", DataType: "int", Extra: "VIRTUAL GENERATED"},
	}}
	plan := transferPlan{Engine: "mysql", Mapping: request.Tables[0], Source: schema, Destination: schema, SourceConfig: request.Source, DestinationConfig: request.Destination}
	columns, err := transferColumns(plan)
	if err != nil || !reflect.DeepEqual(columns, []string{"region", "id", "updated_at"}) {
		t.Fatalf("columns = %v, %v", columns, err)
	}
	query, args := transferSelect(plan, transferQuoted(columns), cutoff, []any{"north", uint64(9223372036854775809)}, 100)
	if !strings.Contains(query, "WHERE `updated_at` >= ? AND (`region`,`id`) > (?,?) ORDER BY `region`,`id` LIMIT 100") ||
		!reflect.DeepEqual(args, []any{cutoff, "north", uint64(9223372036854775809)}) {
		t.Fatalf("query = %s, args = %v", query, args)
	}
	pgPlan := transferPlan{Engine: "postgresql", Mapping: request.Tables[0], Source: schema, Destination: schema,
		SourceConfig: connection{Database: "source", Namespace: "public"}, DestinationConfig: connection{Database: "target", Namespace: "public"}}
	pgQuery, pgArgs := transferSelect(pgPlan, transferQuotedFor("postgresql", columns), cutoff, []any{"north", int64(1)}, 50)
	if !strings.Contains(pgQuery, `"public"."orders"`) || !strings.Contains(pgQuery, `"updated_at" >= $1`) ||
		!strings.Contains(pgQuery, `("region","id") > ($2,$3)`) || !reflect.DeepEqual(pgArgs, []any{cutoff, "north", int64(1)}) {
		t.Fatalf("postgres query = %s, args = %v", pgQuery, pgArgs)
	}
	token := signTransferPreview("workspace-a", request, []transferPlan{plan}, "123")
	request.Preview = token
	if signTransferPreview("workspace-a", request, []transferPlan{plan}, "123") != token ||
		signTransferPreview("workspace-b", request, []transferPlan{plan}, "123") == token {
		t.Fatal("signature is not scoped to the workspace")
	}
	request.Destination.Database = "different"
	if signTransferPreview("workspace-a", request, []transferPlan{plan}, "123") == token {
		t.Fatal("changed destination retained a valid preview")
	}
	plan.Destination.Columns = append([]transferColumn(nil), schema.Columns...)
	plan.Destination.Columns[0].Collation = "utf8mb4_general_ci"
	if _, err := transferColumns(plan); err == nil {
		t.Fatal("incompatible collation passed review")
	}
}

func TestTransferHistoryRecoveryAndWorkspaceIsolation(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	ctx := context.Background()
	scope := func(id string) context.Context {
		return context.WithValue(ctx, workspaceScopeKey{}, workspaceScope{id: id, state: state})
	}
	run := transferRun{ID: "job", Source: "source", Destination: "destination", Started: time.Now(), Status: "running",
		Tables: []transferTableStatus{{Source: "a", Destination: "a", Status: "completed", Copied: 100}, {Source: "b", Destination: "b", Status: "running", Copied: 20, Skipped: 1}, {Source: "c", Destination: "c", Status: "queued"}}}
	data, err := json.Marshal(run)
	if err != nil {
		t.Fatal(err)
	}
	_, err = state.db.Exec("INSERT INTO transfer_runs(id,workspace,started,status,payload) VALUES(?,?,?,?,?)", run.ID, "workspace-a", run.Started.Unix(), run.Status, data)
	if err != nil {
		t.Fatal(err)
	}
	if err := state.recoverTransfers(); err != nil {
		t.Fatal(err)
	}
	list, err := state.listTransfers(scope("workspace-a"))
	if err != nil || len(list) != 1 || list[0].Status != "interrupted" || list[0].Tables[0].Copied != 100 ||
		list[0].Tables[1].Status != "interrupted" || list[0].Tables[1].Skipped != 1 || list[0].Tables[2].Status != "not started" {
		t.Fatalf("history = %+v, %v", list, err)
	}
	other, err := state.listTransfers(scope("workspace-b"))
	if err != nil || len(other) != 0 {
		t.Fatalf("other workspace = %+v, %v", other, err)
	}
}

func TestTransferVerificationCountsMissingAndChangedRows(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	target, err := state.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	if _, err := target.ExecContext(t.Context(), `CREATE TABLE copied (id INTEGER PRIMARY KEY, value TEXT);
		INSERT INTO copied VALUES(1, 'same'), (2, 'changed'), (4, 'destination only')`); err != nil {
		t.Fatal(err)
	}
	key := transferColumn{Name: "id", DataType: "int"}
	plan := transferPlan{Mapping: transferMapping{Destination: "copied"}, Source: transferSchema{Key: []string{"id"}}}
	rows := [][]any{{[]byte("1"), []byte("same")}, {[]byte("2"), []byte("old")}, {[]byte("3"), nil}}
	mismatches, err := verifyTransferBatch(t.Context(), target, plan, transferQuoted([]string{"id", "value"}),
		map[string]int{"id": 0, "value": 1}, map[string]transferColumn{"id": key}, rows)
	if err != nil || mismatches != 2 {
		t.Fatalf("mismatches = %d, %v", mismatches, err)
	}
	retry, err := json.Marshal(retryEndpoint(connection{Host: "example.test", Password: "private-retry-password"}))
	if err != nil || strings.Contains(string(retry), "private-retry-password") {
		t.Fatal("retry metadata included the password")
	}
}
