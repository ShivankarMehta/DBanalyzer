package analyzer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

type mcpTool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	InputSchema record `json:"inputSchema"`
}

func agentMCPTools() []mcpTool {
	text := record{"type": "string"}
	object := record{"type": "object"}
	array := record{"type": "array", "items": object}
	tool := func(name, description string, fields record, required ...string) mcpTool {
		schema := record{"type": "object", "properties": fields, "additionalProperties": false}
		if len(required) > 0 {
			schema["required"] = required
		}
		return mcpTool{name, description, schema}
	}
	return []mcpTool{
		tool("list_sources", "List approved database aliases and engines.", record{}),
		tool("inspect_schema", "Inspect approved tables and return a schema snapshot.", record{"source": text, "table": text}, "source"),
		tool("query", "Run a bounded parameterized read-only report plan. Obtain a snapshot first. Use table, operation, columns for detail or group and a measure for aggregates, chart, and optional typed filters. One table only.", record{"source": text, "snapshot_id": text, "plan": object}, "source", "snapshot_id", "plan"),
		tool("explain", "Estimate a structured read-only report's plan without executing the report. Read indexes and access paths separately from measured runtimes.", record{"source": text, "snapshot_id": text, "plan": object}, "source", "snapshot_id", "plan"),
		tool("schema_versions", "List saved versions for an approved database snapshot.", record{"source": text, "snapshot_id": text}, "source", "snapshot_id"),
		tool("compare_schema", "Compare two snapshots of the same approved database.", record{"source": text, "from": text, "to": text}, "source", "from", "to"),
		tool("create_test_environment", "Create a disposable synthetic SQLite test environment if enabled by the operator.", record{"prompt": text, "spec": object}),
		tool("rehearse_git_migration", "Review SQL from the operator-approved Git checkout on an isolated copy of a synthetic SQLite environment. Returns a review, never deployment.", record{"id": text, "commit": text, "git_file": text}, "id", "commit", "git_file"),
		tool("stage_mysql_migration", "Validate approved source and sandbox destination logins, compatible tables and foreign keys without copying rows. The human approves the staged migration in the app. Each table mapping uses Source, Destination and optional Timestamp.", record{"source": text, "destination": text, "tables": array, "since": text}, "source", "destination", "tables"),
		tool("resume_mysql_migration", "Review a failed migration again and stage a retry that skips existing keys. A human starts the retry.", record{"id": text}, "id"),
		tool("migration_status", "Look up a staged migration or its row counts and verification results.", record{"id": text}, "id"),
		tool("memory_start", "Start a private checkpoint run. memory contains title.", record{"memory": object}, "memory"),
		tool("memory_checkpoint", "Save the next completed step. memory contains run_id, step and checkpoint with summary, next and optional figures. Each figure has label, numeric value, optional unit and evidence. Avoid secrets and raw personal data.", record{"memory": object}, "memory"),
		tool("memory_resume", "Read the latest checkpoint from your run using memory.run_id.", record{"memory": object}, "memory"),
		tool("memory_submit_handoff", "Submit your latest checkpoint for human verification. Provide memory.run_id and memory.step.", record{"memory": object}, "memory"),
		tool("memory_list_handoffs", "List verified workspace handoff metadata without loading its evidence.", record{}),
		tool("memory_read_handoff", "Read one verified shared handoff with memory.id.", record{"memory": object}, "memory"),
	}
}

type mcpRequest struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type mcpBridge struct {
	origin    string
	key       string
	workspace string
	user      string
	token     string
	client    *http.Client
}

