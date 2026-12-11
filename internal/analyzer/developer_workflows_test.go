package analyzer

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestDeveloperWebhookRetriesAndSignsMinimalPayload(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	spec, err := draftDevSpec("", devSpec{Rows: 1})
	if err != nil {
		t.Fatal(err)
	}
	id, err := state.createDevEnvironment(t.Context(), spec, 1, seedDevTasks(spec))
	if err != nil {
		t.Fatal(err)
	}
	if err := state.changeDevTask(t.Context(), id, "insert", devTask{ID: 12, Project: 2, Title: "Private row note", Status: "open"}, 1); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANALYZER_DEV_WEBHOOK_URL", "https://hooks.example.test/data")
	const secret = "synthetic-webhook-test-secret"
	t.Setenv("ANALYZER_DEV_WEBHOOK_SECRET", secret)
	original := devWebhookClient
	t.Cleanup(func() { devWebhookClient = original })
	attempts := 0
	devWebhookClient = &http.Client{Transport: usageTestTransport(func(req *http.Request) (*http.Response, error) {
		attempts++
		raw, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatal(err)
		}
		mac := hmac.New(sha256.New, []byte(secret))
		_, _ = mac.Write(raw)
		if req.Header.Get("X-Analyzer-Signature") != "sha256="+hex.EncodeToString(mac.Sum(nil)) ||
			strings.Contains(string(raw), "Private row note") || !strings.Contains(string(raw), `"row_id":12`) {
			t.Fatalf("unexpected signed event: %s", raw)
		}
		if attempts == 1 {
			return usageTestResponse(http.StatusServiceUnavailable, ""), nil
		}
		return usageTestResponse(http.StatusNoContent, ""), nil
	})}
	state.dispatchDevWebhook(t.Context())
	state.dispatchDevWebhook(t.Context())
	if attempts != 1 {
		t.Fatal("delivery retried before backoff elapsed")
	}
	if _, err := state.db.Exec("UPDATE dev_event SET next_try=0"); err != nil {
		t.Fatal(err)
	}
	state.dispatchDevWebhook(t.Context())
	var delivered bool
	if err := state.db.QueryRow("SELECT delivered FROM dev_event").Scan(&delivered); err != nil || !delivered || attempts != 2 {
		t.Fatalf("delivery did not recover: %v, %v, %d", delivered, err, attempts)
	}
}

func TestDeveloperLineageFindsReportsDashboardsAndApps(t *testing.T) {
	state, _, catalog := workflowSource(t)
	saved, err := state.saveWorkspaceItem(t.Context(), workspaceRequest{Snapshot: catalog.SnapshotID, Item: workspaceItem{
		Kind: "report", Label: "Orders by region", Plan: &reportPlan{Table: "orders", Operation: "count", Group: "region", Chart: "bar"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := state.saveWorkspaceItem(t.Context(), workspaceRequest{Snapshot: catalog.SnapshotID, Item: workspaceItem{
		Kind: "dashboard", Label: "Store overview", Reports: []string{saved.ID},
	}}); err != nil {
		t.Fatal(err)
	}
	result, err := state.developerWorkflow(t.Context(), devRequest{Action: "register-dependency", Snapshot: catalog.SnapshotID,
		Table: "orders", Column: "region", AppName: "Order portal", Owner: "Store team"})
	if err != nil || len(result["dependencies"].([]record)) != 3 {
		t.Fatalf("unexpected lineage: %+v, %v", result, err)
	}
}

func TestDeveloperWorkflowLifecycle(t *testing.T) {
	dir := t.TempDir()
	state, err := openAppState(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { state.db.Close() })
	call := func(input devRequest) record {
		t.Helper()
		result, err := state.developerWorkflow(t.Context(), input)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	draft := call(devRequest{Action: "draft", Prompt: "support ticket tracker", Spec: devSpec{Seed: 42, Rows: 4}})
	spec := draft["spec"].(devSpec)
	if spec.Kind != "support" {
		t.Fatalf("wrong template: %v", spec)
	}
	id := call(devRequest{Action: "create", Confirm: "CREATE", Spec: spec})["id"].(string)
	other := call(devRequest{Action: "create", Confirm: "CREATE", Spec: spec})["id"].(string)
	initial := call(devRequest{Action: "status", ID: id})["tasks"]
	if !reflect.DeepEqual(initial, call(devRequest{Action: "status", ID: other})["tasks"]) {
		t.Fatal("seed was not reproducible")
	}
	input := devRequest{Action: "insert", ID: id, Confirm: "CHANGE", Task: devTask{ID: 50, Project: 2, Title: "Synthetic test", Status: "open"}}
	call(input)
	input.Action = "update"
	input.Task.Status = "done"
	call(input)
	call(devRequest{Action: "delete", ID: id, Confirm: "CHANGE", Task: devTask{ID: 1}})
	pending := call(devRequest{Action: "status", ID: id})
	if pending["pending"] != int64(3) || pending["mismatched_records"] == int64(0) {
		t.Fatalf("unexpected pending status: %+v", pending)
	}
	if err := state.db.Close(); err != nil {
		t.Fatal(err)
	}
	state, err = openAppState(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := state.replicateDevEvents(t.Context()); err != nil {
		t.Fatal(err)
	}
	mirrored := call(devRequest{Action: "status", ID: id})
	if mirrored["pending"] != int64(0) || mirrored["mismatched_records"] != int64(0) || mirrored["checkpoint"] != int64(3) {
		t.Fatalf("unexpected mirrored status: %+v", mirrored)
	}
	if _, err := state.developerWorkflow(t.Context(), devRequest{Action: "migrate", ID: id, Confirm: "APPLY"}); err == nil {
		t.Fatal("migration accepted without review")
	}
	review := call(devRequest{Action: "review", ID: id})["review"].(string)
	call(devRequest{Action: "migrate", ID: id, Confirm: "APPLY", Review: review})
	backup := call(devRequest{Action: "backup", ID: id})["backup_id"].(string)
	restored := call(devRequest{Action: "restore", ID: backup, Confirm: "RESTORE"})["id"].(string)
	recovered := call(devRequest{Action: "status", ID: restored})
	if id == restored || recovered["version"] != 2 || !reflect.DeepEqual(mirrored["tasks"], recovered["tasks"]) {
		t.Fatalf("incorrect restore: %+v", recovered)
	}
	outsider := context.WithValue(t.Context(), workspaceScopeKey{}, workspaceScope{user: "different"})
	if _, err := state.developerWorkflow(outsider, devRequest{Action: "status", ID: id}); err == nil {
		t.Fatal("environment crossed user scopes")
	}
	maskedID := call(devRequest{Action: "mask", Confirm: "CREATE", Tasks: []devTask{{ID: 12, Project: 3, Title: "Private title", Status: "open", Due: "2027-01-01"}}})["id"].(string)
	masked := call(devRequest{Action: "status", ID: maskedID})["tasks"].([]devTask)[0]
	if masked.ID != 12 || masked.Project != 3 || masked.Title != "Masked task 12" || masked.Due != "" {
		t.Fatalf("mask leaked input: %+v", masked)
	}
}
