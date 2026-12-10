package cli

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/heartleo/zlib/internal/config"
	zlib "github.com/heartleo/zlib/internal/zlib"
)

// Both doctor surfaces carry the same selection line and one reason per
// candidate. The line names the mode and the pool, never a pin: nothing decides
// the domain but the pool.
func TestDoctorReportsTheSameSelectionOnBothSurfaces(t *testing.T) {
	clearDomainEnvironment(t)
	choice := runDomain{Domain: "https://z-lib.gl", Remembered: true}
	checks := []zlib.DomainCheck{
		{Domain: "https://z-lib.gl", Status: zlib.DomainStatusHealthy, FinalURL: "https://z-lib.gl/eapi", ZLibEAPI: true},
		{Domain: "https://z-lib.sk", Status: zlib.DomainStatusChallenged},
		{Domain: "https://zlib.bz", Status: zlib.DomainStatusDiamWallBlocked, HTTPStatus: 513},
	}
	selection := doctorSelectionFor(choice, checks, nil)

	want := "Selection: z-lib.gl · automatic (pool), remembered" +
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

	model := newDoctorPageModel([]string{"https://z-lib.gl", "https://z-lib.sk", "https://zlib.bz"}, "", choice, nil, nil)
	defer model.stop()
	next, _ := model.Update(tea.WindowSizeMsg{Width: 420, Height: 30})
	model = next.(doctorPageModel)
	next, _ = model.Update(doctorResultMsg{sequence: model.sequence, checks: checks})
	model = next.(doctorPageModel)
	page := ansi.Strip(model.View().Content)
	if !strings.Contains(page, selection.Line) {
		t.Fatalf("doctor page lost the selection line %q:\n%s", selection.Line, page)
	}
	if !strings.Contains(page, "challenge") {
		t.Fatalf("doctor page lost the per-candidate reason:\n%s", page)
	}
}

