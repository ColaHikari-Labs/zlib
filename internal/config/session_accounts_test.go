package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func testAccount(id, label, email string) Account {
	return Account{
		Label:   label,
		Email:   email,
		Cookies: map[string]string{userIDCookie: id, "remix_userkey": "FAKE-KEY"},
		Domain:  "example.test",
		Mode:    "eapi",
	}
}

// writeRawSession saves a session.json exactly as an earlier version would.
func writeRawSession(t *testing.T, body string) {
	t.Helper()
	dir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "session.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLoadSessionKeepsASingleAccountFileWorking(t *testing.T) {
	useTempHome(t)
	writeRawSession(t, `{"cookies":{"remix_userid":"1","remix_userkey":"FAKE"},"domain":"example.test","mode":"eapi"}`)

	session, err := LoadSession()
	if err != nil {
		t.Fatalf("LoadSession() error = %v", err)
	}
	accounts := session.SavedAccounts()
	if len(accounts) != 1 {
		t.Fatalf("SavedAccounts() = %d accounts, want 1", len(accounts))
	}
	if got := accounts[0].UserID(); got != "1" {
		t.Errorf("active account id = %q, want 1", got)
	}
	if accounts[0].Label != "1" {
		t.Errorf("active account label = %q, want the id as a fallback", accounts[0].Label)
	}
}

func TestLoadSessionDropsAnAccountDuplicatingTheActiveOne(t *testing.T) {
	useTempHome(t)
	writeRawSession(t, `{"cookies":{"remix_userid":"1"},"domain":"example.test","label":"work","accounts":[{"label":"again","cookies":{"remix_userid":"1"}}]}`)

	session, err := LoadSession()
	if err != nil {
		t.Fatalf("LoadSession() error = %v", err)
	}
	if got := len(session.SavedAccounts()); got != 1 {
		t.Errorf("SavedAccounts() = %d accounts, want the duplicate dropped", got)
	}
}

func TestUpsertAccountKeepsEveryAccount(t *testing.T) {
	useTempHome(t)
	session := Session{}
	first, err := session.UpsertAccount(testAccount("1", "", "first@example.com"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := session.UpsertAccount(testAccount("2", "home", "second@example.com"))
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveSession(session); err != nil {
		t.Fatal(err)
	}

	loaded, err := LoadSession()
	if err != nil {
		t.Fatal(err)
	}
	accounts := loaded.SavedAccounts()
	if len(accounts) != 2 {
		t.Fatalf("SavedAccounts() = %d accounts, want 2", len(accounts))
	}
	if got := loaded.ActiveAccount().UserID(); got != "2" {
		t.Errorf("active account = %q, want the account just signed in", got)
	}
	// The label defaults to the profile email when the caller gives none.
	if first.Label != "first@example.com" || second.Label != "home" {
		t.Errorf("labels = %q, %q", first.Label, second.Label)
	}
	if accounts[1].UserID() != "1" {
		t.Errorf("inactive account = %q, want 1", accounts[1].UserID())
	}
}

func TestUpsertAccountReplacesTheSameAccountInPlace(t *testing.T) {
	useTempHome(t)
	session := Session{}
	if _, err := session.UpsertAccount(testAccount("1", "work", "")); err != nil {
		t.Fatal(err)
	}
	if _, err := session.UpsertAccount(testAccount("2", "home", "")); err != nil {
		t.Fatal(err)
	}
	// Signing in to the first account again: same id, fresh cookies, no label.
	fresh := testAccount("1", "", "")
	fresh.Cookies["remix_userkey"] = "FAKE-NEW"
	saved, err := session.UpsertAccount(fresh)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(session.SavedAccounts()); got != 2 {
		t.Fatalf("SavedAccounts() = %d accounts, want no duplicate", got)
	}
	if session.ActiveAccount().Cookies["remix_userkey"] != "FAKE-NEW" {
		t.Error("the fresh cookies did not replace the saved ones")
	}
	if saved.Label != "work" {
		t.Errorf("label = %q, want the saved label kept", saved.Label)
	}
}

func TestUpsertAccountSuffixesACollidingLabel(t *testing.T) {
	session := Session{}
	if _, err := session.UpsertAccount(testAccount("1", "work", "")); err != nil {
		t.Fatal(err)
	}
	saved, err := session.UpsertAccount(testAccount("2", "work", ""))
	if err != nil {
		t.Fatal(err)
	}
	if saved.Label != "work-2" {
		t.Errorf("label = %q, want work-2", saved.Label)
	}
	if got := session.ActiveAccount().Label; got != "work-2" {
		t.Errorf("active label = %q", got)
	}
	if got := len(session.Accounts); got != 1 || session.Accounts[0].Label != "work" {
		t.Errorf("inactive accounts = %+v", session.Accounts)
	}
}

func TestUseAccountMakesASavedAccountActive(t *testing.T) {
	session := Session{}
	if _, err := session.UpsertAccount(testAccount("1", "work", "")); err != nil {
		t.Fatal(err)
	}
	if _, err := session.UpsertAccount(testAccount("2", "home", "")); err != nil {
		t.Fatal(err)
	}

	used, err := session.UseAccount("WORK")
	if err != nil {
		t.Fatal(err)
	}
	if used.UserID() != "1" || session.ActiveAccount().UserID() != "1" {
		t.Errorf("active account = %q, want 1", session.ActiveAccount().UserID())
	}
	if len(session.Accounts) != 1 || session.Accounts[0].UserID() != "2" {
		t.Errorf("inactive accounts = %+v, want 2", session.Accounts)
	}
	if _, err := session.UseAccount("missing"); !errors.Is(err, ErrUnknownAccount) {
		t.Errorf("UseAccount(missing) error = %v, want ErrUnknownAccount", err)
	}
}

func TestRemoveAccountPromotesTheMostRecentlyUsed(t *testing.T) {
	useTempHome(t)
	session := Session{}
	if _, err := session.UpsertAccount(testAccount("1", "work", "")); err != nil {
		t.Fatal(err)
	}
	if _, err := session.UpsertAccount(testAccount("2", "home", "")); err != nil {
		t.Fatal(err)
	}
	if _, err := session.UseAccount("work"); err != nil {
		t.Fatal(err)
	}

	remaining, err := session.RemoveAccount("work")
	if err != nil {
		t.Fatal(err)
	}
	if remaining != 1 {
		t.Errorf("remaining = %d, want 1", remaining)
	}
	if got := session.ActiveAccount().UserID(); got != "2" {
		t.Errorf("active account = %q, want the most recently used one", got)
	}
	if err := SaveSession(session); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadSession()
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.SavedAccounts()) != 1 {
		t.Errorf("saved accounts = %d, want 1", len(loaded.SavedAccounts()))
	}
}

func TestRemoveAccountEmptiesTheLastOne(t *testing.T) {
	session := Session{}
	if _, err := session.UpsertAccount(testAccount("1", "work", "")); err != nil {
		t.Fatal(err)
	}
	remaining, err := session.RemoveAccount("work")
	if err != nil {
		t.Fatal(err)
	}
	if remaining != 0 || session.HasAccounts() {
		t.Errorf("session still holds %d accounts", remaining)
	}
	if len(session.Cookies) != 0 || len(session.Accounts) != 0 {
		t.Errorf("empty session = %+v, want no cookies and no accounts", session)
	}
}
