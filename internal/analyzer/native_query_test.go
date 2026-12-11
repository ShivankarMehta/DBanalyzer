package analyzer

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSearchReportBindsInspectedIndexAndSource(t *testing.T) {
	var requests atomic.Int32
	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != "/events/_search" || r.Method != "POST" || r.Header.Get("Authorization") != "ApiKey sample-token" {
			t.Errorf("unexpected search request %s %s", r.Method, r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"hits":{"total":{"value":1,"relation":"eq"},"hits":[{"_index":"events","_id":"1","_source":{"name":"checkout"}}]}}`))
	}))
	defer cloud.Close()
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(cloud.URL, "http://"))
	tls := false
	source := inspection{Engine: "elasticsearch", Config: connection{Host: host, Port: port, TLS: &tls, Password: "sample-token"}}
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	c, err := state.saveCatalog(t.Context(), catalog{Engine: source.Engine, Database: "fixture", SourceID: scopedSourceIdentity(t.Context(), source),
		Objects: []object{newObject("events", "search index")}})
	if err != nil {
		t.Fatal(err)
	}
	input := searchReportRequest{inspection: source, Snapshot: c.SnapshotID, Index: "events", Query: "checkout", Size: 1, Preview: true}
	preview, err := state.runSearchReport(t.Context(), input)
	if err != nil || preview.Native.Status != "ready" || requests.Load() != 0 || strings.Contains(preview.Native.Command, "sample-token") {
		t.Fatalf("preview=%+v network requests=%d err=%v", preview, requests.Load(), err)
	}
	input.Preview = false
	result, err := state.runSearchReport(t.Context(), input)
	if err != nil || result.Native.Status != "complete" || result.Limited || requests.Load() != 1 || len(result.Rows) != 1 {
		t.Fatalf("search=%+v requests=%d err=%v", result, requests.Load(), err)
	}
	for _, index := range []string{"unknown", "*", "events,other"} {
		input.Index = index
		if _, err := state.runSearchReport(t.Context(), input); err == nil {
			t.Fatalf("accepted index %q", index)
		}
	}
	input.Index = "events"
	input.Config.Port = "1"
	if _, err := state.runSearchReport(t.Context(), input); err == nil || requests.Load() != 1 {
		t.Fatal("accepted a different source")
	}
}

func TestNativeQueryFixtures(t *testing.T) {
	for _, result := range runNativeQueryFixtures(t.Context()) {
		if result["passed"] != true {
			t.Errorf("failed native check: %+v", result)
		}
	}
}
