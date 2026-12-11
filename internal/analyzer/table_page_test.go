package analyzer

import "testing"

func TestBrowseTableBeyondReportPreview(t *testing.T) {
	ctx := t.Context()
	state, err := openAppState(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer state.db.Close()
	source := inspection{Engine: "demo"}
	catalog, err := inspect(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	catalog.SourceID = sourceIdentity(source)
	catalog, err = state.saveCatalog(ctx, catalog)
	if err != nil {
		t.Fatal(err)
	}
	request := tablePageRequest{inspection: source, Snapshot: catalog.SnapshotID, Table: "orders", Offset: 9950, Size: 50}
	page, err := state.browseTablePage(ctx, request)
	if err != nil || !page.More || len(page.Rows) != 50 || page.Rows[0][0] != int64(9951) {
		t.Fatalf("unexpected page: %+v (%v)", page, err)
	}
	request.Offset += request.Size
	last, err := state.browseTablePage(ctx, request)
	if err != nil || last.More || len(last.Rows) != 4 || last.Rows[0][0] != int64(10001) {
		t.Fatalf("unexpected final page: %+v (%v)", last, err)
	}
	request.Table = "order_totals"
	view, err := state.browseTablePage(ctx, request)
	if err != nil || len(view.Rows) != 4 || len(view.Headers) != 2 {
		t.Fatalf("could not browse view: %+v (%v)", view, err)
	}
	request.Engine = "demo-mysql"
	if _, err := state.browseTablePage(ctx, request); err == nil {
		t.Fatal("accepted a snapshot from another source")
	}
}
