package cli

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/table"
	"github.com/heartleo/zlib/internal/config"
	zlib "github.com/heartleo/zlib/internal/zlib"
	"github.com/spf13/cobra"
)

var doctorCmd = &cobra.Command{
	Use:   "doctor",
	Short: "Find working Z-Library domains",
	Long:  "Check known domains without logging in or changing the selected domain.",
	RunE: func(cmd *cobra.Command, args []string) error {
		proxyValue, _ := cmd.Flags().GetString("proxy")
		proxyURL, err := validateDoctorProxy(proxyValue)
		if err != nil {
			return err
		}
		jsonOut, _ := cmd.Flags().GetBool("json")
		session, _ := config.LoadSession()
		choice := resolveDomain(session)
		if !jsonOut && isInteractive() {
			model := newDoctorPageModel(domainPool(), proxyURL, choice, nil)
			defer model.stop()
			result, err := tea.NewProgram(model, tea.WithContext(cmd.Context())).Run()
			if final, ok := result.(doctorPageModel); ok {
				final.stop()
			}
			return err
		}
		// Probe once and keep every answer: the table explains each rejected
		// candidate, while --json and the exit status only care about the
		// usable ones.
		results := probeDomainChecks(cmd.Context(), domainPool(), zlib.DomainProbeOptions{ProxyURL: proxyURL, Path: "/eapi/info/domains"})
		available := availableDomains(results)
		if jsonOut {
			if err := printJSONTo(cmd.OutOrStdout(), available); err != nil {
				return err
			}
			return noDomainsError(available)
		}
		if err := noDomainsError(available); err != nil {
			return err
		}

		selection := doctorSelectionFor(choice, results)
		lipgloss.Fprintln(cmd.OutOrStdout(), lipgloss.NewStyle().Foreground(currentTheme.Title).Render(selection.Line))
		lipgloss.Fprintln(cmd.OutOrStdout(), doctorTable(selection, results))
		return nil
	},
}

// doctorSelection is the plain-language answer both doctor surfaces carry: the
// domain a request would use, what decided it, and why every other candidate
// lost. It is computed from the same resolveDomain a run uses, so the wording
// and the behaviour cannot drift apart.
type doctorSelection struct {
	// Line is the one-line answer, the same on the table and on the page.
	Line string
	// Reasons maps each candidate's origin to why it was not chosen.
	Reasons map[string]zlib.DomainReason
}

// doctorSelectionFor builds the selection line and the per-candidate reasons.
// checks are doctor's own probe results, and the chosen domain is the one a run
// would use: a pin or a remembered pool domain, or the first healthy answer.
func doctorSelectionFor(choice domainChoice, checks []zlib.DomainCheck) doctorSelection {
	chosen := choice.Domain
	if chosen == "" {
		for _, check := range checks {
			if domainCheckAvailable(check) {
				chosen = check.Domain
				break
			}
		}
	}
	selection := doctorSelection{Reasons: map[string]zlib.DomainReason{}}
	if chosen != "" {
		selection.Reasons[chosen] = zlib.DomainReasonSelected
	}

	line := "Selection: "
	if chosen == "" {
		line += "none · " + doctorModeText(choice, false)
	} else {
		line += domainHostName(chosen) + " · " + doctorModeText(choice, choice.Domain != "")
	}
	if why := doctorPinText(choice); why != "" {
		line += " · " + why
	}

	for _, check := range checks {
		if check.Domain == chosen {
			continue
		}
		reason := zlib.DomainReasonNotProbed
		if check.Status != "" {
			reason = zlib.DomainReasonForCheck(check)
		}
		selection.Reasons[check.Domain] = reason
		// The page lists only usable domains, so an unusable one would vanish
		// without a word; the line explains it on both surfaces instead.
		if !domainCheckAvailable(check) {
			line += " · " + domainHostName(check.Domain) + ": " + string(reason)
		}
	}
	selection.Line = line
	return selection
}

// doctorModeText names how the domain was decided. remembered is true when the
// choice came from what a previous run saved rather than from a probe.
func doctorModeText(choice domainChoice, remembered bool) string {
	switch {
	case choice.Pinned():
		return "pinned"
	case !choice.Automatic:
		return "fixed for this run (" + zlib.EnvDomainAuto + " is off)"
	case remembered || choice.Remembered:
		return "automatic (pool), remembered"
	default:
		return "automatic (pool), first healthy answer"
	}
}

// doctorPinText names the kind of pin and, for an .env file, its path and line,
// so the release action is one edit away.
func doctorPinText(choice domainChoice) string {
	switch choice.Pin {
	case pinEnv:
		return "pin: " + zlib.EnvDomain + " in the environment; unset it to let the pool choose"
	case pinEnvFile:
		if choice.PinPath == "" {
			return "pin: " + zlib.EnvDomain + " in an .env file; choose Automatic in `zlib config` to release it"
		}
		line := ""
		if number := dotEnvDomainLine(choice.PinPath); number > 0 {
			line = fmt.Sprintf(":%d", number)
		}
		return "pin: " + zlib.EnvDomain + " in " + choice.PinPath + line + "; choose Automatic in `zlib config` to release it"
	case pinSession:
		return "pin: the saved login; choose Automatic in `zlib config` to release it"
	}
	return ""
}

