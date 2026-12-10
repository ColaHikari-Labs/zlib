package cli

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/heartleo/zlib/internal/config"
)

// Sign-in picks the domain the same way every other command does: the saved
// domain when there is one, the pool otherwise. A variable from an older
// version is ignored rather than obeyed.
func TestResolveLoginDomain(t *testing.T) {
	t.Run("remembered", func(t *testing.T) {
		clearDomainEnvironment(t)
		if err := config.SaveSession(config.Session{Domain: "https://z-lib.gl"}); err != nil {
			t.Fatal(err)
		}
		// The saved domain is the only pool member and it is not reachable from
		// a test, so a returned domain proves the remembered path skipped the
		// probe.
		originalPool := domainPool
		domainPool = func() []string { return []string{"https://z-lib.gl"} }
		t.Cleanup(func() { domainPool = originalPool })

		got, err := resolveLoginDomain(context.Background())
		if err != nil {
			t.Fatalf("resolveLoginDomain() error = %v", err)
		}
		if got != "https://z-lib.gl" {
			t.Errorf("resolveLoginDomain() = %q, want the saved domain", got)
		}
	})

	t.Run("pool", func(t *testing.T) {
		clearDomainEnvironment(t)
		server := probeAnsweringServer(t)
		originalPool := domainPool
		domainPool = func() []string { return []string{server} }
		t.Cleanup(func() { domainPool = originalPool })

		got, err := resolveLoginDomain(context.Background())
		if err != nil {
			t.Fatalf("resolveLoginDomain() error = %v", err)
		}
		if got != server {
			t.Errorf("resolveLoginDomain() = %q, want the answering pool member %q", got, server)
		}
	})

	t.Run("old variable is ignored", func(t *testing.T) {
		clearDomainEnvironment(t)
		t.Setenv(legacyDomainEnv, "https://z-lib.sk")
		if err := config.SaveSession(config.Session{Domain: "https://z-lib.gl"}); err != nil {
			t.Fatal(err)
		}
		got, err := resolveLoginDomain(context.Background())
		if err != nil {
			t.Fatalf("resolveLoginDomain() error = %v", err)
		}
		if got != "https://z-lib.gl" {
			t.Errorf("resolveLoginDomain() = %q, want the saved domain, not the old variable", got)
		}
	})
}

// probeAnsweringServer answers the EAPI probe so a selection test never needs
// the network.
func probeAnsweringServer(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"success":1,"domains":[]}`))
	}))
	t.Cleanup(server.Close)
	return server.URL
}

func TestRememberLoginEmailPreservesOtherPreferences(t *testing.T) {
	isolateConfigHome(t)
	if err := config.SaveConfig(config.Config{Theme: "dracula"}); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	if err := rememberLoginEmail("reader@example.com"); err != nil {
		t.Fatalf("rememberLoginEmail() error = %v", err)
	}

	cfg, err := config.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if cfg.LastLoginEmail != "reader@example.com" {
		t.Errorf("LastLoginEmail = %q, want %q", cfg.LastLoginEmail, "reader@example.com")
	}
	if cfg.Theme != "dracula" {
		t.Errorf("Theme = %q, want %q", cfg.Theme, "dracula")
	}
	if got := rememberedLoginEmail(); got != "reader@example.com" {
		t.Errorf("rememberedLoginEmail() = %q, want %q", got, "reader@example.com")
	}

	data, err := os.ReadFile(config.ConfigPath())
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if strings.Contains(strings.ToLower(string(data)), "password") {
		t.Fatalf("config must not persist a password: %s", data)
	}
}

func TestRememberLoginEmailIgnoresBlankEmail(t *testing.T) {
	isolateConfigHome(t)
	if err := config.SaveConfig(config.Config{LastLoginEmail: "reader@example.com"}); err != nil {
		t.Fatalf("SaveConfig() error = %v", err)
	}

	if err := rememberLoginEmail("  "); err != nil {
		t.Fatalf("rememberLoginEmail() error = %v", err)
	}
	if got := rememberedLoginEmail(); got != "reader@example.com" {
		t.Errorf("rememberedLoginEmail() = %q, want existing email", got)
	}
}

func TestResolveEAPIDomainKeepsDirectOrigin(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != eapiProbePath {
			t.Errorf("probed %q, want %q", r.URL.Path, eapiProbePath)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"success":1,"domains":[]}`))
	}))
	defer server.Close()

	got, err := resolveEAPIDomain(context.Background(), server.URL)
	if err != nil {
		t.Fatalf("resolveEAPIDomain() error = %v", err)
	}
	if got != server.URL {
		t.Errorf("resolveEAPIDomain() = %q, want %q", got, server.URL)
	}
}

