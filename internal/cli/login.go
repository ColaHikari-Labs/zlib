package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/heartleo/zlib/internal/config"
	"github.com/heartleo/zlib/internal/zlib"
	"github.com/spf13/cobra"
)

var loginCmd = &cobra.Command{
	Use:   "login",
	Short: "Log in with a password or cookie file",
	Long:  `Log in with email and password, or import a Netscape cookie file. The session is saved locally. Signing in to another account adds it to the saved pool; downloads then use whichever account still has daily quota.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		opts, err := loginOptionsFromFlags(cmd)
		if err != nil {
			return err
		}
		_, _, err = loginAccount(cmd.Context(), opts)
		return err
	},
}

// loginOptions is what a sign-in needs. `zlib accounts add` builds the same
// struct, so the two commands cannot drift apart.
type loginOptions struct {
	Email      string
	Password   string
	CookieFile string
	// Label names the account in `zlib accounts list`. Empty means the label
	// follows the email address.
	Label string
	Out   io.Writer
	Err   io.Writer
}

func loginOptionsFromFlags(cmd *cobra.Command) (loginOptions, error) {
	var opts loginOptions
	for name, target := range map[string]*string{
		"email":    &opts.Email,
		"password": &opts.Password,
		"cookies":  &opts.CookieFile,
		"label":    &opts.Label,
	} {
		value, err := cmd.Flags().GetString(name)
		if err != nil {
			return opts, err
		}
		*target = value
	}
	opts.Out, opts.Err = cmd.OutOrStdout(), cmd.ErrOrStderr()
	return opts, nil
}

// loginAccount signs in with a password or an imported cookie file, saves the
// account and makes it active. accepted is false when the user backs out of
// the domain picker or the login form, which is not an error.
func loginAccount(ctx context.Context, opts loginOptions) (config.Account, bool, error) {
	if opts.Out == nil {
		opts.Out = os.Stdout
	}
	if opts.Err == nil {
		opts.Err = os.Stderr
	}
	out, errOut := opts.Out, opts.Err

	// The pool decides the domain: the one the last run ended on, or the first
	// candidate that answers. A login keeps working when the mirror the user
	// used last stops answering.
	domain, err := resolveLoginDomain(ctx)
	if err != nil {
		return config.Account{}, false, err
	}
	mode := string(zlib.ClientModeEAPI)
	if opts.CookieFile != "" {
		if opts.Email != "" || opts.Password != "" {
			return config.Account{}, false, fmt.Errorf("--cookies cannot be combined with --email or --password")
		}
		resolved, err := resolveEAPIDomain(ctx, domain)
		if err != nil {
			return config.Account{}, false, err
		}
		if resolved != domain {
			lipgloss.Fprintf(out, "%s %s redirects to %s; logging in there.\n", colorCyan(symbolInfo), domain, resolved)
			domain = resolved
		}
		account, count, err := importCookieSession(opts.CookieFile, domain, opts.Label, time.Now())
		if err != nil {
			return config.Account{}, false, fmt.Errorf("failed to import cookies: %w", err)
		}
		lipgloss.Fprintf(out, "%s Imported %d cookies.\n", colorGreen(symbolSuccess), count)
		return account, true, nil
	}
	// Decide whether to prompt from the flags, before the remembered email is
	// filled in. Letting the prefill satisfy the check would make
	// `zlib login --password X` log into whatever account was remembered,
	// without ever showing the user which one.
	email := opts.Email
	promptNeeded := email == "" || opts.Password == ""
	if email == "" {
		email = rememberedLoginEmail()
	}

	password := opts.Password
	if promptNeeded {
		fields, accepted, err := runInlineForm(newInlineForm("Log in", "Log in", []formField{
			{label: "Email", value: email, hint: "Your Z-Library email address", validate: requiredField("email")},
			{label: "Password", value: password, secret: true, hint: "Password is not saved", validate: requiredField("password")},
		}))
		if err != nil {
			return config.Account{}, false, err
		}
		if !accepted {
			return config.Account{}, false, nil
		}
		email, password = fields[0].value, fields[1].value
	}

	resolved, err := resolveEAPIDomain(ctx, domain)
	if err != nil {
		return config.Account{}, false, err
	}
	if resolved != domain {
		lipgloss.Fprintf(out, "%s %s redirects to %s; logging in there.\n", colorCyan(symbolInfo), domain, resolved)
		domain = resolved
	}
	c := zlib.NewClient()
	c.SetDomain(domain)
	// The pool may rotate mid-sign-in, so a mirror that starts refusing does
	// not fail a login the next candidate could have answered.
	c.SetDomainPool(domainPool())
	if err := c.LoginEAPI(email, password); err != nil {
		return config.Account{}, false, fmt.Errorf("login failed: %w", err)
	}

	account, err := saveAccount(config.Account{
		Label:   opts.Label,
		Email:   email,
		Cookies: c.Cookies(),
		Domain:  c.Domain(),
		Mode:    mode,
	})
	if err != nil {
		return config.Account{}, false, err
	}
	if err := rememberLoginEmail(email); err != nil {
		lipgloss.Fprintf(errOut, "Could not remember login email: %v\n", err)
	}

	lipgloss.Fprintf(out, "%s Logged in successfully.\n", colorGreen(symbolSuccess))
	return account, true, nil
}

// eapiProbePath is the unauthenticated endpoint resolveEAPIDomain uses to
// decide whether an origin speaks the EAPI at all.
const eapiProbePath = "/eapi/info/domains"

// resolveEAPIDomain checks that domain answers the EAPI and follows a pure
// redirector to the origin that actually serves it.
//
// Adopting the final origin is not cosmetic. net/http turns a 302 POST into a
// GET and drops the body, so posting the login form at a redirector (zliba.ru
// 302s to zlib.bz) arrives at the target as a bare GET and comes back 404 --
// the failure reported in issue #18. Resolving up front is also what keeps the
// saved session domain on a host the allowlist accepts later.
func resolveEAPIDomain(ctx context.Context, domain string) (string, error) {
	check := zlib.ProbeDomainWithOptions(ctx, domain, zlib.DomainProbeOptions{Path: eapiProbePath})
	if check.Status != zlib.DomainStatusHealthy {
		// The pool picked this domain, so the pool has to fix it: point at the
		// diagnosis and name the next step, never at a hand switch.
		return "", fmt.Errorf("%s is not usable for EAPI (%s); run `zlib doctor` to see which pool domains answer", domain, check.Status)
	}

	requested, err := url.Parse(domain)
	if err != nil {
		return domain, nil
	}
	finalURL, err := url.Parse(check.FinalURL)
	if err != nil || finalURL.Host == "" || strings.EqualFold(finalURL.Host, requested.Host) {
		return domain, nil
	}
	// The probe left the requested host, so the adopted origin has to clear the
	// allowlist on its own. resolveLoginDomain only vetted what the user typed.
	resolved, err := parseAllowedDomain(finalURL.Scheme + "://" + finalURL.Host)
	if err != nil {
		return "", fmt.Errorf("%s redirects to %s, which is not an allowed Z-Library domain: %w", domain, finalURL.Host, err)
	}
	return resolved, nil
}

// resolveLoginDomain picks the domain a sign-in uses: the same automatic
// selection a command uses, so a first run needs no domain at all. The saved
// domain wins while it is not demoted, and otherwise the pool is probed.
func resolveLoginDomain(ctx context.Context) (string, error) {
	session, _ := config.LoadSession()
	selection, err := zlib.SelectDomain(ctx, zlib.DomainSelectOptions{
		Pool:       domainPool(),
		Remembered: strings.TrimSpace(session.Domain),
		Demotions:  domainFailures(),
	})
	if err != nil {
		return "", err
	}
	return selection.Domain, nil
}

// rememberedLoginEmail returns the most recently successful login email. It
// is a convenience for the TUI only; passwords are never persisted.
func rememberedLoginEmail() string {
	cfg, err := config.LoadConfig()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(cfg.LastLoginEmail)
}

func rememberLoginEmail(email string) error {
	email = strings.TrimSpace(email)
	if email == "" {
		return nil
	}

	cfg, err := config.LoadConfig()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	cfg.LastLoginEmail = email
	return config.SaveConfig(cfg)
}

func init() {
	loginCmd.Flags().String("email", "", "Account email")
	loginCmd.Flags().String("password", "", "Account password")
	loginCmd.Flags().String("cookies", "", "Import a Netscape cookie file")
	loginCmd.Flags().String("label", "", "Name for the account in `zlib accounts list` (defaults to the email)")
	loginCmd.Flags().Bool("eapi", false, "Use EAPI (now the only mode)")
	loginCmd.Flags().MarkHidden("eapi")
}
