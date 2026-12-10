package cli

import (
	"bytes"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/heartleo/zlib/internal/config"
	zlib "github.com/heartleo/zlib/internal/zlib"
)

// The domain page says the pool chooses when nothing pins a domain.
func TestSettingsDomainSubtitleNamesThePool(t *testing.T) {
	clearDomainEnvironment(t)
	model := domainModel(t)
	view := ansi.Strip(model.View().Content)
	if !strings.Contains(view, "Current: Automatic (pool)") {
		t.Fatalf("domain page subtitle does not name the pool:\n%s", view)
	}
	if strings.Contains(view, "pinned") {
		t.Fatalf("an unpinned domain page claims a pin:\n%s", view)
	}
}

// A domain a pin decides carries the marker, so the page never suggests the
// pool is in charge of it.
func TestSettingsDomainSubtitleMarksAPin(t *testing.T) {
	clearDomainEnvironment(t)
	t.Setenv(zlib.EnvDomain, "https://z-lib.gd")
	model := domainModel(t)
	view := ansi.Strip(model.View().Content)
	if !strings.Contains(view, "Current: z-lib.gd (●) · pinned") {
		t.Fatalf("pinned domain page has no marker:\n%s", view)
	}
	if !strings.Contains(view, "Automatic") {
		t.Fatalf("the automatic row is gone:\n%s", view)
	}
}

// The automatic row releases both halves of a pin: the config-dir line and the
// saved login.
func TestSettingsDomainAutomaticRowReleasesThePin(t *testing.T) {
	clearDomainEnvironment(t)
	path := mustGlobalDotEnvPath(t)
	if _, _, err := persistDotEnvDomain("https://z-lib.gd"); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveSession(config.Session{
		Cookies:      map[string]string{"remix_userid": "1", "remix_userkey": "k"},
		Domain:       "https://z-lib.gd",
		DomainSource: config.DomainSourceUser,
	}); err != nil {
		t.Fatal(err)
	}

	model := domainModel(t)
	model.cursor = domainAutomaticCursor
	next, _, handled := model.updateDomainKeys(tea.KeyPressMsg{Code: tea.KeyEnter})
	if !handled {
		t.Fatal("enter on the automatic row is not handled")
	}
	model = next

	if _, ok := readDotEnvDomain(path); ok {
		t.Error("the automatic action left a ZLIB_DOMAIN line")
	}
	session, err := config.LoadSession()
	if err != nil {
		t.Fatal(err)
	}
	if session.DomainSource != config.DomainSourcePool {
		t.Errorf("session source = %q, want pool", session.DomainSource)
	}
}

// Trusting a mirror says the pool may now pick it, since trusting is what makes
// a mirror a pool member.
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
	if strings.Contains(out.String(), "zlib config network domain") == false {
		t.Errorf("add output = %q, want the pinning hint", out.String())
	}
}

// Removing the current mirror says the pool picks another, rather than telling
// the user to choose one by hand.
func TestMirrorsRemoveSaysThePoolPicksAnother(t *testing.T) {
	isolateMirrors(t, "https://mirror.example", "https://other.example")
	t.Setenv(zlib.EnvDomain, "https://mirror.example")
	var out, status bytes.Buffer
	if err := removeMirrorCommand("mirror.example", false, &out, &status); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(status.String(), "the pool picks another") {
		t.Errorf("status = %q, want the pool notice", status.String())
	}
}
