package cli

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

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
		choice := startDomain(session)
		demotions := domainFailures()
		if !jsonOut && isInteractive() {
			model := newDoctorPageModel(domainPool(), proxyURL, choice, demotions, nil)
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

		selection := doctorSelectionFor(choice, results, demotions)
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
// would use: the remembered pool domain, or the first healthy answer. A mark
// makes the run probe past the remembered domain, so doctor does too.
func doctorSelectionFor(choice runDomain, checks []zlib.DomainCheck, demotions map[string]time.Time) doctorSelection {
	chosen := choice.Domain
	mode := choice.modeText()
	probed := ""
	if chosen != "" && zlib.DomainDemoted(demotions, chosen) {
		// SelectDomain does not start on a demoted remembered domain: it probes
		// and takes the first healthy answer, so doctor reports the same thing.
		probed = chosen
		chosen = ""
		mode = "automatic (pool), first healthy answer"
	}
	if chosen == "" {
		chosen = firstUsableDomain(checks, demotions)
	}
	selection := doctorSelection{Reasons: map[string]zlib.DomainReason{}}
	if chosen != "" {
		selection.Reasons[chosen] = zlib.DomainReasonSelected
		if zlib.DomainDemoted(demotions, chosen) {
			// The mark is still on it: it answered the probe, so it is used, but
			// the report keeps saying why it ranks behind unmarked mirrors.
			selection.Reasons[chosen] = zlib.DomainReasonDemoted
		}
	}

	line := "Selection: "
	if chosen == "" {
		line += "none · " + mode
	} else {
		line += domainHostName(chosen) + " · " + mode
	}
	if probed != "" {
		selection.Reasons[probed] = zlib.DomainReasonDemoted
		line += " · " + domainHostName(probed) + ": " + string(zlib.DomainReasonDemoted)
	}
	if choice.Retired != "" {
		// The saved domain is not a candidate any more, so a run never starts
		// there; say so instead of letting a reader assume it is still in play.
		line += " · " + domainHostName(choice.Retired) + ": no longer in the pool"
	}

	for _, check := range checks {
		if check.Domain == chosen || check.Domain == probed {
			continue
		}
		reason := zlib.DomainReasonNotProbed
		switch {
		case zlib.DomainDemoted(demotions, check.Domain):
			// A failed download is why the pool moved past it, and it is the
			// reason a person can act on.
			reason = zlib.DomainReasonDemoted
		case check.Status != "":
			reason = zlib.DomainReasonForCheck(check)
		}
		selection.Reasons[check.Domain] = reason
		// The page lists only usable domains, so an unusable one would vanish
		// without a word; the line explains it on both surfaces instead. A
		// demoted one ranks behind the rest, so the line names that too.
		if !zlib.DomainCheckUsable(check) || zlib.DomainDemoted(demotions, check.Domain) {
			line += " · " + domainHostName(check.Domain) + ": " + string(reason)
		}
	}
	selection.Line = line
	return selection
}

// firstUsableDomain is the answer SelectDomain would take from these probe
// results: the first usable unmarked candidate in pool order, and a demoted one
// only when no unmarked candidate answered.
func firstUsableDomain(checks []zlib.DomainCheck, demotions map[string]time.Time) string {
	demoted := ""
	for _, check := range checks {
		if !zlib.DomainCheckUsable(check) {
			continue
		}
		if zlib.DomainDemoted(demotions, check.Domain) {
			if demoted == "" {
				demoted = check.Domain
			}
			continue
		}
		return check.Domain
	}
	return demoted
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
	current := strings.TrimRight(strings.TrimSpace(session.Domain), "/")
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

// availableDomains is what doctor lists and what --json carries. It asks the
// same question a run asks (DomainCheckUsable) rather than a stricter one, so
// doctor cannot hide a domain the next command will use.
func availableDomains(results []zlib.DomainCheck) []zlib.DomainCheck {
	available := make([]zlib.DomainCheck, 0, len(results))
	for _, result := range results {
		// Healthy by status is not enough: a host can answer 200 with "{}".
		if zlib.DomainCheckUsable(result) {
			available = append(available, result)
		}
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
