package analyzer

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAgentMCPWorkspaceAndReadOnlyTools(t *testing.T) {
	t.Setenv("ANALYZER_MCP_KEY", "synthetic-agent-test-key-12345")
	t.Setenv("ANALYZER_AGENT_WORKSPACE", "")
	t.Setenv("ANALYZER_AGENT_INVENTORY", `{"sources":{"store":{"engine":"demo","tables":["orders"]}},"allow_test_environment":true}`)
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	httpServer := httptest.NewUnstartedServer(nil)
	_, port, err := net.SplitHostPort(httpServer.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	httpServer.Config.Handler = handler(port, state)
	httpServer.Start()
	defer httpServer.Close()
	t.Setenv("ANALYZER_MCP_URL", httpServer.URL)
	bridge, err := newMCPBridge()
	if err != nil {
		t.Fatal(err)
	}
	invoke := func(tool string, args record) json.RawMessage {
		t.Helper()
		reply, err := bridge.invoke(t.Context(), tool, args)
		if err != nil {
			t.Fatal(err)
		}
		return reply
	}
	raw := invoke("inspect_schema", record{"source": "store"})
	var schema struct {
		Snapshot string `json:"snapshot_id"`
		Tables   []struct{ Name string }
	}
	if err := json.Unmarshal(raw, &schema); err != nil || schema.Snapshot == "" || len(schema.Tables) != 1 || schema.Tables[0].Name != "orders" {
		t.Fatalf("unexpected approved schema: %s %v", raw, err)
	}
	plan := record{"table": "orders", "operation": "detail", "columns": []string{"id", "customer_id"}, "chart": "table"}
	args := record{"source": "store", "snapshot_id": schema.Snapshot, "plan": plan}
	result := invoke("query", args)
	var query struct {
		Rows    [][]any
		Limited bool
	}
	if err := json.Unmarshal(result, &query); err != nil || len(query.Rows) != 25 || !query.Limited {
		t.Fatalf("unexpected read limit: %s %v", result, err)
	}
	if explain := invoke("explain", args); !strings.Contains(string(explain), `"plan"`) {
		t.Fatalf("missing estimate: %s", explain)
	}
	plan["table"] = "customers"
	if _, err := bridge.invoke(t.Context(), "query", args); err == nil {
		t.Fatal("agent queried a table outside its allowlist")
	}
	denied := bridge
	denied.key = "incorrect"
	if _, err := denied.invoke(t.Context(), "list_sources", nil); err == nil {
		t.Fatal("invalid key was accepted")
	}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, httpServer.URL+"/agent-migrations", strings.NewReader(`{"action":"list"}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Origin", httpServer.URL)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Analyzer-Agent-Key", bridge.key)
	reply, err := httpServer.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	reply.Body.Close()
	if reply.StatusCode != 403 {
		t.Fatal("agent key was admitted at the human approval endpoint")
	}

	input := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/list"}
{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_sources","arguments":{}}}
`)
	var output bytes.Buffer
	if err := runMCPStdio(context.Background(), input, &output, bridge); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], "protocolVersion") || !strings.Contains(lines[1], "stage_mysql_migration") ||
		!strings.Contains(lines[2], "store") || strings.Contains(lines[1], "approveAgentMigration") {
		t.Fatalf("unexpected MCP session: %s", output.String())
	}
}

func TestAgentMigrationRequiresApprovedSandbox(t *testing.T) {
	t.Setenv("ANALYZER_AGENT_DB_READ", "synthetic-reader-secret")
	t.Setenv("ANALYZER_AGENT_DB_WRITE", "synthetic-writer-secret")
	input := agentMigration{Source: "reader", Destination: "target", Tables: []transferMapping{{Source: "orders", Destination: "orders"}}}
	inventory := agentInventory{Sources: map[string]agentSource{
		"reader": {Engine: "mysql", Host: "source.example.test", Port: "3306", Database: "source", User: "reader", PasswordEnv: "ANALYZER_AGENT_DB_READ", Tables: []string{"orders"}},
		"target": {Engine: "mariadb", Host: "target.example.test", Port: "3306", Database: "sandbox", User: "writer", PasswordEnv: "ANALYZER_AGENT_DB_WRITE", Tables: []string{"orders"}, MigrationTarget: true},
	}}
	if _, err := buildAgentTransfer(inventory, input); err == nil {
		t.Fatal("non-sandbox migration target was accepted")
	}
	target := inventory.Sources["target"]
	target.Sandbox = true
	inventory.Sources["target"] = target
	if _, err := buildAgentTransfer(inventory, input); err != nil {
		t.Fatal(err)
	}
	input.Tables[0].Destination = "restricted"
	if _, err := buildAgentTransfer(inventory, input); err == nil {
		t.Fatal("restricted destination was accepted")
	}
}
