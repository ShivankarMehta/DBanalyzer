package analyzer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

func runDeveloperCLI(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: dbanalyzer developer URL < request.json")
	}
	base, err := url.Parse(args[0])
	if err != nil || base.Hostname() == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" ||
		(base.Path != "" && base.Path != "/") || (base.Scheme != "https" && !(base.Scheme == "http" && (base.Hostname() == "127.0.0.1" || base.Hostname() == "localhost"))) {
		return errors.New("use an HTTPS origin or the local loopback app")
	}
	origin := base.Scheme + "://" + base.Host
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/developer-workflows", io.LimitReader(os.Stdin, 256<<10))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	req.Header.Set("X-Analyzer-Workspace", os.Getenv("ANALYZER_DEV_WORKSPACE"))
	if token := strings.TrimSpace(os.Getenv("ANALYZER_DEV_TOKEN")); token != "" {
		user := strings.TrimSpace(os.Getenv("ANALYZER_DEV_USER"))
		if user == "" {
			return errors.New("set ANALYZER_DEV_USER with the hosted access token")
		}
		req.SetBasicAuth(user, token)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		var reply struct{ Error string }
		_ = json.NewDecoder(io.LimitReader(response.Body, 65536)).Decode(&reply)
		return fmt.Errorf("developer action failed (HTTP %d): %s", response.StatusCode, reply.Error)
	}
	_, err = io.Copy(os.Stdout, response.Body)
	return err
}
