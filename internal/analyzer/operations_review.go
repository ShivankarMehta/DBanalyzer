package analyzer

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
)

const operationsSchema = `
CREATE TABLE IF NOT EXISTS ops_review(id TEXT PRIMARY KEY, scope TEXT NOT NULL, env TEXT NOT NULL,
  commit_ref TEXT NOT NULL, summary TEXT NOT NULL, status TEXT NOT NULL, created TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP);
CREATE INDEX IF NOT EXISTS ops_review_scope ON ops_review(scope, created);
CREATE TABLE IF NOT EXISTS ops_policy(scope TEXT PRIMARY KEY, team TEXT NOT NULL, max_bytes INTEGER NOT NULL,
  budget_cents INTEGER NOT NULL, call_cents INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS ops_capacity(scope TEXT NOT NULL, day TEXT NOT NULL, storage INTEGER NOT NULL,
  backups INTEGER NOT NULL, PRIMARY KEY(scope,day));
CREATE TABLE IF NOT EXISTS ops_service(id TEXT PRIMARY KEY, scope TEXT NOT NULL, env TEXT NOT NULL, name TEXT NOT NULL,
  dependent_app TEXT NOT NULL, token_hash TEXT NOT NULL UNIQUE, expires INTEGER NOT NULL, rotated INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS ops_service_scope ON ops_service(scope,name);
CREATE TABLE IF NOT EXISTS ops_alert(id TEXT PRIMARY KEY,scope TEXT NOT NULL,team TEXT NOT NULL,event TEXT NOT NULL,
  created INTEGER NOT NULL,attempts INTEGER NOT NULL DEFAULT 0,next_try INTEGER NOT NULL DEFAULT 0,delivered INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS ops_alert_queue ON ops_alert(delivered,next_try,created);`

type operationsRequest struct {
	Action       string `json:"action"`
	Environment  string `json:"environment"`
	Snapshot     string `json:"snapshot_id"`
	Migration    string `json:"migration"`
	GitFile      string `json:"git_file"`
	Commit       string `json:"commit"`
	ID           string `json:"id"`
	Name         string `json:"name"`
	DependentApp string `json:"dependent_app"`
	Confirm      string `json:"confirm"`
	Team         string `json:"team"`
	MaxBytes     int64  `json:"max_bytes"`
	BudgetCents  int64  `json:"budget_cents"`
	CallCents    int64  `json:"call_cents"`
}

type migrationReview struct {
	Risks     []string             `json:"risks"`
	Before    []string             `json:"before_schema,omitempty"`
	After     []string             `json:"after_schema,omitempty"`
	Deployed  []string             `json:"deployed_schema,omitempty"`
	GitFile   string               `json:"git_file,omitempty"`
	Workload  []workloadComparison `json:"workload,omitempty"`
	Validated bool                 `json:"validated"`
}

type workloadResult struct {
	Plan  []string `json:"plan"`
	P95   float64  `json:"p95_ms"`
	Rows  int      `json:"rows"`
	Total int64    `json:"total"`
}

type workloadComparison struct {
	Query      string         `json:"query"`
	Before     workloadResult `json:"before"`
	After      workloadResult `json:"after"`
	Regression bool           `json:"regression"`
}

var gitRevision = regexp.MustCompile(`(?i)^[a-f0-9]{7,64}$`)
var migrationIndex = regexp.MustCompile(`(?i)^CREATE\s+INDEX\s+([a-z][a-z0-9_]{0,48})\s+ON\s+tasks\s*\(([a-z0-9_,\s]+)\)$`)
var migrationAdd = regexp.MustCompile(`(?i)^ALTER\s+TABLE\s+tasks\s+ADD\s+(?:COLUMN\s+)?([a-z][a-z0-9_]{0,48})\s+(TEXT|INTEGER|REAL)$`)
var migrationDestructive = regexp.MustCompile(`(?i)\b(DROP|TRUNCATE|DELETE|RENAME)\b`)
var migrationComment = regexp.MustCompile(`(?m)^[\t ]*--[^\n]*`)
var migrationGitPath = regexp.MustCompile(`(?i)^[a-z0-9_][a-z0-9_/.-]{0,179}\.sql$`)

func readGitMigration(ctx context.Context, ref, name string) (string, error) {
	root := strings.TrimSpace(os.Getenv("ANALYZER_MIGRATION_REPO"))
	if root == "" {
		return "", errors.New("configure an operator-approved Git checkout or paste the migration SQL")
	}
	if !gitRevision.MatchString(ref) || !migrationGitPath.MatchString(name) || path.Clean(name) != name {
		return "", errors.New("enter a commit hash and a relative SQL file path inside the checkout")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "git", "--no-pager", "-C", root, "show", ref+":"+name)
	reader, err := command.StdoutPipe()
	if err != nil {
		return "", errors.New("could not open the Git migration")
	}
	if err := command.Start(); err != nil {
		return "", errors.New("could not run Git to load the migration")
	}
	data, readErr := io.ReadAll(io.LimitReader(reader, 12001))
	if len(data) > 12000 || readErr != nil {
		cancel()
		_ = command.Wait()
		return "", errors.New("could not read the Git migration within the 12,000-byte limit")
	}
	if err := command.Wait(); err != nil {
		return "", errors.New("Git could not read that migration at the selected commit")
	}
	return string(data), nil
}

