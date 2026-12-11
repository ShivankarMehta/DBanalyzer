package analyzer

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	random "math/rand/v2"
	"strings"
	"time"
)

const developerSchema = `
CREATE TABLE IF NOT EXISTS dev_env(id TEXT PRIMARY KEY, scope TEXT NOT NULL, spec TEXT NOT NULL, version INTEGER NOT NULL,
  checkpoint INTEGER NOT NULL DEFAULT 0, expires INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS dev_env_scope ON dev_env(scope,expires);
CREATE TABLE IF NOT EXISTS dev_project(env TEXT REFERENCES dev_env(id) ON DELETE CASCADE, id INTEGER, name TEXT NOT NULL, PRIMARY KEY(env,id));
CREATE TABLE IF NOT EXISTS dev_task(env TEXT REFERENCES dev_env(id) ON DELETE CASCADE,id INTEGER,project INTEGER NOT NULL,
  title TEXT NOT NULL,status TEXT NOT NULL CHECK(status IN ('open','done')),due TEXT NOT NULL DEFAULT '',
  PRIMARY KEY(env,id),UNIQUE(env,title),FOREIGN KEY(env,project) REFERENCES dev_project(env,id));
CREATE TABLE IF NOT EXISTS dev_replica(env TEXT REFERENCES dev_env(id) ON DELETE CASCADE,id INTEGER,project INTEGER NOT NULL,
  title TEXT NOT NULL,status TEXT NOT NULL,due TEXT NOT NULL, PRIMARY KEY(env,id));
CREATE TABLE IF NOT EXISTS dev_event(id INTEGER PRIMARY KEY AUTOINCREMENT,env TEXT REFERENCES dev_env(id) ON DELETE CASCADE,
  action TEXT NOT NULL,payload TEXT NOT NULL,created INTEGER NOT NULL,attempts INTEGER NOT NULL DEFAULT 0,
  next_try INTEGER NOT NULL DEFAULT 0,delivered INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS dev_event_env ON dev_event(env,id);
CREATE TABLE IF NOT EXISTS dev_backup(id TEXT PRIMARY KEY,scope TEXT NOT NULL,spec TEXT NOT NULL,version INTEGER NOT NULL,
  tasks TEXT NOT NULL,expires INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS dev_dependency(source TEXT NOT NULL, table_name TEXT NOT NULL, column_name TEXT NOT NULL,
  name TEXT NOT NULL, owner TEXT NOT NULL, PRIMARY KEY(source,table_name,column_name,name));`

type devSpec struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	Seed uint64 `json:"seed"`
	Rows int    `json:"rows"`
}

type devTask struct {
	ID      int    `json:"id"`
	Project int    `json:"project"`
	Title   string `json:"title"`
	Status  string `json:"status"`
	Due     string `json:"due"`
}

type devRequest struct {
	Action   string    `json:"action"`
	ID       string    `json:"id"`
	Prompt   string    `json:"prompt"`
	Confirm  string    `json:"confirm"`
	Review   string    `json:"review"`
	Snapshot string    `json:"snapshot_id"`
	Table    string    `json:"table"`
	Column   string    `json:"column"`
	AppName  string    `json:"app_name"`
	Owner    string    `json:"owner"`
	Spec     devSpec   `json:"spec"`
	Task     devTask   `json:"task"`
	Tasks    []devTask `json:"tasks"`
}

func draftDevSpec(prompt string, spec devSpec) (devSpec, error) {
	if len(prompt) > 2000 {
		return spec, errors.New("describe an application in up to 2,000 bytes")
	}
	if spec.Kind == "" {
		lower := strings.ToLower(prompt)
		switch {
		case strings.Contains(lower, "support"), strings.Contains(lower, "ticket"):
			spec.Kind = "support"
		case strings.Contains(lower, "order"), strings.Contains(lower, "store"):
			spec.Kind = "store"
		default:
			spec.Kind = "projects"
		}
	}
	defaults := map[string]string{"projects": "Project tasks", "support": "Support tickets", "store": "Order fulfillment"}
	if defaults[spec.Kind] == "" {
		return spec, errors.New("choose a supported application template")
	}
	if spec.Name = strings.TrimSpace(spec.Name); spec.Name == "" {
		spec.Name = defaults[spec.Kind]
	}
	if spec.Rows == 0 {
		spec.Rows = 20
	}
	if len(spec.Name) > 80 || spec.Rows < 1 || spec.Rows > 200 || spec.Seed > 1<<53-1 {
		return spec, errors.New("use a short environment name, 1–200 rows, and a JavaScript-safe integer seed")
	}
	return spec, nil
}

