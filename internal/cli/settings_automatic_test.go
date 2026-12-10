package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/heartleo/zlib/internal/config"
	"github.com/heartleo/zlib/internal/zlib"
)

// domainModel opens the settings domain page for a test.
func domainModel(t *testing.T) settingsModel {
	t.Helper()
	store, err := newSettingsStore()
	if err != nil {
		t.Fatalf("newSettingsStore() error = %v", err)
	}
	model, err := newSettingsModel(context.Background(), store, "domain")
	if err != nil {
		t.Fatalf("newSettingsModel() error = %v", err)
	}
	return model
}

func TestAutomaticUnpinsASavedLogin(t *testing.T) {
	clearDomainEnvironment(t)
	origin := "https://z-lib.gd"
	if err := config.SaveSession(config.Session{
		Cookies:      map[string]string{"remix_userid": "1", "remix_userkey": "k"},
		Domain:       origin,
		DomainSource: config.DomainSourceUser,
	}); err != nil {
		t.Fatalf("SaveSession() error = %v", err)
	}

	model := domainModel(t)
	model.useAutomatic()

	session, err := config.LoadSession()
	if err != nil {
		t.Fatalf("LoadSession() error = %v", err)
	}
	if session.DomainSource != config.DomainSourcePool {
		t.Errorf("session source = %q, want %q", session.DomainSource, config.DomainSourcePool)
	}
	if session.Domain != origin {
		t.Errorf("session domain = %q, want the remembered %q", session.Domain, origin)
	}
	if _, ok := readDotEnvDomain(mustGlobalDotEnvPath(t)); ok {
		t.Error("the automatic action left a ZLIB_DOMAIN line in the config-dir .env")
	}

	// The next run must start on the remembered domain without probing: the
	// pool here would fail the run if it were consulted.
	original := domainPool
	domainPool = func() []string { return []string{"http://127.0.0.1:1"} }
	t.Cleanup(func() { domainPool = original })

	choice, err := resolveRunDomain(context.Background(), session)
	if err != nil {
		t.Fatalf("resolveRunDomain() error = %v", err)
	}
	if choice.Domain != origin || choice.Pinned() || !choice.Remembered {
		t.Errorf("choice = %+v, want the remembered pool domain", choice)
	}
}

func TestAutomaticLeavesAWorkingDirectoryPinAlone(t *testing.T) {
	clearDomainEnvironment(t)
	workdir := t.TempDir()
	t.Chdir(workdir)
	path := filepath.Join(workdir, ".env")
	content := "# local override\nZLIB_DOMAIN=https://z-lib.gl\n"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(zlib.EnvDomain, "https://z-lib.gl") // what loadDotEnv would have exported

	session := config.Session{
		Cookies:      map[string]string{"remix_userid": "1", "remix_userkey": "k"},
		Domain:       "https://chosen.example",
		DomainSource: config.DomainSourceUser,
	}
	if err := config.SaveSession(session); err != nil {
		t.Fatalf("SaveSession() error = %v", err)
	}

	model := domainModel(t)
	model.useAutomatic()

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != content {
		t.Errorf("working-directory .env changed: got %q, want %q", after, content)
	}
	updated, err := config.LoadSession()
	if err != nil {
		t.Fatal(err)
	}
	choice := resolveDomain(updated)
	if !choice.Pinned() || choice.Pin != pinEnvFile {
		t.Errorf("choice = %+v, want a working-directory .env pin", choice)
	}
	if choice.Domain != "https://z-lib.gl" {
		t.Errorf("domain = %q, want the workdir assignment", choice.Domain)
	}
}

// mustGlobalDotEnvPath is globalDotEnvPath for tests that have a home dir.
func mustGlobalDotEnvPath(t *testing.T) string {
	t.Helper()
	path, err := globalDotEnvPath()
	if err != nil {
		t.Fatalf("globalDotEnvPath() error = %v", err)
	}
	return path
}
