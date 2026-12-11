package analyzer

import (
	"fmt"
	"os"
	"strings"
)

// enforceStartupMode keeps laptop-local runs from accidentally enabling hosted
// auth or public bind when ANALYZER_LOCAL_ONLY=1.
func enforceStartupMode() error {
	if os.Getenv("ANALYZER_LOCAL_ONLY") != "1" {
		return nil
	}
	var found []string
	for _, key := range []string{
		"ANALYZER_PUBLIC_ORIGIN",
		"ANALYZER_LOCAL_GOOGLE_OAUTH",
		"ANALYZER_ACCOUNTS_FILE",
		"ANALYZER_AUTH_SMTP_HOST",
		"ANALYZER_OIDC_CLIENT_ID",
		"ANALYZER_OIDC_CLIENT_SECRET",
		"ANALYZER_OIDC_ISSUER",
		"ANALYZER_CORPORATE_OIDC_CLIENT_ID",
		"ANALYZER_CORPORATE_OIDC_CLIENT_SECRET",
		"ANALYZER_CORPORATE_OIDC_ISSUER",
		"ANALYZER_RENDER_DEMO",
	} {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			found = append(found, key)
		}
	}
	if len(found) == 0 {
		return nil
	}
	return fmt.Errorf("ANALYZER_LOCAL_ONLY=1 forbids hosted settings: %s", strings.Join(found, ", "))
}

func startupModeLabel(renderDemo bool, policy *hostedPolicy) string {
	switch {
	case renderDemo:
		return "public-demo"
	case policy != nil:
		return "hosted"
	default:
		return "local"
	}
}