func newMCPBridge() (mcpBridge, error) {
	raw := strings.TrimSpace(os.Getenv("ANALYZER_MCP_URL"))
	if raw == "" {
		raw = "http://127.0.0.1:8806"
	}
	target, err := url.Parse(raw)
	if err != nil || target.User != nil || target.Hostname() == "" || target.RawQuery != "" || target.Fragment != "" ||
		(target.Path != "" && target.Path != "/") || (target.Scheme != "https" &&
		!(target.Scheme == "http" && (target.Hostname() == "127.0.0.1" || target.Hostname() == "localhost"))) {
		return mcpBridge{}, errors.New("MCP requires a loopback HTTP or trusted HTTPS origin")
	}
	key := strings.TrimSpace(os.Getenv("ANALYZER_MCP_KEY"))
	if len(key) < 24 {
		return mcpBridge{}, errors.New("configure ANALYZER_MCP_KEY before starting the MCP bridge")
	}
	return mcpBridge{origin: target.Scheme + "://" + target.Host, key: key, workspace: os.Getenv("ANALYZER_AGENT_WORKSPACE"),
		user: os.Getenv("ANALYZER_AGENT_USER"), token: os.Getenv("ANALYZER_MCP_ACCESS_TOKEN"),
		client: &http.Client{Timeout: 50 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

func (bridge mcpBridge) invoke(ctx context.Context, name string, args record) (json.RawMessage, error) {
	allowed := false
	for _, tool := range agentMCPTools() {
		if tool.Name == name {
			allowed = true
			break
		}
	}
	if !allowed {
		return nil, errors.New("unknown MCP tool")
	}
	if args == nil {
		args = record{}
	}
	args["tool"] = name
	payload, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, bridge.origin+"/agent-tools", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", bridge.origin)
	req.Header.Set("X-Analyzer-Workspace", bridge.workspace)
	req.Header.Set("X-Analyzer-Agent-Key", bridge.key)
	if bridge.token != "" {
		req.SetBasicAuth(bridge.user, bridge.token)
	}
	resp, err := bridge.client.Do(req)
	if err != nil {
		return nil, errors.New("could not reach the Database Analyzer agent endpoint")
	}
	defer resp.Body.Close()
	const maxResponse = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || len(raw) > maxResponse || !json.Valid(raw) {
		return nil, errors.New("invalid agent endpoint response")
	}
	if resp.StatusCode != http.StatusOK {
		var payload struct{ Error string }
		if json.Unmarshal(raw, &payload) == nil && payload.Error != "" {
			return nil, errors.New(payload.Error)
		}
		return nil, errors.New("agent endpoint rejected the request")
	}
	return json.RawMessage(raw), nil
}

func runMCPStdio(ctx context.Context, input io.Reader, output io.Writer, bridge mcpBridge) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), 256<<10)
	writer := json.NewEncoder(output)
	initialized := false
	for scanner.Scan() {
		var request mcpRequest
		if json.Unmarshal(scanner.Bytes(), &request) != nil {
			if err := writer.Encode(record{"jsonrpc": "2.0", "id": nil, "error": record{"code": -32700, "message": "Invalid JSON"}}); err != nil {
				return err
			}
			continue
		}
		if request.ID == nil || string(request.ID) == "null" {
			continue
		}
		reply := record{"jsonrpc": "2.0", "id": request.ID}
		switch {
		case request.Version != "2.0":
			reply["error"] = record{"code": -32600, "message": "Invalid JSON-RPC request"}
		case request.Method == "initialize":
			var params struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(request.Params, &params)
			version := "2025-11-25"
			if params.ProtocolVersion == "2024-11-05" || params.ProtocolVersion == "2025-03-26" || params.ProtocolVersion == "2025-06-18" {
				version = params.ProtocolVersion
			}
			reply["result"] = record{"protocolVersion": version, "serverInfo": record{"name": "database-analyzer", "version": "1.0.0"}, "capabilities": record{"tools": record{}}}
			initialized = true
		case request.Method == "ping":
			reply["result"] = record{}
		case !initialized:
			reply["error"] = record{"code": -32002, "message": "Initialize the MCP session first"}
		case request.Method == "tools/list":
			reply["result"] = record{"tools": agentMCPTools()}
		case request.Method == "tools/call":
			var call struct {
				Name      string
				Arguments record
			}
			if json.Unmarshal(request.Params, &call) != nil || call.Name == "" {
				reply["error"] = record{"code": -32602, "message": "Invalid tool arguments"}
				break
			}
			data, err := bridge.invoke(ctx, call.Name, call.Arguments)
			if err != nil {
				reply["result"] = record{"isError": true, "content": []record{{"type": "text", "text": err.Error()}}}
			} else {
				reply["result"] = record{"content": []record{{"type": "text", "text": string(data)}}}
			}
		default:
			reply["error"] = record{"code": -32601, "message": "Method not found"}
		}
		if err := writer.Encode(reply); err != nil {
			return err
		}
	}
	return scanner.Err()
}
