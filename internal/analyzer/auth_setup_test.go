package analyzer

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestLocalLoginHidesUnavailableMethods(t *testing.T) {
	app := handler("8806")
	login := httptest.NewRecorder()
	app.ServeHTTP(login, httptest.NewRequest(http.MethodGet, "http://localhost:8806/login", nil))
	for _, method := range []string{"email", "register", "google", "corporate", "token"} {
		path := "/auth/setup/" + method
		if strings.Contains(login.Body.String(), `href="`+path+`"`) {
			t.Errorf("login shows unavailable setup route %s", path)
		}
		page := httptest.NewRecorder()
		app.ServeHTTP(page, httptest.NewRequest(http.MethodGet, "http://localhost:8806"+path, nil))
		if page.Code != http.StatusSeeOther || page.Header().Get("Location") != "/login" {
			t.Errorf("setup %s returned %d and location %q", method, page.Code, page.Header().Get("Location"))
		}
	}
}

func TestConfiguredLoginShowsBothProviderLinks(t *testing.T) {
	page := httptest.NewRecorder()
	renderHostedLogin(page, hostedLoginOptions{Google: true, Provider: true, Corporate: true, Email: true, Token: true})
	for _, path := range []string{"/auth/login", "/auth/setup/corporate", "/auth/email", "/auth/register", "/auth/token"} {
		if !strings.Contains(page.Body.String(), `href="`+path+`"`) {
			t.Errorf("configured link missing %s", path)
		}
	}
}
