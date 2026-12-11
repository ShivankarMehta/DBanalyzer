package analyzer

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"database-analyzer/web"
)

func TestRepositoryLayout(t *testing.T) {
	root := moduleRoot(t)
	var misplaced []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := entry.Name()
		if entry.IsDir() && (name == ".git" || name == ".go-cache" || name == "node_modules" || name == ".scale-demo" || name == "dist") {
			return filepath.SkipDir
		}
		if entry.IsDir() || !strings.HasSuffix(name, ".go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		switch {
		case strings.HasPrefix(rel, "cmd/database-analyzer/"):
		case strings.HasPrefix(rel, "internal/"):
		case rel == "web/embed.go":
		default:
			misplaced = append(misplaced, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(misplaced) > 0 {
		t.Fatalf("Go files outside cmd/database-analyzer, internal, or web/embed.go: %s", strings.Join(misplaced, ", "))
	}
	boot, err := os.ReadFile(filepath.Join(root, "internal", "analyzer", "boot.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(boot), "func Run(") {
		t.Fatal("internal/analyzer/boot.go must define Run")
	}
	cmd, err := os.ReadFile(filepath.Join(root, "cmd", "database-analyzer", "main.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cmd), "analyzer.Run()") {
		t.Fatal("cmd/database-analyzer must call analyzer.Run")
	}
	if _, err := os.Stat(filepath.Join(root, "internal", "analyzer")); err != nil {
		t.Fatal(err)
	}
}

func TestEmbeddedUIMatchesDisk(t *testing.T) {
	diskRoot := filepath.Join(moduleRoot(t), "web")
	var want []string
	err := filepath.WalkDir(diskRoot, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := entry.Name()
		if entry.IsDir() {
			if path != diskRoot && (strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || strings.HasSuffix(name, ".go") {
			return nil
		}
		rel, err := filepath.Rel(diskRoot, path)
		if err != nil {
			return err
		}
		want = append(want, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	err = fs.WalkDir(web.FS, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() {
			got = append(got, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(want, got) {
		t.Fatalf("embedded UI files differ from web/\n disk: %v\n embed: %v", want, got)
	}
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}
