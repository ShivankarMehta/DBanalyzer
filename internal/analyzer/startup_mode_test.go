package analyzer

import "testing"

func TestEnforceStartupModeLocalOnly(t *testing.T) {
	t.Setenv("ANALYZER_LOCAL_ONLY", "1")
	t.Setenv("ANALYZER_PUBLIC_ORIGIN", "https://example.com")
	if err := enforceStartupMode(); err == nil {
		t.Fatal("expected hosted settings to be rejected")
	}
	t.Setenv("ANALYZER_PUBLIC_ORIGIN", "")
	if err := enforceStartupMode(); err != nil {
		t.Fatal(err)
	}
}

func TestStartupModeLabel(t *testing.T) {
	if got := startupModeLabel(true, nil); got != "public-demo" {
		t.Fatalf("got %q", got)
	}
	if got := startupModeLabel(false, &hostedPolicy{}); got != "hosted" {
		t.Fatalf("got %q", got)
	}
	if got := startupModeLabel(false, nil); got != "local" {
		t.Fatalf("got %q", got)
	}
}