// domainCheckAvailable mirrors doctor's own notion of an available domain.
func domainCheckAvailable(check zlib.DomainCheck) bool {
	return len(availableDomains([]zlib.DomainCheck{check})) == 1
}

// domainHostName is an origin the way a person reads it.
func domainHostName(origin string) string {
	return strings.TrimPrefix(strings.TrimPrefix(strings.TrimSuffix(origin, "/"), "https://"), "http://")
}

// doctorTable renders the plain table. It takes the selection rather than
// recomputing it, so the table and the page model cannot disagree.
func doctorTable(selection doctorSelection, results []zlib.DomainCheck) string {
	rows := make([][]string, 0, len(results))
	for _, result := range results {
		reason := selection.Reasons[result.Domain]
		if reason == "" {
			reason = zlib.DomainReasonForCheck(result)
		}
		rows = append(rows, []string{domainHostName(result.Domain), string(reason)})
	}
	return table.New().
		Border(lipgloss.RoundedBorder()).
		BorderStyle(lipgloss.NewStyle().Foreground(currentTheme.Accent)).
		Headers("Domain", "Why").
		Rows(rows...).
		StyleFunc(func(row, col int) lipgloss.Style {
			pad := lipgloss.NewStyle().PaddingLeft(1).PaddingRight(1)
			if row == table.HeaderRow {
				return pad.Bold(true).Foreground(currentTheme.Accent)
			}
			if row < len(results) && selection.Reasons[results[row].Domain] == zlib.DomainReasonSelected {
				return pad.Bold(true).Foreground(currentTheme.Accent)
			}
			return pad.Foreground(currentTheme.Title)
		}).
		Render()
}

// noDomainsError makes doctor fail when nothing is usable, so a script can
// tell "no domain reachable" from success instead of parsing an empty list.
func noDomainsError(results []zlib.DomainCheck) error {
	if len(results) > 0 {
		return nil
	}
	return fmt.Errorf("%w: none of the known domains answered; check your network, or retry with --proxy URL (or set %s)", zlib.ErrNoDomain, zlib.EnvProxy)
}

func doctorCurrentDomain() string {
	session, _ := config.LoadSession()
	current := resolveClientDomain(os.Getenv(zlib.EnvDomain), session.Domain)
	if normalized, err := zlib.ParseAllowedDomain(current); err == nil {
		return normalized
	}
	return current
}

func checkAvailableDomains(ctx context.Context, candidates []string, proxy string) []zlib.DomainCheck {
	return availableDomains(probeDomainChecks(ctx, candidates, zlib.DomainProbeOptions{ProxyURL: proxy, Path: "/eapi/info/domains"}))
}

// probeDomainChecks is the probe behind the plain doctor output. It is a
// variable so a test can feed a mixed set of results without a network.
var probeDomainChecks = zlib.ProbeDomainsWithOptions

func availableDomains(results []zlib.DomainCheck) []zlib.DomainCheck {
	available := make([]zlib.DomainCheck, 0, len(results))
	for _, result := range results {
		// Healthy by status is not enough: a host can answer 200 with "{}".
		if result.Status != zlib.DomainStatusHealthy || !result.ZLibEAPI {
			continue
		}
		finalURL, err := url.Parse(result.FinalURL)
		if err != nil || finalURL.Host == "" {
			continue
		}
		if _, err := parseAllowedDomain(finalURL.Scheme + "://" + finalURL.Host); err != nil {
			continue
		}
		available = append(available, result)
	}
	return available
}

func validateDoctorProxy(rawURL string) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "", nil
	}
	proxyURL, err := url.ParseRequestURI(rawURL)
	if err != nil || proxyURL.Host == "" {
		return "", fmt.Errorf("invalid proxy URL")
	}
	switch strings.ToLower(proxyURL.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return "", fmt.Errorf("unsupported proxy scheme %q", proxyURL.Scheme)
	}
	if proxyURL.Path != "" && proxyURL.Path != "/" || proxyURL.RawQuery != "" || proxyURL.Fragment != "" {
		return "", fmt.Errorf("proxy URL must not contain a path, query, or fragment")
	}
	return rawURL, nil
}

func init() {
	doctorCmd.Flags().Bool("json", false, "Print available domains as JSON")
	doctorCmd.Flags().String("proxy", "", "Proxy URL for the checks (http, https, socks5, socks5h)")
	doctorCmd.Flags().Bool("eapi", false, "Check the EAPI health endpoint")
	_ = doctorCmd.Flags().MarkHidden("eapi")
}
