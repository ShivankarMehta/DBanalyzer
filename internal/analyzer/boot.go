package analyzer

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// Run starts the selected process mode: MCP stdio, the developer CLI,
// the scale-demo CLI, or the HTTP service.
func Run() {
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
	port := listenPort()
	address := "127.0.0.1:" + port
	if renderDemo || (policy != nil && os.Getenv("RENDER") == "true") {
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
	app := handlerWithPolicy(port, policy, state)
	if policy != nil && policy.localGoogle {
		guestState, err := openAppState(filepath.Join(dir, "guest-demo"))
		if err != nil {
			log.Fatal(err)
		}
		defer guestState.db.Close()
		if err := guestState.prepareRenderDemo(context.Background()); err != nil {
			log.Fatal(err)
		}
		app = withLocalGoogleGuest(port, app, guestState)
	}
	server := &http.Server{Addr: address, Handler: app, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 20 * time.Second, IdleTimeout: 60 * time.Second}
	fmt.Printf("Database Analyzer (%s) is available at http://%s\n", startupModeLabel(renderDemo, policy), address)
	log.Fatal(server.ListenAndServe())
}

func listenPort() string {
	if port := os.Getenv("PORT"); port != "" {
		return port
	}
	return "8765"
}