// The reasons a report carries are the words the design names, not free text.
func TestDoctorSelectionNamesEveryReason(t *testing.T) {
	choice := runDomain{Domain: "https://z-lib.gd", Remembered: true}
	checks := []zlib.DomainCheck{
		{Domain: "https://z-lib.gd", Status: zlib.DomainStatusHealthy, ZLibEAPI: true},
		{Domain: "https://z-lib.gl", Status: zlib.DomainStatusHealthy, ZLibEAPI: true},
		{Domain: "https://zlib.bz", Status: zlib.DomainStatusHTTPError, HTTPStatus: 503},
		{Domain: "https://z-lib.by", Status: zlib.DomainStatusHealthy},
		{Domain: "https://z-lib.fm", Status: zlib.DomainStatusNetworkError},
	}
	selection := doctorSelectionFor(choice, checks, nil)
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

// A host whose last download failed is explained with that reason, even though
// its probe answers: the mark is what orders the pool past it.
func TestDoctorSelectionReportsADemotedCandidate(t *testing.T) {
	clearDomainEnvironment(t)
	choice := runDomain{Domain: "https://z-lib.gd", Selected: true}
	checks := []zlib.DomainCheck{
		{Domain: "https://z-lib.gd", Status: zlib.DomainStatusHealthy, ZLibEAPI: true},
		{Domain: "https://z-lib.gl", Status: zlib.DomainStatusHealthy, ZLibEAPI: true},
	}
	demotions := map[string]time.Time{"z-lib.gl": time.Now()}
	selection := doctorSelectionFor(choice, checks, demotions)
	if selection.Reasons["https://z-lib.gl"] != zlib.DomainReasonDemoted {
		t.Fatalf("reason = %q, want %q", selection.Reasons["https://z-lib.gl"], zlib.DomainReasonDemoted)
	}
	if !strings.Contains(selection.Line, "z-lib.gl: "+string(zlib.DomainReasonDemoted)) {
		t.Fatalf("selection line = %q, want the demotion reason", selection.Line)
	}
	table := ansi.Strip(doctorTable(selection, checks))
	if !strings.Contains(table, "demoted after a failed download") {
		t.Fatalf("doctor table lost the demotion reason:\n%s", table)
	}
}

// A run probes past a demoted remembered domain, so doctor must not name it as
// the selection: the line reports the first healthy answer instead and explains
// the mark on the remembered row.
func TestDoctorSelectionSkipsADemotedRememberedDomain(t *testing.T) {
	clearDomainEnvironment(t)
	choice := runDomain{Domain: "https://z-lib.gd", Remembered: true}
	checks := []zlib.DomainCheck{
		{Domain: "https://z-lib.gd", Status: zlib.DomainStatusNetworkError},
		{Domain: "https://z-lib.gl", Status: zlib.DomainStatusHealthy, FinalURL: "https://z-lib.gl/eapi", ZLibEAPI: true},
	}
	demotions := map[string]time.Time{"z-lib.gd": time.Now()}

	selection := doctorSelectionFor(choice, checks, demotions)
	want := "Selection: z-lib.gl · automatic (pool), first healthy answer" +
		" · z-lib.gd: " + string(zlib.DomainReasonDemoted)
	if selection.Line != want {
		t.Fatalf("selection line = %q, want %q", selection.Line, want)
	}
	if selection.Reasons["https://z-lib.gl"] != zlib.DomainReasonSelected {
		t.Fatalf("reason for z-lib.gl = %q, want it selected", selection.Reasons["https://z-lib.gl"])
	}
	if selection.Reasons["https://z-lib.gd"] != zlib.DomainReasonDemoted {
		t.Fatalf("reason for z-lib.gd = %q, want the demotion", selection.Reasons["https://z-lib.gd"])
	}
	if strings.Contains(selection.Line, "remembered") {
		t.Fatalf("selection line still reports the demoted domain as remembered: %q", selection.Line)
	}

	table := ansi.Strip(doctorTable(selection, checks))
	if !strings.Contains(table, "z-lib.gd") || !strings.Contains(table, string(zlib.DomainReasonDemoted)) {
		t.Fatalf("doctor table lost the demotion reason:\n%s", table)
	}

	model := newDoctorPageModel([]string{"https://z-lib.gd", "https://z-lib.gl"}, "", choice, demotions, nil)
	defer model.stop()
	next, _ := model.Update(tea.WindowSizeMsg{Width: 420, Height: 30})
	model = next.(doctorPageModel)
	next, _ = model.Update(doctorResultMsg{sequence: model.sequence, checks: checks})
	model = next.(doctorPageModel)
	page := ansi.Strip(model.View().Content)
	if !strings.Contains(page, selection.Line) {
		t.Fatalf("doctor page lost the selection line %q:\n%s", selection.Line, page)
	}
}

// An unmarked healthy answer outranks a demoted one that also answers, and the
// demoted host keeps both its reason and its mark.
func TestDoctorSelectionKeepsTheMarkOnAnAnsweringHost(t *testing.T) {
	clearDomainEnvironment(t)
	choice := runDomain{Domain: "https://z-lib.gd", Remembered: true}
	checks := []zlib.DomainCheck{
		{Domain: "https://z-lib.gd", Status: zlib.DomainStatusHealthy, FinalURL: "https://z-lib.gd/eapi", ZLibEAPI: true},
		{Domain: "https://z-lib.gl", Status: zlib.DomainStatusHealthy, FinalURL: "https://z-lib.gl/eapi", ZLibEAPI: true},
	}
	demotions := map[string]time.Time{"z-lib.gd": time.Now()}

	selection := doctorSelectionFor(choice, checks, demotions)
	want := "Selection: z-lib.gl · automatic (pool), first healthy answer" +
		" · z-lib.gd: " + string(zlib.DomainReasonDemoted)
	if selection.Line != want {
		t.Fatalf("selection line = %q, want %q", selection.Line, want)
	}
	if selection.Reasons["https://z-lib.gd"] != zlib.DomainReasonDemoted {
		t.Fatalf("reason for the answering demoted host = %q, want the mark kept", selection.Reasons["https://z-lib.gd"])
	}
	table := ansi.Strip(doctorTable(selection, checks))
	if !strings.Contains(table, "z-lib.gd") || !strings.Contains(table, string(zlib.DomainReasonDemoted)) {
		t.Fatalf("doctor table lost the demotion reason:\n%s", table)
	}
}

// A saved domain the pool no longer offers decides nothing, so doctor must not
// name it as remembered: the line says it is out of the pool and reports the
// answer a run would take instead.
func TestDoctorSelectionNamesADomainThePoolDropped(t *testing.T) {
	clearDomainEnvironment(t)
	choice := startDomain(config.Session{Domain: "https://removed.example"})
	if choice.Domain != "" || choice.Retired != "https://removed.example" {
		t.Fatalf("startDomain() = %+v, want the dropped domain retired", choice)
	}
	checks := []zlib.DomainCheck{
		{Domain: "https://z-lib.gl", Status: zlib.DomainStatusHealthy, ZLibEAPI: true},
	}
	selection := doctorSelectionFor(choice, checks, nil)
	want := "Selection: z-lib.gl · automatic (pool) · removed.example: no longer in the pool"
	if selection.Line != want {
		t.Fatalf("selection line = %q, want %q", selection.Line, want)
	}
	table := ansi.Strip(doctorTable(selection, checks))
	if !strings.Contains(table, string(zlib.DomainReasonSelected)) {
		t.Fatalf("doctor table lost the selected answer:\n%s", table)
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
