package cli

import (
	"errors"
	"os"
	"testing"

	"github.com/heartleo/zlib/internal/config"
)

// Signing in to a second account must not throw the first one away: downloads
// pick between them.
func TestSaveAccountKeepsThePreviousAccount(t *testing.T) {
	isolateConfigHome(t)
	first, err := saveAccount(config.Account{
		Label:   "work",
		Cookies: map[string]string{"remix_userid": "1", "remix_userkey": "FAKE"},
		Domain:  "https://z-lib.gd",
	})
	if err != nil {
		t.Fatalf("saveAccount() error = %v", err)
	}
	if first.Label != "work" {
		t.Errorf("label = %q, want work", first.Label)
	}
	if _, err := saveAccount(config.Account{
		Email:   "home@example.com",
		Cookies: map[string]string{"remix_userid": "2", "remix_userkey": "FAKE"},
		Domain:  "https://z-lib.gd",
	}); err != nil {
		t.Fatalf("saveAccount() second error = %v", err)
	}

	session, err := config.LoadSession()
	if err != nil {
		t.Fatalf("LoadSession() error = %v", err)
	}
	accounts := session.SavedAccounts()
	if len(accounts) != 2 {
		t.Fatalf("saved accounts = %d, want 2", len(accounts))
	}
	if accounts[0].UserID() != "2" {
		t.Errorf("active account = %q, want the newest one", accounts[0].UserID())
	}
	if accounts[1].Label != "work" {
		t.Errorf("inactive account label = %q, want work", accounts[1].Label)
	}
}

// A first sign-in writes the session file into a config directory that does not
// exist yet.
func TestSaveAccountStartsWithoutASessionFile(t *testing.T) {
	isolateConfigHome(t)
	if _, err := saveAccount(config.Account{
		Cookies: map[string]string{"remix_userid": "1"},
		Domain:  "https://z-lib.gd",
	}); err != nil {
		t.Fatalf("saveAccount() error = %v", err)
	}
	if got := len(savedAccounts()); got != 1 {
		t.Errorf("savedAccounts() = %d, want 1", got)
	}
}

// Logout still means "forget this machine", so it drops every account, not just
// the active one.
func TestLogoutClearsEveryAccount(t *testing.T) {
	isolateConfigHome(t)
	for _, id := range []string{"1", "2"} {
		if _, err := saveAccount(config.Account{
			Cookies: map[string]string{"remix_userid": id},
			Domain:  "https://z-lib.gd",
		}); err != nil {
			t.Fatalf("saveAccount(%s) error = %v", id, err)
		}
	}
	removed, err := clearSavedSession()
	if err != nil || !removed {
		t.Fatalf("clearSavedSession() = %v, %v", removed, err)
	}
	if _, err := config.LoadSession(); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("LoadSession() error = %v, want the file gone", err)
	}
}
