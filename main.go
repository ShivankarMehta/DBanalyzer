package main

import (
	"context"
	"embed"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

//go:embed web
var assets embed.FS

type object struct {
	Name        string   `json:"name"`
	Kind        string   `json:"kind"`
	Namespace   string   `json:"namespace,omitempty"`
	Description string   `json:"description,omitempty"`
	Partial     bool     `json:"partial,omitempty"`
	Fields      []record `json:"fields"`
	References  []record `json:"references"`
	Indexes     []record `json:"indexes"`
	Constraints []record `json:"constraints,omitempty"`
	SampleCount *int     `json:"sample_count,omitempty"`
	Validator   any      `json:"validator,omitempty"`
}

type record map[string]any

func newObject(name, kind string) object {
	return object{Name: name, Kind: kind, Fields: []record{}, References: []record{}, Indexes: []record{}}
}

type catalog struct {
	ConnectorID string    `json:"connector_id,omitempty"`
	WorkspaceID string    `json:"workspace_id,omitempty"`
	SourceID    string    `json:"source_id,omitempty"`
	SnapshotID  string    `json:"snapshot_id,omitempty"`
	Engine      string    `json:"engine"`
	Database    string    `json:"database"`
	Objects     []object  `json:"objects"`
	Demo        *demoSpec `json:"demo,omitempty"`
	DemoID      string    `json:"demo_id,omitempty"`
}

type connection struct {
	Path, Host, Database, Namespace, User, Password, URI string
	Port                                                 string
	TLS                                                  *bool
	Sample                                               bool
}

func (c connection) tls() bool { return c.TLS == nil || *c.TLS }

type inspection struct {
	Engine      string
	Config      connection
	ConnectorID string `json:"connector_id,omitempty"`
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		bridge, err := newMCPBridge()
		if err != nil {
			log.Fatal(err)
		}
		if err = runMCPStdio(context.Background(), os.Stdin, os.Stdout, bridge); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "developer" {
		if err := runDeveloperCLI(os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "scale-demo" {
		if err := runScaleCLI(os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if err := enforceStartupMode(); err != nil {
		log.Fatal(err)
	}
	renderDemo := os.Getenv("ANALYZER_RENDER_DEMO") == "1"
	if path := os.Getenv("ANALYZER_SCALE_MANIFEST"); path != "" && !renderDemo {
		manifest, err := readScaleManifest(path)
		if err != nil {
			log.Fatal(err)
		}
		registerScaleFixtures(manifest)
	}
	policy, err := loadHostedPolicy()
	if err != nil {
		log.Fatal(err)
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "8765"
	}
	address := "127.0.0.1:" + port
	if renderDemo {
		address = "0.0.0.0:" + port
	}
	dir := os.Getenv("ANALYZER_STATE_DIR")
	if dir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			log.Fatal(err)
		}
		dir = filepath.Join(base, "GFG Database Analyzer")
	}
	state, err := openAppState(dir)
	if err != nil {
		log.Fatal(err)
	}
	defer state.db.Close()
	if renderDemo {
		if err := state.prepareRenderDemo(context.Background()); err != nil {
			log.Fatal(err)
		}
	}
	if policy != nil {
		for _, account := range policy.accounts {
			for _, workspace := range account.Workspaces {
				if _, err := state.workspaceAIConfig(context.Background(), workspace); err != nil {
					log.Fatal("hosted account refers to an unavailable workspace")
				}
			}
		}
	}
	reserveCloudCall = state.reserveRequest
	if err := state.startWorkers(context.Background()); err != nil {
		log.Fatal(err)
	}
	server := &http.Server{Addr: address, Handler: handlerWithPolicy(port, policy, state), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 20 * time.Second, IdleTimeout: 60 * time.Second}
	fmt.Printf("Database Analyzer (%s) is available at http://%s\n", startupModeLabel(renderDemo, policy), address)
	log.Fatal(server.ListenAndServe())
}