func seedDevTasks(spec devSpec) []devTask {
	generator := random.New(random.NewPCG(spec.Seed, 27))
	nouns := map[string]string{"projects": "Task", "support": "Ticket", "store": "Order"}
	items := make([]devTask, 0, spec.Rows)
	for i := 1; i <= spec.Rows; i++ {
		status := "open"
		if i%3 == 0 {
			status = "done"
		}
		items = append(items, devTask{ID: i, Project: 1 + generator.IntN(3), Title: fmt.Sprintf("%s %03d", nouns[spec.Kind], i), Status: status})
	}
	return items
}

func (s *appState) createDevEnvironment(ctx context.Context, spec devSpec, version int, items []devTask) (string, error) {
	id, scope := rand.Text(), agentDataScope(ctx)
	data, _ := json.Marshal(spec)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `INSERT INTO dev_env(id,scope,spec,version,expires) SELECT ?,?,?,?,unixepoch()+604800
	  WHERE (SELECT COUNT(*) FROM dev_env WHERE scope=? AND expires>unixepoch())<10`, id, scope, string(data), version, scope)
	if err != nil {
		return "", err
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return "", errors.New("this workspace already has ten active environments")
	}
	for i := 1; i <= 3; i++ {
		if _, err := tx.ExecContext(ctx, "INSERT INTO dev_project VALUES(?,?,?)", id, i, fmt.Sprintf("Group %d", i)); err != nil {
			return "", err
		}
	}
	for _, t := range items {
		if _, err := tx.ExecContext(ctx, "INSERT INTO dev_task VALUES(?,?,?,?,?,?)", id, t.ID, t.Project, t.Title, t.Status, t.Due); err != nil {
			return "", err
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO dev_replica SELECT * FROM dev_task WHERE env=?", id); err != nil {
		return "", err
	}
	return id, tx.Commit()
}

func (s *appState) devEnvironment(ctx context.Context, id string) (devSpec, int, error) {
	var spec devSpec
	var raw string
	var version int
	err := s.db.QueryRowContext(ctx, "SELECT spec,version FROM dev_env WHERE id=? AND scope=? AND expires>unixepoch()", id, agentDataScope(ctx)).Scan(&raw, &version)
	if errors.Is(err, sql.ErrNoRows) {
		return spec, 0, errors.New("environment is unavailable or expired")
	}
	if err != nil {
		return spec, 0, err
	}
	return spec, version, json.Unmarshal([]byte(raw), &spec)
}

func (s *appState) devTasks(ctx context.Context, id string) ([]devTask, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id,project,title,status,due FROM dev_task WHERE env=? ORDER BY id", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []devTask{}
	for rows.Next() {
		var t devTask
		if err := rows.Scan(&t.ID, &t.Project, &t.Title, &t.Status, &t.Due); err != nil {
			return nil, err
		}
		items = append(items, t)
	}
	return items, rows.Err()
}

