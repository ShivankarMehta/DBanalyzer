package analyzer

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestAgentCheckpointResumeAndVerifiedHandoff(t *testing.T) {
	dir := t.TempDir()
	state, err := openAppState(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { state.db.Close() })
	scope := func(user, workspace string) context.Context {
		return context.WithValue(t.Context(), workspaceScopeKey{}, workspaceScope{state: state, user: user, id: workspace})
	}
	owner := scope("agent-one", "team-a")
	call := func(ctx context.Context, input checkpointRequest, human bool) any {
		t.Helper()
		result, err := state.agentCheckpointAction(ctx, input, human)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	run := call(owner, checkpointRequest{Action: "start", Title: "Order QA"}, false).(record)["run_id"].(string)
	value := 42.5
	check := checkpointRequest{Action: "checkpoint", Run: run, Step: 1, Checkpoint: agentCheckpoint{
		Summary: "Count confirmed by analyst@example.test", Next: "Verify warehouse totals",
		Figures: []agentFigure{{Label: "Verified volume", Value: &value, Unit: "units", Evidence: "Reviewed inventory report"}},
	}}
	call(owner, check, false)
	if result := call(owner, check, false).(record); result["reused"] != true {
		t.Fatal("retry was not idempotent")
	}
	check.Step = 3
	if _, err := state.agentCheckpointAction(owner, check, false); err == nil {
		t.Fatal("out-of-order checkpoint was accepted")
	}
	if err := state.db.Close(); err != nil {
		t.Fatal(err)
	}
	state, err = openAppState(dir)
	if err != nil {
		t.Fatal(err)
	}
	owner = scope("agent-one", "team-a")
	reviewer := scope("reviewer", "team-a")
	recipient := scope("agent-two", "team-a")
	unrelated := scope("agent-two", "team-b")
	resumed := call(owner, checkpointRequest{Action: "resume", Run: run}, false).(record)
	raw := string(resumed["checkpoint"].(json.RawMessage))
	if !strings.Contains(raw, "42.5") || !strings.Contains(raw, "[redacted]") || strings.Contains(raw, "analyst@example.test") {
		t.Fatalf("unexpected resumed state: %s", raw)
	}
	if _, err := state.agentCheckpointAction(recipient, checkpointRequest{Action: "resume", Run: run}, false); err == nil {
		t.Fatal("run was not private")
	}
	id := call(owner, checkpointRequest{Action: "submit", Run: run, Step: 1}, false).(record)["id"].(string)
	if _, err := state.agentCheckpointAction(recipient, checkpointRequest{Action: "read_handoff", ID: id}, false); err == nil {
		t.Fatal("pending data was shared")
	}
	if _, err := state.agentCheckpointAction(owner, checkpointRequest{Action: "verify", ID: id}, false); err == nil {
		t.Fatal("agent verified its own submission")
	}
	call(reviewer, checkpointRequest{Action: "verify", ID: id}, true)
	found := call(recipient, checkpointRequest{Action: "read_handoff", ID: id}, false).([]record)
	if len(found) != 1 || found[0]["status"] != "verified" {
		t.Fatalf("verified handoff missing: %+v", found)
	}
	if _, err := state.agentCheckpointAction(unrelated, checkpointRequest{Action: "read_handoff", ID: id}, false); err == nil {
		t.Fatal("handoff crossed workspaces")
	}
	if _, err := state.db.Exec("UPDATE agent_run SET expires=0"); err != nil {
		t.Fatal(err)
	}
	if err := state.purgeAgentCheckpoints(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := state.agentCheckpointAction(owner, checkpointRequest{Action: "resume", Run: run}, false); err == nil {
		t.Fatal("expired run resumed")
	}
	call(recipient, checkpointRequest{Action: "read_handoff", ID: id}, false)
	call(reviewer, checkpointRequest{Action: "revoke", ID: id}, true)
	if _, err := state.agentCheckpointAction(recipient, checkpointRequest{Action: "read_handoff", ID: id}, false); err == nil {
		t.Fatal("revoked handoff was visible to agents")
	}
}
