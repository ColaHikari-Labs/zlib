package cli

import (
	"context"
	"fmt"

	"charm.land/lipgloss/v2"
	"charm.land/lipgloss/v2/table"
	"github.com/heartleo/zlib/internal/config"
	zlib "github.com/heartleo/zlib/internal/zlib"
	"github.com/spf13/cobra"
)

// domainPool is the candidate list `zlib domain` selects from. It is a variable
// so a test can point it at a local server.
var domainPool = zlib.KnownDomains

var domainCmd = &cobra.Command{
	Use:   "domain",
	Short: "Show which domain a request would use",
	Long: `Select a domain the way a request does and report the choice, every candidate
and the reason it won or lost.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		jsonOut, _ := cmd.Flags().GetBool("json")
		selection, selectErr := selectConfiguredDomain(cmd.Context(), domainPool())

		if jsonOut {
			if err := printJSONTo(cmd.OutOrStdout(), domainReportFrom(selection)); err != nil {
				return err
			}
			return selectErr
		}

		out := cmd.OutOrStdout()
		if selection.Domain != "" {
			fmt.Fprintln(out, "Domain "+lipgloss.NewStyle().Bold(true).Render(selection.Domain))
			if selection.Remembered {
				fmt.Fprintln(out, lipgloss.NewStyle().Faint(true).Render("Saved domain, used without probing"))
			}
		}
		rows := make([][]string, 0, len(selection.Candidates))
		for _, candidate := range selection.Candidates {
			rows = append(rows, []string{candidate.Domain, string(candidate.Reason)})
		}
		if len(rows) > 0 {
			t := table.New().
				Border(lipgloss.RoundedBorder()).
				BorderStyle(lipgloss.NewStyle().Foreground(currentTheme.Accent)).
				Headers("Candidate", "Reason").
				Rows(rows...).
				StyleFunc(func(row, col int) lipgloss.Style {
					pad := lipgloss.NewStyle().PaddingLeft(1).PaddingRight(1)
					if row == table.HeaderRow {
						return pad.Bold(true).Foreground(currentTheme.Accent)
					}
					return pad.Foreground(currentTheme.Title)
				})
			lipgloss.Fprintln(out, t)
		}
		return selectErr
	},
}

// selectConfiguredDomain runs the selection the way a command would: the
// remembered domain comes from the environment or the saved session, and the
// pool is whatever the caller passes.
func selectConfiguredDomain(ctx context.Context, pool []string) (zlib.DomainSelection, error) {
	session, _ := config.LoadSession()
	choice := resolveDomain(session)
	if choice.Pinned() && choice.Domain != "" {
		// A pin decides the domain, so probing would only describe mirrors the
		// request will never use.
		return zlib.DomainSelection{Domain: choice.Domain, Remembered: true}, nil
	}
	return zlib.SelectDomain(ctx, zlib.DomainSelectOptions{Pool: pool, Remembered: choice.Domain})
}

// domainCheckReport is one check in the JSON report. DomainCheck's own ZLibEAPI
// field is unexported to JSON, and a report reader needs it: a host that
// answers 200 without being the Z-Library EAPI is exactly what they are looking
// for.
type domainCheckReport struct {
	Domain     string `json:"domain"`
	Status     string `json:"status"`
	HTTPStatus int    `json:"http_status,omitempty"`
	FinalURL   string `json:"final_url,omitempty"`
	Detail     string `json:"detail,omitempty"`
	ZLibEAPI   bool   `json:"zlib_eapi"`
}

// domainReport is the JSON `zlib domain --json` prints.
type domainReport struct {
	Domain     string                 `json:"domain"`
	Remembered bool                   `json:"remembered"`
	Candidates []zlib.DomainCandidate `json:"candidates"`
	Checks     []domainCheckReport    `json:"checks"`
}

func domainReportFrom(selection zlib.DomainSelection) domainReport {
	report := domainReport{
		Domain:     selection.Domain,
		Remembered: selection.Remembered,
		Candidates: selection.Candidates,
		Checks:     make([]domainCheckReport, 0, len(selection.Checks)),
	}
	if report.Candidates == nil {
		report.Candidates = []zlib.DomainCandidate{}
	}
	for _, check := range selection.Checks {
		report.Checks = append(report.Checks, domainCheckReport{
			Domain:     check.Domain,
			Status:     string(check.Status),
			HTTPStatus: check.HTTPStatus,
			FinalURL:   check.FinalURL,
			Detail:     check.Detail,
			ZLibEAPI:   check.ZLibEAPI,
		})
	}
	return report
}

func init() {
	domainCmd.Flags().Bool("json", false, "Print the selection as JSON")
}
