package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"text/tabwriter"

	"charm.land/lipgloss/v2"
	"github.com/heartleo/zlib/internal/config"
	"github.com/spf13/cobra"
)

var accountsCmd = &cobra.Command{
	Use:   "accounts",
	Short: "List and switch the saved accounts",
	Long: `List the saved accounts, add another one, remove one, or make one active.

Downloads spread over the saved accounts: the one with the most daily quota left goes first, and a download that hits the daily limit continues with the next account. Other commands use the active account.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return cmd.Help()
	},
}

var accountsListCmd = &cobra.Command{
	Use:   "list",
	Short: "List the saved accounts and their remaining downloads",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runAccountsList(cmd)
	},
}

var accountsAddCmd = &cobra.Command{
	Use:   "add",
	Short: "Sign in to another account and save it",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		opts, err := loginOptionsFromFlags(cmd)
		if err != nil {
			return err
		}
		account, accepted, err := loginAccount(cmd.Context(), opts)
		if err != nil || !accepted {
			return err
		}
		lipgloss.Fprintf(cmd.OutOrStdout(), "%s Saved as %q.\n", colorGreen(symbolSuccess), account.DisplayLabel())
		return nil
	},
}

var accountsRemoveCmd = &cobra.Command{
	Use:   "remove <label>",
	Short: "Forget a saved account",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runAccountsRemove(cmd, args[0])
	},
}

var accountsUseCmd = &cobra.Command{
	Use:   "use <label>",
	Short: "Make a saved account the active one",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return runAccountsUse(cmd, args[0])
	},
}

// accountProbeConcurrency caps how many quota requests `accounts list` keeps in
// flight, so a long pool does not open a connection per account at once.
const accountProbeConcurrency = 4

// accountQuota is what a probe learned about one account. known is false when
// the profile did not report a quota or the request failed; that is different
// from having none left.
type accountQuota struct {
	known     bool
	remaining int
}

type accountEntry struct {
	Label          string `json:"label"`
	Email          string `json:"email,omitempty"`
	Active         bool   `json:"active"`
	QuotaKnown     bool   `json:"quota_known"`
	DailyRemaining int    `json:"daily_remaining"`
}

func runAccountsList(cmd *cobra.Command) error {
	session, err := config.LoadSession()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("could not read %s: %w", config.SessionPath(), err)
	}
	accounts := session.SavedAccounts()
	active := len(accounts) > 0
	quotas := probeAccountQuotas(cmd.Context(), accounts)
	entries := make([]accountEntry, 0, len(accounts))
	for i, a := range accounts {
		entries = append(entries, accountEntry{
			Label:          a.DisplayLabel(),
			Email:          strings.TrimSpace(a.Email),
			Active:         active && i == 0,
			QuotaKnown:     quotas[i].known,
			DailyRemaining: quotas[i].remaining,
		})
	}
	jsonOut, _ := cmd.Flags().GetBool("json")
	if jsonOut {
		return printJSONTo(cmd.OutOrStdout(), struct {
			Accounts []accountEntry `json:"accounts"`
		}{Accounts: entries})
	}

	out := cmd.OutOrStdout()
	if len(entries) == 0 {
		lipgloss.Fprintf(out, "No saved accounts. Run `zlib login` to add one.\n")
		return nil
	}
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "LABEL\tEMAIL\tREMAINING")
	for _, entry := range entries {
		label := entry.Label
		if entry.Active {
			label = "* " + label
		}
		remaining := "quota unknown"
		if entry.QuotaKnown {
			remaining = fmt.Sprintf("%d", entry.DailyRemaining)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", label, entry.Email, remaining)
	}
	if err := w.Flush(); err != nil {
		return err
	}
	lipgloss.Fprintf(out, "\n%s marks the active account. Downloads use whichever account has the most quota left.\n", "*")
	return nil
}

// probeAccountQuotas asks each account for its remaining downloads, in
// parallel. A failure leaves the account unknown rather than exhausted.
func probeAccountQuotas(ctx context.Context, accounts []config.Account) []accountQuota {
	out := make([]accountQuota, len(accounts))
	sem := make(chan struct{}, accountProbeConcurrency)
	var wg sync.WaitGroup
	for i, a := range accounts {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			profile, err := accountClient(a).GetProfileContext(ctx)
			if err != nil || !profile.QuotaKnown {
				return
			}
			out[i] = accountQuota{known: true, remaining: profile.DailyRemaining}
			// The downloader reads this cache, so listing an account also
			// spares it a probe later.
			setCachedQuota(accountKey(a), profile.DailyRemaining)
		}()
	}
	wg.Wait()
	return out
}

func runAccountsUse(cmd *cobra.Command, label string) error {
	session, err := config.LoadSession()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: no saved accounts", errNotLoggedIn)
		}
		return fmt.Errorf("could not read %s: %w", config.SessionPath(), err)
	}
	account, err := session.UseAccount(label)
	if err != nil {
		return fmt.Errorf("%w (saved: %s)", err, strings.Join(sessionLabels(session), ", "))
	}
	if err := config.SaveSession(session); err != nil {
		return err
	}
	lipgloss.Fprintf(cmd.OutOrStdout(), "%s Now using %q.\n", colorGreen(symbolSuccess), account.DisplayLabel())
	return nil
}

func runAccountsRemove(cmd *cobra.Command, label string) error {
	session, err := config.LoadSession()
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: no saved accounts", errNotLoggedIn)
		}
		return fmt.Errorf("could not read %s: %w", config.SessionPath(), err)
	}
	remaining, err := session.RemoveAccount(label)
	if err != nil {
		return fmt.Errorf("%w (saved: %s)", err, strings.Join(sessionLabels(session), ", "))
	}
	if remaining == 0 {
		if _, err := config.RemoveSession(); err != nil {
			return err
		}
		lipgloss.Fprintf(cmd.OutOrStdout(), "%s Removed %q; no accounts are saved.\n", colorGreen(symbolSuccess), label)
		return nil
	}
	if err := config.SaveSession(session); err != nil {
		return err
	}
	lipgloss.Fprintf(cmd.OutOrStdout(), "%s Removed %q; %d accounts remain.\n", colorGreen(symbolSuccess), label, remaining)
	return nil
}

func sessionLabels(session config.Session) []string {
	accounts := session.SavedAccounts()
	labels := make([]string, 0, len(accounts))
	for _, a := range accounts {
		labels = append(labels, a.DisplayLabel())
	}
	if len(labels) == 0 {
		return []string{"none"}
	}
	return labels
}

func init() {
	accountsListCmd.Flags().Bool("json", false, "Print the accounts as JSON")
	accountsAddCmd.Flags().String("email", "", "Account email")
	accountsAddCmd.Flags().String("password", "", "Account password")
	accountsAddCmd.Flags().String("cookies", "", "Import a Netscape cookie file")
	accountsAddCmd.Flags().String("domain", "", "Login domain (falls back to $ZLIB_DOMAIN)")
	accountsAddCmd.Flags().String("label", "", "Name for the account in `zlib accounts list` (defaults to the email)")
	accountsCmd.AddCommand(accountsListCmd, accountsAddCmd, accountsRemoveCmd, accountsUseCmd)
}
