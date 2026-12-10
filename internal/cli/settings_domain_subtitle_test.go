package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/heartleo/zlib/internal/config"
)

// A domain page with nothing saved says the pool picks the first request's
// domain; there is no pin to name and no key that sets one.
func TestSettingsDomainSubtitleReportsThePool(t *testing.T) {
	clearDomainEnvironment(t)
	model := domainPage(t)
	view := ansi.Strip(model.View().Content)
	if !strings.Contains(view, "Current: none yet") || !strings.Contains(view, "the pool picks one") {
		t.Fatalf("domain page does not report an empty state:\n%s", view)
	}
	for _, gone := range []string{"pinned", "Automatic", "enter use"} {
		if strings.Contains(view, gone) {
			t.Errorf("domain page still offers %q:\n%s", gone, view)
		}
	}
}

// A saved domain is the one the next run starts from, and the page shows it
// without calling it pinned: the pool may still move on.
func TestSettingsDomainSubtitleShowsTheSavedDomain(t *testing.T) {
	clearDomainEnvironment(t)
	domainPage(t) // isolates the config directory before anything is saved
	if err := config.SaveSession(config.Session{Domain: "https://z-lib.gd"}); err != nil {
		t.Fatal(err)
	}
	model, err := newSettingsModel(t.Context(), testSettingsStore(t), "domain")
	if err != nil {
		t.Fatal(err)
	}
	model.width, model.height = 100, 40
	view := ansi.Strip(model.View().Content)
	if !strings.Contains(view, "Current: z-lib.gd (●)") {
		t.Fatalf("domain page does not name the saved domain:\n%s", view)
	}
	if strings.Contains(view, "pinned") {
		t.Errorf("domain page calls a remembered domain pinned:\n%s", view)
	}
}

// Enter on a domain row changes nothing: the page reports, the pool chooses.
// No .env under either location may gain a domain line.
func TestSettingsDomainEnterWritesNoFile(t *testing.T) {
	clearDomainEnvironment(t)
	model := domainPage(t, "https://mirror.example")
	model.cursor = slices.Index(model.domains, "https://mirror.example")
	before := dotEnvSnapshot(t)

	model, _ = settingsStep(t, model, key("enter"))
	if model.page != "domain" {
		t.Fatalf("enter left the page: %q", model.page)
	}
	if !strings.Contains(model.message, "The pool picks the domain") {
		t.Errorf("message = %q, want the pool explanation", model.message)
	}
	after := dotEnvSnapshot(t)
	if len(before) != len(after) {
		t.Fatalf(".env set changed: %v -> %v", before, after)
	}
	for path, content := range after {
		if before[path] != content {
			t.Errorf("%s changed on enter: %q", path, content)
		}
		if strings.Contains(content, legacyDomainEnv) {
			t.Errorf("%s gained a domain line: %q", path, content)
		}
	}
}

// dotEnvSnapshot reads both .env locations a settings save could touch.
func dotEnvSnapshot(t *testing.T) map[string]string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	global, err := globalDotEnvPath()
	if err != nil {
		t.Fatal(err)
	}
	paths := []string{filepath.Join(wd, ".env"), global}
	out := map[string]string{}
	for _, path := range paths {
		content, err := os.ReadFile(path)
		if err != nil {
			if !os.IsNotExist(err) {
				t.Fatal(err)
			}
			continue
		}
		out[path] = string(content)
	}
	return out
}

// Trusting a mirror says the pool may now pick it, since trusting is what makes
// a mirror a pool member. It must not teach a manual switch.
func TestMirrorsAddSaysThePoolMayPickIt(t *testing.T) {
	isolateMirrors(t)
	stubVerifyMirror(t, nil)
	var out, status bytes.Buffer
	if err := addMirrorCommand(t.Context(), "mirror.example", "", true, false, nil, &out, &status); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "The pool may also pick it") {
		t.Errorf("add output = %q, want the pool notice", out.String())
	}
	for _, gone := range []string{"zlib config network domain", legacyDomainEnv} {
		if strings.Contains(out.String(), gone) {
			t.Errorf("add output = %q, still names %q", out.String(), gone)
		}
	}
}

// Removing the current mirror says the pool picks another, rather than telling
// the user to choose one by hand.
func TestMirrorsRemoveSaysThePoolPicksAnother(t *testing.T) {
	isolateMirrors(t, "https://mirror.example", "https://other.example")
	if err := config.SaveSession(config.Session{Domain: "https://mirror.example"}); err != nil {
		t.Fatal(err)
	}
	var out, status bytes.Buffer
	if err := removeMirrorCommand("mirror.example", false, &out, &status); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(status.String(), "the pool picks another") {
		t.Errorf("status = %q, want the pool notice", status.String())
	}
}
