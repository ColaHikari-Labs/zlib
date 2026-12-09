package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/heartleo/zlib/internal/config"
	"github.com/spf13/cobra"
)

// runAccountsCommand parses the subcommand's flags and runs it directly.
// Going through the root command would bind the shared completion command's
// writer to this buffer, which breaks the completion tests that follow.
func runAccountsCommand(t *testing.T, sub string, args ...string) (string, error) {
	t.Helper()
	cmd := map[string]*cobra.Command{
		"list":   accountsListCmd,
		"add":    accountsAddCmd,
		"remove": accountsRemoveCmd,
		"use":    accountsUseCmd,
	}[sub]
	if cmd == nil {
		t.Fatalf("unknown accounts subcommand %q", sub)
	}
	buf := new(bytes.Buffer)
	cmd.SetOut(buf)
	cmd.SetErr(buf)
	cmd.SetContext(context.Background())
	t.Cleanup(func() {
		cmd.SetOut(nil)
		cmd.SetErr(nil)
		cmd.SetContext(nil)
	})
	if err := cmd.Flags().Parse(args); err != nil {
		return "", err
	}
	positional := cmd.Flags().Args()
	if cmd.Args != nil {
		if err := cmd.Args(cmd, positional); err != nil {
			return "", err
		}
	}
	err := cmd.RunE(cmd, positional)
	return buf.String(), err
}

// saveTwoAccounts stores "work" with a live server and "old" whose server is
// gone, so its quota reads as unknown.
func saveTwoAccounts(t *testing.T) (work, old *quotaFixture) {
	t.Helper()
	isolateConfigHome(t)
	work = newQuotaFixture(t, 12)
	old = newQuotaFixture(t, 3)
	old.server.Close()
	for _, a := range []config.Account{work.account("1", "work"), old.account("2", "old")} {
		if _, err := saveAccount(a); err != nil {
			t.Fatalf("saveAccount(%q): %v", a.Label, err)
		}
	}
	// Signing in makes the new account active; start from "work" here.
	session, err := config.LoadSession()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := session.UseAccount("work"); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveSession(session); err != nil {
		t.Fatal(err)
	}
	return work, old
}

type accountsListJSON struct {
	Accounts []struct {
		Label          string `json:"label"`
		Email          string `json:"email"`
		Active         bool   `json:"active"`
		QuotaKnown     bool   `json:"quota_known"`
		DailyRemaining int    `json:"daily_remaining"`
	} `json:"accounts"`
}

func TestAccountsListReportsQuotaAndTheActiveAccount(t *testing.T) {
	saveTwoAccounts(t)

	out, err := runAccountsCommand(t, "list", "--json")
	if err != nil {
		t.Fatalf("accounts list: %v", err)
	}
	var doc accountsListJSON
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out)
	}
	if len(doc.Accounts) != 2 {
		t.Fatalf("accounts = %d, want 2\n%s", len(doc.Accounts), out)
	}
	first, second := doc.Accounts[0], doc.Accounts[1]
	if first.Label != "work" || !first.Active {
		t.Errorf("first account = %+v, want the active \"work\"", first)
	}
	if !first.QuotaKnown || first.DailyRemaining != 12 {
		t.Errorf("work quota = known %v remaining %d, want 12", first.QuotaKnown, first.DailyRemaining)
	}
	if second.Label != "old" || second.Active {
		t.Errorf("second account = %+v, want an inactive \"old\"", second)
	}
	if second.QuotaKnown {
		t.Errorf("old quota = known %v, want unknown after its server failed", second.QuotaKnown)
	}
	if first.Email != "work@example.test" {
		t.Errorf("email = %q", first.Email)
	}
}

func TestAccountsListMarksTheActiveAccountInTheTable(t *testing.T) {
	saveTwoAccounts(t)

	out, err := runAccountsCommand(t, "list", "--json=false")
	if err != nil {
		t.Fatalf("accounts list: %v", err)
	}
	if !strings.Contains(out, "* work") {
		t.Errorf("table does not mark the active account:\n%s", out)
	}
	if !strings.Contains(out, "quota unknown") {
		t.Errorf("table does not say the quota is unknown:\n%s", out)
	}
}

func TestAccountsListWithoutAccounts(t *testing.T) {
	isolateConfigHome(t)

	out, err := runAccountsCommand(t, "list", "--json")
	if err != nil {
		t.Fatalf("accounts list: %v", err)
	}
	if strings.TrimSpace(out) != `{"accounts":[]}` {
		t.Errorf("output = %q, want an empty account list", out)
	}
}

func TestAccountsUseMakesTheChosenAccountActive(t *testing.T) {
	saveTwoAccounts(t)

	if out, err := runAccountsCommand(t, "use", "old"); err != nil {
		t.Fatalf("accounts use: %v\n%s", err, out)
	}
	session, err := config.LoadSession()
	if err != nil {
		t.Fatal(err)
	}
	if got := session.ActiveAccount().DisplayLabel(); got != "old" {
		t.Errorf("active account = %q, want \"old\"", got)
	}
	out, err := runAccountsCommand(t, "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc accountsListJSON
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	for _, entry := range doc.Accounts {
		if entry.Label == "old" && !entry.Active {
			t.Errorf("\"old\" is not marked active after `accounts use`")
		}
	}
	if _, err := runAccountsCommand(t, "use", "missing"); err == nil {
		t.Error("accounts use on an unknown label succeeded")
	} else if !strings.Contains(err.Error(), "work") || !strings.Contains(err.Error(), "old") {
		t.Errorf("error = %v, want the saved labels listed", err)
	}
}

func TestAccountsRemoveDropsTheLastAccount(t *testing.T) {
	saveTwoAccounts(t)

	if out, err := runAccountsCommand(t, "remove", "work"); err != nil {
		t.Fatalf("remove work: %v\n%s", err, out)
	}
	session, err := config.LoadSession()
	if err != nil {
		t.Fatal(err)
	}
	if got := session.ActiveAccount().DisplayLabel(); got != "old" {
		t.Errorf("active account = %q, want the remaining \"old\"", got)
	}
	if _, err := runAccountsCommand(t, "remove", "old"); err != nil {
		t.Fatalf("remove old: %v", err)
	}
	if _, err := config.LoadSession(); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("session after removing every account: err = %v, want os.ErrNotExist", err)
	}
}

func TestAccountsRemoveRejectsAnUnknownLabel(t *testing.T) {
	saveTwoAccounts(t)

	_, err := runAccountsCommand(t, "remove", "missing")
	if err == nil {
		t.Fatal("remove on an unknown label succeeded")
	}
	if !errors.Is(err, config.ErrUnknownAccount) {
		t.Errorf("error = %v, want ErrUnknownAccount", err)
	}
	session, loadErr := config.LoadSession()
	if loadErr != nil {
		t.Fatal(loadErr)
	}
	if len(session.SavedAccounts()) != 2 {
		t.Errorf("accounts = %d after a failed remove, want 2", len(session.SavedAccounts()))
	}
}
