package cli

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/heartleo/zlib/internal/config"
	"github.com/heartleo/zlib/internal/zlib"
)

// noLoginDomain isolates the session and config and leaves no domain set, as on
// a first run.
func noLoginDomain(t *testing.T) {
	t.Helper()
	isolateShellSession(t)
	unsetLoginDomain(t)
}

// unsetLoginDomain removes ZLIB_DOMAIN for the test. Setting it to "" would
// count as a process override of the saved domain, which an unset one is not.
func unsetLoginDomain(t *testing.T) {
	t.Helper()
	t.Setenv(zlib.EnvDomain, "") // registers the restore
	if err := os.Unsetenv(zlib.EnvDomain); err != nil {
		t.Fatal(err)
	}
}

// useTestPool points both the selection pool and the login resolver at one
// local origin instead of the real mirrors, and lets an http origin stand in
// for a mirror, since the allowlist only names https hosts.
func useTestPool(t *testing.T, origins ...string) {
	t.Helper()
	originalPool, originalParse := domainPool, parseAllowedDomain
	allowed := make(map[string]bool, len(origins))
	for _, origin := range origins {
		allowed[strings.TrimSuffix(origin, "/")] = true
	}
	domainPool = func() []string { return append([]string(nil), origins...) }
	parseAllowedDomain = func(raw string) (string, error) {
		trimmed := strings.TrimSuffix(strings.TrimSpace(raw), "/")
		if allowed[trimmed] {
			return trimmed, nil
		}
		return originalParse(raw)
	}
	t.Cleanup(func() { domainPool, parseAllowedDomain = originalPool, originalParse })
}