func TestResolveEAPIDomainRejectsRedirectOffAllowlist(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"success":1,"domains":[]}`))
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+r.URL.Path, http.StatusFound)
	}))
	defer redirector.Close()

	_, err := resolveEAPIDomain(context.Background(), redirector.URL)
	if err == nil {
		t.Fatal("resolveEAPIDomain() accepted a redirect to a host outside the allowlist")
	}
	if !strings.Contains(err.Error(), "not an allowed Z-Library domain") {
		t.Errorf("resolveEAPIDomain() error = %v, want an allowlist rejection", err)
	}
}

func TestResolveEAPIDomainRejectsUnhealthyOrigin(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusNotFound)
	}))
	defer server.Close()

	_, err := resolveEAPIDomain(context.Background(), server.URL)
	if err == nil {
		t.Fatal("resolveEAPIDomain() accepted an origin that does not serve the EAPI")
	}
	if !strings.Contains(err.Error(), "not usable for EAPI") {
		t.Errorf("resolveEAPIDomain() error = %v, want an EAPI usability rejection", err)
	}
	if strings.Contains(err.Error(), legacyDomainEnv) {
		t.Errorf("the failure still teaches a manual switch: %v", err)
	}
}

// Sign-in has no domain flag any more: the pool picks.
func TestLoginRejectsTheRemovedDomainFlag(t *testing.T) {
	err := loginCmd.Flags().Parse([]string{"--domain", "https://z-lib.gd"})
	if err == nil {
		t.Fatal("--domain is still a login flag")
	}
	if !strings.Contains(err.Error(), "unknown flag") {
		t.Fatalf("--domain error = %v, want an unknown flag", err)
	}
}

// Sign-in never writes a domain into a configuration file: a line an older
// version left in the config-dir .env stays byte for byte as it was.
func TestLoginLeavesAnOldDomainLineAlone(t *testing.T) {
	clearDomainEnvironment(t)
	path := isolateShellSession(t)
	global := filepath.Dir(config.SessionPath())
	envPath := filepath.Join(global, ".env")
	original := []byte("# left by an older version\nZLIB_SMTP_PWD=secret\n" + legacyDomainEnv + "=https://z-lib.sk\n")
	if err := os.MkdirAll(global, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(envPath, original, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = path

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/eapi/user/login") {
			w.Write([]byte(`{"success":1,"user":{"id":"7","remix_userkey":"key-7"}}`))
			return
		}
		w.Write([]byte(`{"success":1,"domains":[]}`))
	}))
	defer server.Close()

	originalPool := domainPool
	domainPool = func() []string { return []string{server.URL} }
	t.Cleanup(func() { domainPool = originalPool })

	if _, _, err := loginAccount(context.Background(), loginOptions{
		Email:    "reader@example.com",
		Password: "hunter2",
		Out:      io.Discard,
		Err:      io.Discard,
	}); err != nil {
		t.Fatalf("loginAccount() error = %v", err)
	}

	after, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(after, original) {
		t.Fatalf(".env changed:\nbefore %q\nafter  %q", original, after)
	}
}