func (s *appState) changeDevTask(ctx context.Context, id, action string, t devTask, version int) error {
	if t.ID < 1 || t.ID > 10000 {
		return errors.New("enter a row ID from 1 to 10,000")
	}
	t.Title = strings.TrimSpace(t.Title)
	if action != "delete" {
		if t.Project < 1 || t.Project > 3 || t.Title == "" || len(t.Title) > 100 || (t.Status != "open" && t.Status != "done") {
			return errors.New("enter a title, group from 1 to 3, and a valid status")
		}
		if t.Due != "" {
			if _, err := time.Parse(time.DateOnly, t.Due); version < 2 || err != nil {
				return errors.New("apply the due-date migration and enter a valid date")
			}
		}
	} else {
		t = devTask{ID: t.ID}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var result sql.Result
	switch action {
	case "insert":
		result, err = tx.ExecContext(ctx, `INSERT INTO dev_task SELECT id,?,?,?,?,? FROM dev_env WHERE id=? AND scope=? AND version=? AND expires>unixepoch()
			AND (SELECT COUNT(*) FROM dev_task WHERE env=?)<200`, t.ID, t.Project, t.Title, t.Status, t.Due, id, agentDataScope(ctx), version, id)
	case "update":
		result, err = tx.ExecContext(ctx, `UPDATE dev_task SET project=?,title=?,status=?,due=? WHERE env=? AND id=?
			AND EXISTS(SELECT 1 FROM dev_env WHERE id=? AND scope=? AND version=? AND expires>unixepoch())`, t.Project, t.Title, t.Status, t.Due, id, t.ID, id, agentDataScope(ctx), version)
	case "delete":
		result, err = tx.ExecContext(ctx, `DELETE FROM dev_task WHERE env=? AND id=?
			AND EXISTS(SELECT 1 FROM dev_env WHERE id=? AND scope=? AND version=? AND expires>unixepoch())`, id, t.ID, id, agentDataScope(ctx), version)
	}
	if err != nil {
		return errors.New("row change violates a key or uniqueness constraint")
	}
	if count, _ := result.RowsAffected(); count != 1 {
		return errors.New("row or environment changed, or the environment is full")
	}
	payload, _ := json.Marshal(t)
	if _, err = tx.ExecContext(ctx, "INSERT INTO dev_event(env,action,payload,created) VALUES(?,?,?,unixepoch())", id, action, string(payload)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *appState) developerWorkflow(ctx context.Context, input devRequest) (record, error) {
	switch input.Action {
	case "draft":
		spec, err := draftDevSpec(input.Prompt, input.Spec)
		return record{"spec": spec, "schema": "CREATE TABLE projects (id INTEGER PRIMARY KEY, name TEXT NOT NULL);\nCREATE TABLE tasks (id INTEGER PRIMARY KEY, project_id INTEGER NOT NULL REFERENCES projects(id), title TEXT NOT NULL UNIQUE, status TEXT NOT NULL CHECK (status IN ('open','done')));", "api": "POST /developer-workflows · status, insert, update, delete"}, err
	case "create":
		if input.Confirm != "CREATE" {
			return nil, errors.New("review the environment and confirm CREATE")
		}
		spec, err := draftDevSpec("", input.Spec)
		if err != nil {
			return nil, err
		}
		id, err := s.createDevEnvironment(ctx, spec, 1, seedDevTasks(spec))
		return record{"id": id, "spec": spec}, err
	case "mask":
		if input.Confirm != "CREATE" || len(input.Tasks) == 0 || len(input.Tasks) > 200 {
			return nil, errors.New("confirm CREATE and supply 1–200 test records")
		}
		input.Spec.Rows = len(input.Tasks)
		spec, err := draftDevSpec("", input.Spec)
		if err != nil {
			return nil, err
		}
		masked := make([]devTask, 0, len(input.Tasks))
		for _, task := range input.Tasks {
			if task.ID < 1 || task.ID > 10000 || task.Project < 1 || task.Project > 3 || (task.Status != "open" && task.Status != "done") {
				return nil, errors.New("masked rows need a valid id, project (1–3), and open or done status")
			}
			masked = append(masked, devTask{ID: task.ID, Project: task.Project, Status: task.Status, Title: fmt.Sprintf("Masked task %d", task.ID)})
		}
		id, err := s.createDevEnvironment(ctx, spec, 1, masked)
		if err != nil {
			return nil, errors.New("could not create masked environment; check for duplicate row IDs or the workspace limit")
		}
		return record{"id": id, "spec": spec}, nil
	case "list":
		return s.listDevEnvironments(ctx)
	case "restore":
		if input.Confirm != "RESTORE" {
			return nil, errors.New("confirm RESTORE to create a separate environment")
		}
		var specData, tasksData string
		var version int
		if err := s.db.QueryRowContext(ctx, "SELECT spec,version,tasks FROM dev_backup WHERE id=? AND scope=? AND expires>unixepoch()", input.ID, agentDataScope(ctx)).Scan(&specData, &version, &tasksData); err != nil {
			return nil, errors.New("backup is unavailable or expired")
		}
		var spec devSpec
		var tasks []devTask
		if json.Unmarshal([]byte(specData), &spec) != nil || json.Unmarshal([]byte(tasksData), &tasks) != nil {
			return nil, errors.New("backup is invalid")
		}
		id, err := s.createDevEnvironment(ctx, spec, version, tasks)
		return record{"id": id, "spec": spec}, err
	case "lineage", "register-dependency":
		return s.developerLineage(ctx, input)
	}
	spec, version, err := s.devEnvironment(ctx, input.ID)
	if err != nil {
		return nil, err
	}
	switch input.Action {
	case "status":
		return s.devStatus(ctx, input.ID, spec, version)
	case "insert", "update", "delete":
		if input.Confirm != "CHANGE" {
			return nil, errors.New("confirm the test row change")
		}
		err = s.changeDevTask(ctx, input.ID, input.Action, input.Task, version)
		return record{"id": input.ID}, err
	case "backup":
		id := rand.Text()
		result, err := s.db.ExecContext(ctx, `INSERT INTO dev_backup
			SELECT ?,d.scope,d.spec,d.version,
			  (SELECT json_group_array(json_object('id',id,'project',project,'title',title,'status',status,'due',due))
			   FROM dev_task WHERE env=d.id),unixepoch()+604800
			FROM dev_env d WHERE d.id=? AND d.scope=? AND d.expires>unixepoch()
			  AND (SELECT COUNT(*) FROM dev_backup WHERE scope=d.scope AND expires>unixepoch())<20`, id, input.ID, agentDataScope(ctx))
		if err != nil {
			return nil, err
		}
		if count, _ := result.RowsAffected(); count != 1 {
			return nil, errors.New("the environment expired or the workspace already has twenty active backups")
		}
		return record{"backup_id": id}, nil
	case "review":
		if version != 1 {
			return nil, errors.New("the due-date migration has already been applied")
		}
		return record{"review": contentID(transferPreviewSecret, agentDataScope(ctx), input.ID, "due-v2"), "change": "Allow a nullable due date on tasks. Existing rows keep their current values."}, nil
	case "migrate":
		if version != 1 || input.Confirm != "APPLY" || input.Review != contentID(transferPreviewSecret, agentDataScope(ctx), input.ID, "due-v2") {
			return nil, errors.New("review the due-date migration and confirm APPLY")
		}
		result, err := s.db.ExecContext(ctx, "UPDATE dev_env SET version=2 WHERE id=? AND scope=? AND version=1 AND expires>unixepoch()", input.ID, agentDataScope(ctx))
		if err != nil {
			return nil, err
		}
		if count, _ := result.RowsAffected(); count != 1 {
			return nil, errors.New("the environment changed; review it again")
		}
		return record{"id": input.ID, "version": 2}, nil
	}
	return nil, errors.New("unknown developer operation")
}

func (s *appState) listDevEnvironments(ctx context.Context) (record, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id,spec,version,expires FROM dev_env WHERE scope=? AND expires>unixepoch() ORDER BY expires DESC", agentDataScope(ctx))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []record{}
	for rows.Next() {
		var id, raw string
		var version int
		var expiry int64
		if err := rows.Scan(&id, &raw, &version, &expiry); err != nil {
			return nil, err
		}
		out = append(out, record{"id": id, "spec": json.RawMessage(raw), "version": version, "expires": expiry})
	}
	return record{"environments": out}, rows.Err()
}
