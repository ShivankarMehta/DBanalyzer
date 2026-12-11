package analyzer

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

type agentSource struct {
	Engine          string   `json:"engine"`
	Host            string   `json:"host"`
	Port            string   `json:"port"`
	Database        string   `json:"database"`
	User            string   `json:"user"`
	PasswordEnv     string   `json:"password_env"`
	Tables          []string `json:"tables"`
	MigrationTarget bool     `json:"migration_target"`
	Sandbox         bool     `json:"sandbox"`
}

type agentInventory struct {
	Sources   map[string]agentSource `json:"sources"`
	AllowTest bool                   `json:"allow_test_environment"`
}

var agentName = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,39}$`)
var agentSecretName = regexp.MustCompile(`^ANALYZER_AGENT_DB_[A-Z0-9_]{1,65}$`)
var agentToolGate aiRequestGate

func configuredAgentInventory() (agentInventory, error) {
	var inventory agentInventory
	raw := strings.TrimSpace(os.Getenv("ANALYZER_AGENT_INVENTORY"))
	if len(raw) > 32768 || json.Unmarshal([]byte(raw), &inventory) != nil || len(inventory.Sources) > 32 {
		return inventory, errors.New("configure a valid, bounded agent inventory on the server")
	}
	for name, source := range inventory.Sources {
		if !agentName.MatchString(name) || !slices.Contains([]string{"demo", "mysql", "mariadb"}, source.Engine) ||
			(source.Engine != "demo" && (source.Host == "" || source.Port == "" || source.Database == "" || source.User == "" ||
				!agentSecretName.MatchString(source.PasswordEnv) || len(source.Tables) == 0)) || len(source.Tables) > 100 ||
			(source.MigrationTarget && (!source.Sandbox || source.Engine == "demo")) {
			return inventory, errors.New("agent inventory contains an invalid source or migration target")
		}
		for _, table := range source.Tables {
			if !validReportName(table) {
				return inventory, errors.New("agent table allowlist is invalid")
			}
		}
	}
	return inventory, nil
}

func agentKeyMatches(value string) bool {
	key := strings.TrimSpace(os.Getenv("ANALYZER_MCP_KEY"))
	return len(key) >= 24 && subtle.ConstantTimeCompare([]byte(key), []byte(value)) == 1
}

func (source agentSource) inspection() (inspection, error) {
	if source.Engine == "demo" {
		return inspection{Engine: "demo"}, nil
	}
	secret := os.Getenv(source.PasswordEnv)
	if secret == "" {
		return inspection{}, errors.New("database credentials are unavailable on the server")
	}
	input := inspection{Engine: "mysql", Config: connection{Host: source.Host, Port: source.Port, Database: source.Database, User: source.User, Password: secret}}
	if source.Engine == "mariadb" {
		input.ConnectorID = "mariadb"
	}
	return input, nil
}

func (source agentSource) allows(table string) bool {
	return source.Engine == "demo" && len(source.Tables) == 0 || slices.Contains(source.Tables, table)
}

type agentToolRequest struct {
	Tool        string            `json:"tool"`
	Source      string            `json:"source"`
	Destination string            `json:"destination"`
	Snapshot    string            `json:"snapshot_id"`
	From        string            `json:"from"`
	To          string            `json:"to"`
	Table       string            `json:"table"`
	Plan        reportPlan        `json:"plan"`
	Prompt      string            `json:"prompt"`
	Spec        devSpec           `json:"spec"`
	Tables      []transferMapping `json:"tables"`
	Since       string            `json:"since"`
	ID          string            `json:"id"`
	Commit      string            `json:"commit"`
	GitFile     string            `json:"git_file"`
	Memory      checkpointRequest `json:"memory"`
}

var agentMemoryTools = map[string]string{
	"memory_start": "start", "memory_checkpoint": "checkpoint", "memory_resume": "resume",
	"memory_submit_handoff": "submit", "memory_list_handoffs": "handoffs", "memory_read_handoff": "read_handoff",
}

func (s *appState) runAgentTool(ctx context.Context, input agentToolRequest) (any, error) {
	inventory, err := configuredAgentInventory()
	if err != nil {
		return nil, err
	}
	if governedMode() && !slices.Contains([]string{"list_sources", "inspect_schema", "query", "explain", "schema_versions", "compare_schema", "memory_resume", "memory_list_handoffs", "memory_read_handoff"}, input.Tool) {
		return nil, errors.New("this agent operation is unavailable under the active data policy")
	}
	if action := agentMemoryTools[input.Tool]; action != "" {
		input.Memory.Action = action
		return s.agentCheckpointAction(ctx, input.Memory, false)
	}
	switch input.Tool {
	case "list_sources":
		names := make([]string, 0, len(inventory.Sources))
		for name := range inventory.Sources {
			names = append(names, name)
		}
		sort.Strings(names)
		sources := []record{}
		for _, name := range names {
			source := inventory.Sources[name]
			sources = append(sources, record{"alias": name, "engine": source.Engine, "migration_target": source.MigrationTarget})
		}
		return sources, nil
	case "create_test_environment":
		if !inventory.AllowTest {
			return nil, errors.New("operator approval for test environment creation is disabled")
		}
		spec, err := draftDevSpec(input.Prompt, input.Spec)
		if err != nil {
			return nil, err
		}
		id, err := s.createDevEnvironment(ctx, spec, 1, seedDevTasks(spec))
		return record{"id": id, "spec": spec, "location": "Databases → Developer workflows"}, err
	case "stage_mysql_migration", "resume_mysql_migration", "migration_status":
		return s.agentMigrationTool(ctx, inventory, input)
	case "rehearse_git_migration":
		if !inventory.AllowTest || input.GitFile == "" {
			return nil, errors.New("test environment access and an approved Git migration file are required")
		}
		return s.recordMigrationReview(ctx, operationsRequest{Environment: input.ID, Commit: input.Commit, GitFile: input.GitFile})
	}
	source, ok := inventory.Sources[input.Source]
	if !ok || source.MigrationTarget {
		return nil, errors.New("choose an approved reader alias")
	}
	target, err := source.inspection()
	if err != nil {
		return nil, err
	}
	identity := scopedSourceIdentity(ctx, target)
	switch input.Tool {
	case "inspect_schema":
		if input.Table != "" && !source.allows(input.Table) {
			return nil, errors.New("table is outside the approved inventory")
		}
		c, err := inspect(ctx, target)
		if err != nil {
			return nil, errors.New("could not inspect the approved database")
		}
		c.SourceID, c.WorkspaceID = identity, currentWorkspace(ctx).id
		c, err = s.saveCatalog(ctx, c)
		if err != nil {
			return nil, err
		}
		tables := []record{}
		for _, obj := range c.Objects {
			if !source.allows(obj.Name) || (input.Table != "" && input.Table != obj.Name) {
				continue
			}
			fields := []record{}
			for _, field := range obj.Fields {
				fields = append(fields, record{"name": recordString(field, "name"), "type": recordString(field, "type"),
					"primary_key_position": field["primary_key_position"], "column_key": field["column_key"]})
			}
			tables = append(tables, record{"name": obj.Name, "kind": obj.Kind, "fields": fields, "indexes": len(obj.Indexes), "foreign_keys": len(obj.References)})
		}
		return record{"snapshot_id": c.SnapshotID, "tables": tables}, nil
	case "schema_versions", "compare_schema":
		ids := []string{input.Snapshot}
		if input.Tool == "compare_schema" {
			ids = []string{input.From, input.To}
		}
		for _, id := range ids {
			c, err := s.catalogMeta(ctx, id)
			if err != nil || c.SourceID != identity {
				return nil, errors.New("snapshot does not belong to the approved source")
			}
		}
		if input.Tool == "schema_versions" {
			return s.schemaVersions(ctx, input.Snapshot)
		}
		result, err := s.compareSchemas(ctx, url.Values{"from": {input.From}, "to": {input.To}})
		if err != nil {
			return nil, err
		}
		// Only expose object names and the type of change. Definitions can contain literals.
		changes, _ := result["changes"].([]schemaChange)
		differences := []record{}
		for _, change := range changes {
			name, _, _ := strings.Cut(change.Object, ".")
			if source.allows(change.Object) || source.allows(name) {
				differences = append(differences, record{"object": change.Object, "kind": change.Kind})
			}
		}
		return record{"changes": differences}, nil
	case "query", "explain":
		if !source.allows(input.Plan.Table) || input.Plan.Join != "" || input.Snapshot == "" {
			return nil, errors.New("choose one approved table and its schema snapshot")
		}
		query := reportInput{inspection: target, Snapshot: input.Snapshot, reportPlan: input.Plan}
		if err := bindReport(ctx, s, &query); err != nil {
			return nil, err
		}
		if input.Tool == "explain" {
			estimate, err := explainReportPlan(ctx, query)
			if err != nil {
				return nil, errors.New("could not explain the approved report")
			}
			// Native plans can echo filter arguments; agents only receive a scrubbed copy.
			if plan, ok := estimate["plan"].(string); ok {
				for _, filter := range query.effectiveFilters() {
					if filter.Value != "" {
						plan = strings.ReplaceAll(plan, filter.Value, "[bound value]")
					}
				}
				estimate["plan"] = maskPII(plan)
			}
			return estimate, nil
		}
		evidence, err := describeReport(query.reportPlan)
		if err != nil {
			return nil, err
		}
		bytes := 0
		command, err := readReport(ctx, query, 25, func(row []any) error {
			encoded, err := json.Marshal(row)
			if err != nil {
				return err
			}
			bytes += len(encoded)
			if len(evidence.Rows) >= 25 || bytes > 12000 {
				evidence.Limited = true
				return errPreviewComplete
			}
			evidence.Rows = append(evidence.Rows, row)
			return nil
		})
		outcome := "success"
		if err != nil {
			outcome = "failed"
		}
		logAIEvent(ctx, "agent.query", auditQueryDetail(command), outcome)
		if err != nil {
			return nil, errors.New("approved report query failed")
		}
		evidence = maskReportEvidence(evidence)
		return record{"headers": evidence.Headers, "rows": evidence.Rows, "limited": evidence.Limited}, nil
	}
	return nil, errors.New("unknown agent tool")
}

func (s *appState) scopedAgentTool(ctx context.Context, input agentToolRequest) (any, error) {
	release, err := agentToolGate.take(currentWorkspace(ctx).id, time.Now())
	if err != nil {
		return nil, err
	}
	defer release()
	run, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	result, err := s.runAgentTool(run, input)
	outcome := "success"
	if err != nil {
		outcome = "failed"
	}
	if agentMemoryTools[input.Tool] != "" || slices.Contains([]string{"list_sources", "inspect_schema", "query", "explain", "schema_versions", "compare_schema",
		"create_test_environment", "stage_mysql_migration", "resume_mysql_migration", "migration_status", "rehearse_git_migration"}, input.Tool) {
		logAIEvent(ctx, "agent.tool", input.Tool, outcome)
	}
	return result, err
}
