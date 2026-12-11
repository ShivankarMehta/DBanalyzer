package analyzer

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestOperationsAlertsRouteToConfiguredTeam(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	if _, err := state.operationsCenter(t.Context(), operationsRequest{Action: "policy", Team: "Storage on-call"}); err != nil {
		t.Fatal(err)
	}
	state.routeOpsAlert(t.Context(), "storage threshold", "today")
	state.routeOpsAlert(t.Context(), "storage threshold", "today")
	t.Setenv("ANALYZER_OPS_ALERT_ROUTES", `{"Storage on-call":"https://alerts.example.test/storage"}`)
	t.Setenv("ANALYZER_OPS_ALERT_SECRET", "synthetic-operations-test-secret")
	calls := 0
	original := devWebhookClient
	t.Cleanup(func() { devWebhookClient = original })
	devWebhookClient = &http.Client{Transport: usageTestTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		data, err := io.ReadAll(req.Body)
		if err != nil || req.URL.Path != "/storage" || req.Header.Get("X-Analyzer-Signature") == "" ||
			!strings.Contains(string(data), `"event":"storage threshold"`) {
			t.Fatalf("invalid alert delivery: %s, %v", data, err)
		}
		return usageTestResponse(http.StatusNoContent, ""), nil
	})}
	state.dispatchOpsAlert(t.Context())
	state.dispatchOpsAlert(t.Context())
	if calls != 1 {
		t.Fatalf("expected one deduplicated delivery, got %d", calls)
	}
}

func TestOperationsReadsMigrationAtGitCommit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git is unavailable")
	}
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		command := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
		result, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("Git failed: %v %s", err, result)
		}
		return strings.TrimSpace(string(result))
	}
	git("init", "--quiet")
	file := filepath.Join(dir, "migration.sql")
	const original = "CREATE INDEX idx_tasks_status ON tasks (status);"
	if err := os.WriteFile(file, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", "migration.sql")
	git("-c", "user.name=Test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false", "commit", "--quiet", "-m", "Migration")
	ref := git("rev-parse", "HEAD")
	if err := os.WriteFile(file, []byte("DROP TABLE tasks;"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANALYZER_MIGRATION_REPO", dir)
	sql, err := readGitMigration(t.Context(), ref, "migration.sql")
	if err != nil || sql != original {
		t.Fatalf("unexpected Git revision content: %q %v", sql, err)
	}
	if _, err := readGitMigration(t.Context(), ref, "../migration.sql"); err == nil {
		t.Fatal("path outside the checkout accepted")
	}
}

func TestOperationsReviewAndApproval(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	spec, err := draftDevSpec("", devSpec{Seed: 42, Rows: 40})
	if err != nil {
		t.Fatal(err)
	}
	id, err := state.createDevEnvironment(t.Context(), spec, 1, seedDevTasks(spec))
	if err != nil {
		t.Fatal(err)
	}
	input := operationsRequest{Action: "review", Environment: id, Commit: "abcdef0",
		Migration: "-- Add the status lookup index\nCREATE INDEX idx_tasks_status ON tasks (status);"}
	result, err := state.operationsCenter(t.Context(), input)
	if err != nil {
		t.Fatal(err)
	}
	review := result["review"].(migrationReview)
	if result["status"] != "ready" || !review.Validated || len(review.Before) >= len(review.After) || len(review.Workload) != 2 {
		t.Fatalf("unexpected review: %+v", result)
	}
	if strings.Join(review.Workload[0].Before.Plan, "") == strings.Join(review.Workload[0].After.Plan, "") {
		t.Fatalf("index did not change the measured plan: %+v", review.Workload[0])
	}
	if _, err = state.operationsCenter(t.Context(), operationsRequest{Action: "approve", ID: result["id"].(string), Confirm: "APPROVE"}); err != nil {
		t.Fatal(err)
	}
	input.Migration = "DROP TABLE tasks"
	result, err = state.operationsCenter(t.Context(), input)
	if err != nil || result["status"] != "blocked" {
		t.Fatalf("destructive migration: %+v %v", result, err)
	}
	if _, err = state.operationsCenter(t.Context(), operationsRequest{Action: "approve", ID: result["id"].(string), Confirm: "APPROVE"}); err == nil {
		t.Fatal("blocked change was approved")
	}
	result, err = state.operationsCenter(t.Context(), operationsRequest{Action: "policy", Team: "Database operations", MaxBytes: 1})
	if err != nil || len(result["alerts"].([]string)) == 0 || len(result["history"].([]record)) != 2 {
		t.Fatalf("unexpected operations overview: %+v %v", result, err)
	}
}

func TestOperationsServiceCredentialLifecycle(t *testing.T) {
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	spec, err := draftDevSpec("", devSpec{Seed: 42, Rows: 3})
	if err != nil {
		t.Fatal(err)
	}
	env, err := state.createDevEnvironment(t.Context(), spec, 1, seedDevTasks(spec))
	if err != nil {
		t.Fatal(err)
	}
	issued, err := state.operationsCenter(t.Context(), operationsRequest{Action: "issue", Confirm: "ISSUE", Environment: env, Name: "CI reader", DependentApp: "Test suite"})
	if err != nil {
		t.Fatal(err)
	}
	handler := handler("8765", state)
	status := func(token string) int {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8765/developer-service/rows", nil)
		request.Header.Set("Authorization", "Bearer "+token)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response.Code
	}
	old := issued["token"].(string)
	if status(old) != 200 {
		t.Fatal("issued token could not read its environment")
	}
	id := issued["id"].(string)
	rotated, err := state.operationsCenter(t.Context(), operationsRequest{Action: "rotate", Confirm: "ROTATE", ID: id})
	if err != nil {
		t.Fatal(err)
	}
	newToken := rotated["token"].(string)
	if status(old) != 401 || status(newToken) != 200 {
		t.Fatal("rotation did not invalidate the previous token")
	}
	if _, err = state.operationsCenter(t.Context(), operationsRequest{Action: "revoke", Confirm: "REVOKE", ID: id}); err != nil {
		t.Fatal(err)
	}
	if status(newToken) != 401 {
		t.Fatal("revoked token was accepted")
	}
}
