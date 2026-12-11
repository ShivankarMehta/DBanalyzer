package analyzer

import "testing"

func TestReadinessDialAddress(t *testing.T) {
	if _, ok := readinessDialAddress(inspection{Engine: "sqlite", Config: connection{Path: "app.db"}}); ok {
		t.Fatal("sqlite is a file connection")
	}
	if _, ok := readinessDialAddress(inspection{Engine: "bigquery", Config: connection{Database: "project"}}); ok {
		t.Fatal("bigquery uses its public API host")
	}
	got, ok := readinessDialAddress(inspection{Engine: "neo4j", Config: connection{Host: "db.internal", Port: "7473"}})
	if !ok || got != "db.internal:7473" {
		t.Fatalf("neo4j address %q ok=%v", got, ok)
	}
	got, ok = readinessDialAddress(inspection{Engine: "mongodb", Config: connection{URI: "mongodb://reader:secret@127.0.0.1:27017/app"}})
	if !ok || got != "127.0.0.1:27017" {
		t.Fatalf("mongodb address %q ok=%v", got, ok)
	}
	if _, ok := readinessDialAddress(inspection{Engine: "mongodb", Config: connection{URI: "mongodb+srv://cluster.example/app"}}); ok {
		t.Fatal("mongodb+srv has no single TCP port")
	}
}