func inspectMigration(text string) (commands, risks []string) {
	for _, raw := range strings.Split(strings.TrimSpace(text), ";") {
		statement := strings.TrimSpace(raw)
		if statement == "" {
			continue
		}
		switch {
		case migrationDestructive.MatchString(statement):
			risks = append(risks, "Destructive or breaking operation requires manual review.")
		case migrationIndex.MatchString(statement):
			parts := migrationIndex.FindStringSubmatch(statement)
			fields := []string{}
			for _, field := range strings.Split(parts[2], ",") {
				field = strings.ToLower(strings.TrimSpace(field))
				if !slices.Contains([]string{"id", "project_id", "title", "status", "due"}, field) {
					fields = nil
					break
				}
				fields = append(fields, field)
			}
			if len(fields) == 0 {
				risks = append(risks, "The index references an unsupported column.")
				continue
			}
			commands = append(commands, "CREATE INDEX "+quoteReportIdentifier("sqlite", parts[1])+" ON tasks ("+strings.Join(fields, ",")+")")
			risks = append(risks, "Index creation can take a write lock while the index is built.")
		case migrationAdd.MatchString(statement):
			parts := migrationAdd.FindStringSubmatch(statement)
			commands = append(commands, "ALTER TABLE tasks ADD COLUMN "+quoteReportIdentifier("sqlite", parts[1])+" "+strings.ToUpper(parts[2]))
			risks = append(risks, "Adding a column takes a schema lock. Check lock duration on the target engine.")
		default:
			risks = append(risks, "Unsupported statement. Only simple indexes and nullable task columns run in the rehearsal.")
		}
	}
	return commands, risks
}

func schemaForRehearsal(ctx context.Context, db *sql.DB) ([]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT sql FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%' AND sql IS NOT NULL ORDER BY type,name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var text string
		if err := rows.Scan(&text); err != nil {
			return nil, err
		}
		out = append(out, text)
	}
	return out, rows.Err()
}

var rehearsalQueries = []struct {
	sql  string
	args []any
}{
	{"SELECT COUNT(*) FROM tasks WHERE status=?", []any{"open"}},
	{"SELECT COUNT(*) FROM tasks WHERE project_id=? AND status=?", []any{2, "open"}},
}

func runRehearsalWorkload(ctx context.Context, db *sql.DB) ([]workloadResult, error) {
	results := make([]workloadResult, 0, len(rehearsalQueries))
	for _, query := range rehearsalQueries {
		planRows, err := db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+query.sql, query.args...)
		if err != nil {
			return nil, err
		}
		result := workloadResult{}
		for planRows.Next() {
			var id, parent, unused int
			var text string
			if err := planRows.Scan(&id, &parent, &unused, &text); err != nil {
				planRows.Close()
				return nil, err
			}
			result.Plan = append(result.Plan, text)
		}
		err = planRows.Err()
		planRows.Close()
		if err != nil {
			return nil, err
		}
		durations := make([]float64, 0, 20)
		const queriesPerSample = 6
		for i := 0; i <= 20; i++ {
			start := time.Now()
			for j := 0; j < queriesPerSample; j++ {
				if err := db.QueryRowContext(ctx, query.sql, query.args...).Scan(&result.Total); err != nil {
					return nil, err
				}
			}
			if i > 0 {
				durations = append(durations, float64(time.Since(start))/float64(time.Millisecond)/queriesPerSample)
			}
		}
		slices.Sort(durations)
		result.P95 = durations[18]
		result.Rows = 1
		results = append(results, result)
	}
	return results, nil
}