// eapiLoginServer answers the EAPI probe and a password login.
func eapiLoginServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case eapiProbePath:
			w.Write([]byte(`{"success":1,"domains":[]}`))
		case "/eapi/user/login":
			w.Write([]byte(`{"success":1,"user":{"id":"7","remix_userkey":"key-7"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestLoginWithoutADomainUsesThePool(t *testing.T) {
	noLoginDomain(t)
	server := eapiLoginServer(t)
	useTestPool(t, server.URL)

	var out bytes.Buffer
	account, accepted, err := loginAccount(context.Background(), loginOptions{
		Email:    "reader@example.com",
		Password: "secret",
		Out:      &out,
		Err:      &out,
	})
	if err != nil {
		t.Fatalf("loginAccount() error = %v", err)
	}
	if !accepted {
		t.Fatal("loginAccount() reported the user backed out")
	}
	if account.Domain != server.URL {
		t.Errorf("account domain = %q, want the pool pick %q", account.Domain, server.URL)
	}
	if account.DomainSource != config.DomainSourcePool {
		t.Errorf("account source = %q, want %q", account.DomainSource, config.DomainSourcePool)
	}
	if account.Cookies["remix_userkey"] != "key-7" {
		t.Errorf("cookies = %v, want the login's remix_userkey", account.Cookies)
	}
	session, err := config.LoadSession()
	if err != nil {
		t.Fatalf("LoadSession() error = %v", err)
	}
	if session.DomainSource != config.DomainSourcePool {
		t.Errorf("session source = %q, want a pool choice", session.DomainSource)
	}
	if _, err := os.Stat(os.ExpandEnv("$HOME/.config/zlib/.env")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a pool login must not create a .env: %v", err)
	}
}

func TestLoginWithADomainPinsIt(t *testing.T) {
	noLoginDomain(t)
	server := eapiLoginServer(t)
	// The pool would choose a dead origin; naming the good one must win.
	useTestPool(t, server.URL, "http://127.0.0.1:1")

	var out bytes.Buffer
	account, accepted, err := loginAccount(context.Background(), loginOptions{
		Email:    "reader@example.com",
		Password: "secret",
		Domain:   server.URL + "/",
		Out:      &out,
		Err:      &out,
	})
	if err != nil {
		t.Fatalf("loginAccount() error = %v", err)
	}
	if !accepted {
		t.Fatal("loginAccount() reported the user backed out")
	}
	if account.Domain != server.URL {
		t.Errorf("account domain = %q, want %q", account.Domain, server.URL)
	}
	if account.DomainSource != config.DomainSourceUser {
		t.Errorf("account source = %q, want %q", account.DomainSource, config.DomainSourceUser)
	}
}

func TestLoginImportsCookiesWithoutADomain(t *testing.T) {
	noLoginDomain(t)
	server := eapiLoginServer(t)
	useTestPool(t, server.URL)
	cookieFile := writeCookieFile(t, cookieFileFor(t, server.URL))

	var out bytes.Buffer
	account, accepted, err := loginAccount(context.Background(), loginOptions{
		CookieFile: cookieFile,
		Label:      "imported",
		Out:        &out,
		Err:        &out,
	})
	if err != nil {
		t.Fatalf("loginAccount() error = %v", err)
	}
	if !accepted {
		t.Fatal("loginAccount() reported the user backed out")
	}
	if account.Domain != server.URL || account.DomainSource != config.DomainSourcePool {
		t.Errorf("account = %q/%q, want the pool origin", account.Domain, account.DomainSource)
	}
	if !strings.Contains(out.String(), "Imported") {
		t.Errorf("output = %q, want the import confirmation", out.String())
	}
}

// cookieFileFor writes a Netscape cookie file authenticating against origin.
func cookieFileFor(t *testing.T, origin string) string {
	t.Helper()
	target, err := url.Parse(origin)
	if err != nil {
		t.Fatal(err)
	}
	host := target.Hostname()
	var b strings.Builder
	b.WriteString("# Netscape HTTP Cookie File\n")
	for _, name := range []string{"remix_userid", "remix_userkey"} {
		b.WriteString(strings.Join([]string{host, "FALSE", "/", "FALSE", "0", name, "value-" + name}, "\t"))
		b.WriteString("\n")
	}
	return b.String()
}

func TestLoginRewritesAnExistingDomainLine(t *testing.T) {
	noLoginDomain(t)
	server := eapiLoginServer(t)
	useTestPool(t, server.URL)
	path, err := globalDotEnvPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	original := "# keep this comment\nZLIB_PROXY=http://proxy.example:8080\nZLIB_DOMAIN=https://z-lib.gd\n"
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if _, _, err := loginAccount(context.Background(), loginOptions{
		Email:    "reader@example.com",
		Password: "secret",
		Domain:   server.URL,
		Out:      &out,
		Err:      &out,
	}); err != nil {
		t.Fatalf("loginAccount() error = %v", err)
	}

	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := domainLines(string(content))
	if len(lines) != 1 {
		t.Fatalf("ZLIB_DOMAIN lines = %v, want exactly one", lines)
	}
	if !strings.Contains(lines[0], server.URL) {
		t.Errorf("line = %q, want it rewritten to %q (output %q)", lines[0], server.URL, out.String())
	}
	if !strings.Contains(string(content), "ZLIB_PROXY=http://proxy.example:8080") {
		t.Errorf("login dropped an unrelated setting: %s", content)
	}
}

func TestLoginDoesNotCreateADomainLine(t *testing.T) {
	noLoginDomain(t)
	server := eapiLoginServer(t)
	useTestPool(t, server.URL)
	path, err := globalDotEnvPath()
	if err != nil {
		t.Fatal(err)
	}
	original := "ZLIB_PROXY=http://proxy.example:8080\n"
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if _, _, err := loginAccount(context.Background(), loginOptions{
		Email:    "reader@example.com",
		Password: "secret",
		Domain:   server.URL,
		Out:      &out,
		Err:      &out,
	}); err != nil {
		t.Fatalf("loginAccount() error = %v", err)
	}

	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != original {
		t.Errorf("a login must not pin the domain in .env: got %q, want %q", content, original)
	}
}

// domainLines returns the ZLIB_DOMAIN assignments of an .env file.
func domainLines(content string) []string {
	var lines []string
	for _, line := range strings.Split(content, "\n") {
		if dotEnvDomainRe.MatchString(line) {
			lines = append(lines, line)
		}
	}
	return lines
}
