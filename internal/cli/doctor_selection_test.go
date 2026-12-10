package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/heartleo/zlib/internal/config"
	zlib "github.com/heartleo/zlib/internal/zlib"
)

// doctorSelectionFixture is one setup both doctor surfaces read: a
// working-directory .env pins the domain, so the run is pinned to z-lib.gl and
// the page has to name the file and the line holding the pin.
func doctorSelectionFixture(t *testing.T) (domainChoice, []zlib.DomainCheck) {
	t.Helper()
	clearDomainEnvironment(t)
	dir := t.TempDir()
	env := filepath.Join(dir, ".env")
	if err := os.WriteFile(env, []byte("# local\n"+zlib.EnvDomain+"=https://z-lib.gl\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	// A set-but-empty variable would stop godotenv from loading the file, so
	// clear it outright rather than to "".
	if err := os.Unsetenv(zlib.EnvDomain); err != nil {
		t.Fatal(err)
	}
	if err := loadDotEnv(); err != nil {
		t.Fatal(err)
	}

	choice := resolveDomain(config.Session{})
	if choice.Domain != "https://z-lib.gl" || choice.Pin != pinEnvFile || choice.PinPath != env {
		t.Fatalf("fixture did not pin through the working-directory .env: %+v", choice)
	}
	checks := []zlib.DomainCheck{
		{Domain: "https://z-lib.gl", Status: zlib.DomainStatusHealthy, FinalURL: "https://z-lib.gl/eapi", ZLibEAPI: true},
		{Domain: "https://z-lib.sk", Status: zlib.DomainStatusChallenged},
		{Domain: "https://zlib.bz", Status: zlib.DomainStatusDiamWallBlocked, HTTPStatus: 513},
	}
	return choice, checks
}

// Both doctor surfaces carry the same selection line and one reason per
// candidate, and the line names the working-directory .env holding the pin.
func TestDoctorReportsTheSameSelectionOnBothSurfaces(t *testing.T) {
	choice, checks := doctorSelectionFixture(t)
	selection := doctorSelectionFor(choice, checks)

	want := "Selection: z-lib.gl · pinned · pin: " + zlib.EnvDomain + " in " + choice.PinPath + ":2" +
		"; choose Automatic in `zlib config` to release it" +
		" · z-lib.sk: challenge · zlib.bz: anti-bot"
	if selection.Line != want {
		t.Fatalf("selection line = %q, want %q", selection.Line, want)
	}
	reasons := map[string]zlib.DomainReason{
		"https://z-lib.gl": zlib.DomainReasonSelected,
		"https://z-lib.sk": zlib.DomainReasonChallenge,
		"https://zlib.bz":  zlib.DomainReasonAntiBot,
	}
	for domain, reason := range reasons {
		if selection.Reasons[domain] != reason {
			t.Fatalf("reason for %s = %q, want %q", domain, selection.Reasons[domain], reason)
		}
	}

	table := ansi.Strip(doctorTable(selection, checks))
	if !strings.Contains(table, "z-lib.gl") || !strings.Contains(table, "challenge") || !strings.Contains(table, "anti-bot") {
		t.Fatalf("doctor table lost a reason:\n%s", table)
	}

	model := newDoctorPageModel([]string{"https://z-lib.gl", "https://z-lib.sk", "https://zlib.bz"}, "", choice, nil)
	defer model.stop()
	next, _ := model.Update(tea.WindowSizeMsg{Width: 420, Height: 30})
	model = next.(doctorPageModel)
	next, _ = model.Update(doctorResultMsg{sequence: model.sequence, checks: checks})
	model = next.(doctorPageModel)
	page := ansi.Strip(model.View().Content)
	if !strings.Contains(page, selection.Line) {
		t.Fatalf("doctor page lost the selection line %q:\n%s", selection.Line, page)
	}
	if !strings.Contains(page, "reachable, not first") && !strings.Contains(page, "challenge") {
		t.Fatalf("doctor page lost the per-candidate reason:\n%s", page)
	}
	if !strings.Contains(page, choice.PinPath) {
		t.Fatalf("doctor page did not name the pinned file:\n%s", page)
	}
}

// The reasons a report carries are the words the design names, not free text.
func TestDoctorSelectionNamesEveryReason(t *testing.T) {
	choice := domainChoice{Domain: "https://z-lib.gd", Remembered: true, Automatic: true}
	checks := []zlib.DomainCheck{
		{Domain: "https://z-lib.gd", Status: zlib.DomainStatusHealthy, ZLibEAPI: true},
		{Domain: "https://z-lib.gl", Status: zlib.DomainStatusHealthy, ZLibEAPI: true},
		{Domain: "https://zlib.bz", Status: zlib.DomainStatusHTTPError, HTTPStatus: 503},
		{Domain: "https://z-lib.by", Status: zlib.DomainStatusHealthy},
		{Domain: "https://z-lib.fm", Status: zlib.DomainStatusNetworkError},
	}
	selection := doctorSelectionFor(choice, checks)
	if !strings.Contains(selection.Line, "automatic (pool), remembered") {
		t.Fatalf("selection line does not name the mode: %q", selection.Line)
	}
	for domain, want := range map[string]zlib.DomainReason{
		"https://z-lib.gl": zlib.DomainReasonReachable,
		"https://zlib.bz":  "HTTP 503",
		"https://z-lib.by": zlib.DomainReasonNotZLibEAPI,
		"https://z-lib.fm": zlib.DomainReasonUnreachable,
	} {
		if selection.Reasons[domain] != want {
			t.Fatalf("reason for %s = %q, want %q", domain, selection.Reasons[domain], want)
		}
	}
}

// The piped table has to carry the same explanation as the page. It used to
// keep only the usable domains, so a rejected candidate disappeared without a
// reason while the interactive page explained it.
func TestDoctorTableNamesEveryRejectedCandidate(t *testing.T) {
	clearDomainEnvironment(t)
	checks := []zlib.DomainCheck{
		{Domain: "https://z-lib.gd", Status: zlib.DomainStatusHealthy, FinalURL: "https://z-lib.gd/eapi/info/domains", ZLibEAPI: true},
		{Domain: "https://z-lib.sk", Status: zlib.DomainStatusChallenged},
		{Domain: "https://zlib.bz", Status: zlib.DomainStatusDiamWallBlocked, HTTPStatus: 513},
		{Domain: "https://z-lib.fm", Status: zlib.DomainStatusNetworkError},
		{Domain: "https://z-lib.by", Status: zlib.DomainStatusHTTPError, HTTPStatus: 503},
		{Domain: "https://z-lib.gl", Status: zlib.DomainStatusHealthy},
	}

	originalPool, originalProbe := domainPool, probeDomainChecks
	domainPool = func() []string {
		return []string{"https://z-lib.gd", "https://z-lib.sk", "https://zlib.bz", "https://z-lib.fm", "https://z-lib.by", "https://z-lib.gl"}
	}
	probeDomainChecks = func(context.Context, []string, zlib.DomainProbeOptions) []zlib.DomainCheck { return checks }
	t.Cleanup(func() { domainPool, probeDomainChecks = originalPool, originalProbe })

	out, err := executeRootForTest(t, "doctor")
	if err != nil {
		t.Fatalf("doctor error = %v", err)
	}
	table := ansi.Strip(out)
	for host, reason := range map[string]string{
		"z-lib.gd": "selected",
		"z-lib.sk": "challenge",
		"zlib.bz":  "anti-bot",
		"z-lib.fm": "unreachable",
		"z-lib.by": "HTTP 503",
		"z-lib.gl": "not the Z-Library EAPI",
	} {
		if !strings.Contains(table, host) {
			t.Fatalf("the table dropped %s:\n%s", host, table)
		}
		row := ""
		for _, line := range strings.Split(table, "\n") {
			if strings.Contains(line, "\u2502 "+host) {
				row = line
				break
			}
		}
		if !strings.Contains(row, reason) {
			t.Fatalf("row for %s = %q, want the reason %q:\n%s", host, row, reason, table)
		}
	}
}