func rehearseMigration(ctx context.Context, items []devTask, version int, migration string) (migrationReview, error) {
	review := migrationReview{Risks: []string{}}
	migration = migrationComment.ReplaceAllString(migration, "")
	commands, risks := inspectMigration(migration)
	review.Risks = append(review.Risks, risks...)
	count := 0
	for _, statement := range strings.Split(migration, ";") {
		if strings.TrimSpace(statement) != "" {
			count++
		}
	}
	if count == 0 || count > 10 || len(commands) != count {
		return review, nil
	}
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return review, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	ddl := `PRAGMA foreign_keys=ON; CREATE TABLE projects(id INTEGER PRIMARY KEY);
	CREATE TABLE tasks(id INTEGER PRIMARY KEY,project_id INTEGER NOT NULL REFERENCES projects(id),
	title TEXT NOT NULL UNIQUE,status TEXT NOT NULL CHECK(status IN ('open','done')));
	INSERT INTO projects VALUES (1),(2),(3);`
	if _, err = db.ExecContext(ctx, ddl); err != nil {
		return review, err
	}
	if version == 2 {
		if _, err = db.ExecContext(ctx, "ALTER TABLE tasks ADD COLUMN due TEXT"); err != nil {
			return review, err
		}
	}
	for _, item := range items {
		if _, err = db.ExecContext(ctx, "INSERT INTO tasks(id,project_id,title,status) VALUES(?,?,?,?)", item.ID, item.Project, item.Title, item.Status); err != nil {
			return review, err
		}
		if version == 2 && item.Due != "" {
			if _, err = db.ExecContext(ctx, "UPDATE tasks SET due=? WHERE id=?", item.Due, item.ID); err != nil {
				return review, err
			}
		}
	}
	if review.Before, err = schemaForRehearsal(ctx, db); err != nil {
		return review, err
	}
	before, err := runRehearsalWorkload(ctx, db)
	if err != nil {
		return review, err
	}
	for _, command := range commands {
		if _, err = db.ExecContext(ctx, command); err != nil {
			review.Risks = append(review.Risks, "The proposed change could not be applied to the isolated copy. Check duplicate names and existing columns.")
			return review, nil
		}
	}
	if review.After, err = schemaForRehearsal(ctx, db); err != nil {
		return review, err
	}
	after, err := runRehearsalWorkload(ctx, db)
	if err != nil {
		return review, err
	}
	review.Validated = true
	for i, query := range rehearsalQueries {
		comparison := workloadComparison{Query: query.sql, Before: before[i], After: after[i], Regression: after[i].P95 > before[i].P95*1.25 && after[i].P95-before[i].P95 > 2}
		review.Validated = review.Validated && before[i].Total == after[i].Total
		review.Workload = append(review.Workload, comparison)
	}
	return review, nil
}

func (s *appState) recordMigrationReview(ctx context.Context, input operationsRequest) (record, error) {
	ref := strings.TrimSpace(input.Commit)
	if !gitRevision.MatchString(ref) || len(input.Migration) > 12000 {
		return nil, errors.New("enter a Git commit hash and up to 12,000 bytes of migration SQL")
	}
	if input.GitFile = strings.TrimSpace(input.GitFile); input.GitFile != "" {
		if strings.TrimSpace(input.Migration) != "" {
			return nil, errors.New("choose either a Git SQL file or pasted migration SQL")
		}
		migration, err := readGitMigration(ctx, ref, input.GitFile)
		if err != nil {
			return nil, err
		}
		input.Migration = migration
	}
	_, version, err := s.devEnvironment(ctx, input.Environment)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.Migration) == "" {
		return nil, errors.New("choose a SQL migration to review")
	}
	items, err := s.devTasks(ctx, input.Environment)
	if err != nil {
		return nil, err
	}
	run, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	review, err := rehearseMigration(run, items, version, input.Migration)
	if err != nil {
		return nil, err
	}
	review.GitFile = input.GitFile
	if input.Snapshot != "" {
		catalog, err := s.reportCatalog(ctx, input.Snapshot, "tasks", false)
		if err != nil {
			return nil, err
		}
		if len(catalog.Objects) == 0 {
			review.Deployed = []string{"No tasks table in the selected snapshot."}
		} else {
			for _, field := range catalog.Objects[0].Fields {
				review.Deployed = append(review.Deployed, recordString(field, "name")+" "+recordString(field, "type"))
			}
			for _, index := range catalog.Objects[0].Indexes {
				if name := recordString(index, "name"); name != "" {
					review.Deployed = append(review.Deployed, "Index: "+name)
				}
			}
		}
	}
	status := "blocked"
	if review.Validated {
		status = "ready"
	}
	for _, query := range review.Workload {
		if query.Regression {
			status = "regression"
			break
		}
	}
	id := rand.Text()
	data, err := json.Marshal(review)
	if err != nil {
		return nil, err
	}
	if _, err = s.db.ExecContext(ctx, "INSERT INTO ops_review(id,scope,env,commit_ref,summary,status) VALUES(?,?,?,?,?,?)",
		id, agentDataScope(ctx), input.Environment, ref, string(data), status); err != nil {
		return nil, err
	}
	logAIEvent(ctx, "migration.review", ref, status)
	if status == "regression" {
		s.routeOpsAlert(ctx, "regression", id)
	}
	return record{"id": id, "commit": ref, "review": review, "status": status}, nil
}

func (s *appState) approveMigrationReview(ctx context.Context, input operationsRequest) (record, error) {
	if input.Confirm != "APPROVE" {
		return nil, errors.New("confirm approval of the reviewed results")
	}
	result, err := s.db.ExecContext(ctx, "UPDATE ops_review SET status='approved' WHERE id=? AND scope=? AND status='ready'", input.ID, agentDataScope(ctx))
	if err != nil {
		return nil, err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return nil, errors.New("only a validated review without a detected regression can be approved")
	}
	logAIEvent(ctx, "migration.approved", input.ID, "success")
	return record{"status": "approved", "message": fmt.Sprintf("Review %s approved. No database deployment was performed.", input.ID)}, nil
}
