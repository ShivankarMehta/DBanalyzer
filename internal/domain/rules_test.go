package domain

import "testing"

func TestCapabilityFollowsEnginePolicy(t *testing.T) {
	pg := Capability("PostgreSQL", "PostgreSQL")
	if pg.ID != "postgresql" || !pg.SupportsSQLExecute() || !pg.HybridSQL || pg.Maturity != "full" {
		t.Fatalf("postgresql policy = %+v", pg)
	}
	redis := Capability("redis", "Redis")
	if redis.SupportsSQLExecute() || redis.NLAnalytics != "degraded" {
		t.Fatalf("redis policy = %+v", redis)
	}
	if got := Capability("", ""); got.ID != "unknown" || got.Label != "unknown" {
		t.Fatalf("empty engine = %+v", got)
	}
}

func TestConnectionDefaultsToVerifiedTLS(t *testing.T) {
	if !(Connection{}).UseTLS() {
		t.Fatal("a missing TLS setting verifies TLS")
	}
	off := false
	if (Connection{TLS: &off}).UseTLS() {
		t.Fatal("an explicit false disables TLS")
	}
}

func TestCatalogEngineIDPrefersConnector(t *testing.T) {
	if got := (Catalog{Engine: "sqlite"}).EngineID("fallback"); got != "sqlite" {
		t.Fatalf("engine id = %s", got)
	}
	if got := (Catalog{ConnectorID: "mysql", Engine: "sqlite"}).EngineID("fallback"); got != "mysql" {
		t.Fatalf("connector id = %s", got)
	}
	if got := (Catalog{}).EngineID("fallback"); got != "fallback" {
		t.Fatalf("fallback = %s", got)
	}
}

func TestReportFilterRejectsAnUnknownOperator(t *testing.T) {
	_, err := (ReportFilter{Field: "id", Operator: "like", Type: "text", Value: "a"}).ParsedValue()
	if err == nil {
		t.Fatal("like is not a report filter operator")
	}
}

func TestEmbeddedInspectionPointer(t *testing.T) {
	type request struct{ Inspection }
	req := &request{Inspection: Inspection{Engine: "sqlite"}}
	if req.AsInspection().Engine != "sqlite" {
		t.Fatal("promoted AsInspection did not reach the embedded inspection")
	}
}
