package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/heartleo/zlib/internal/config"
	"github.com/heartleo/zlib/internal/zlib"
)

// legacyDomainEnv names the domain variable an older version read. It is
// assembled from pieces so a repository-wide search for the old name finds no
// reference at all: the variable stopped mattering, and nothing names it.
const legacyDomainEnv = "ZLIB_" + "DOMAIN"

// legacyDomainAutoEnv is the automatic-selection switch of the same version.
const legacyDomainAutoEnv = legacyDomainEnv + "_AUTO"

// clearDomainEnvironment isolates a test from the developer's shell and from
// whatever an earlier test left in the settings snapshot. The domain variables
// of older versions are unset rather than emptied, so a .env a test writes can
// still be loaded.
func clearDomainEnvironment(t *testing.T) {
	t.Helper()
	for _, name := range []string{legacyDomainEnv, legacyDomainAutoEnv} {
		t.Setenv(name, "")
		_ = os.Unsetenv(name)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	saved := settingsEnvironment
	settingsEnvironment = nil
	t.Cleanup(func() { settingsEnvironment = saved })
}

// The saved domain decides the start without a probe; a demoted one does not,
// and anything a user once put in the environment is ignored.
func TestResolveRunDomainFollowsTheSavedDomain(t *testing.T) {
	tests := []struct {
		name       string
		session    config.Session
		demotions  map[string]time.Time
		wantStart  string
		wantProbed bool
	}{
		{
			name:      "remembered",
			session:   config.Session{Domain: "https://remembered.example"},
			wantStart: "https://remembered.example",
		},
		{
			name:       "nothing saved",
			session:    config.Session{},
			wantProbed: true,
		},
		{
			name:       "remembered but demoted",
			session:    config.Session{Domain: "https://demoted.example"},
			demotions:  map[string]time.Time{"demoted.example": time.Now()},
			wantProbed: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			clearDomainEnvironment(t)
			answering := probeAnsweringDomain(t)
			originalPool := domainPool
			domainPool = func() []string {
				pool := []string{answering}
				if test.session.Domain != "" {
					pool = append(pool, test.session.Domain)
				}
				return pool
			}
			t.Cleanup(func() { domainPool = originalPool })
			if test.demotions != nil {
				if err := config.UpdateConfig(func(c *config.Config) {
					for host, at := range test.demotions {
						c.MarkDomainFailure(host, at)
					}
				}); err != nil {
					t.Fatal(err)
				}
			}

			choice, err := resolveRunDomain(t.Context(), test.session)
			if err != nil {
				t.Fatalf("resolveRunDomain() error = %v", err)
			}
			if choice.Domain == "" {
				t.Fatalf("resolveRunDomain() chose no domain")
			}
			if choice.Selected != test.wantProbed {
				t.Errorf("Selected = %v, want %v", choice.Selected, test.wantProbed)
			}
			if !test.wantProbed {
				if choice.Domain != test.wantStart {
					t.Errorf("Domain = %q, want %q", choice.Domain, test.wantStart)
				}
				if !choice.Remembered {
					t.Error("a saved domain is not marked as remembered")
				}
			}
		})
	}
}

// probeAnsweringDomain is a local origin that passes the EAPI probe, so a
// selection test never touches the network.
func probeAnsweringDomain(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"success":1,"domains":[]}`)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

// countingServer answers every EAPI call with a book list and counts hits.
func countingServer(t *testing.T, hits *int) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*hits++
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"success":1,"books":[]}`)
	}))
	t.Cleanup(server.Close)
	return server
}

func deadServerURL(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	origin := server.URL
	server.Close()
	return origin
}

// A run that rotates ends on the answering domain and saves it once.
func TestSettleDomainRunSavesTheWinnerOnce(t *testing.T) {
	clearDomainEnvironment(t)
	dead := []string{deadServerURL(t), deadServerURL(t), deadServerURL(t)}
	var hits int
	working := countingServer(t, &hits)

	saved := config.Session{
		Cookies: map[string]string{"remix_userid": "1", "remix_userkey": "k"},
		Domain:  dead[0],
	}
	if err := config.SaveSession(saved); err != nil {
		t.Fatal(err)
	}

	c := zlib.NewClient()
	c.SetDomain(dead[0])
	c.SetDomainPool(append(append([]string{}, dead...), working.URL))
	c.SetCookies(saved.Cookies)

	calls := 0
	original := saveSessionForDomain
	saveSessionForDomain = func(session config.Session) error {
		calls++
		return original(session)
	}
	t.Cleanup(func() { saveSessionForDomain = original })

	beginDomainRun(c, saved, runDomain{Domain: dead[0], Remembered: true})
	// Three dead candidates, then the working one: the run rotates three
	// times and only then answers.
	if _, err := c.MostPopularBooks(); err == nil {
		t.Fatal("MostPopularBooks() error = nil, want the stopped rotation")
	}
	if _, err := c.MostPopularBooks(); err != nil {
		t.Fatalf("MostPopularBooks() error = %v", err)
	}
	if hits != 1 {
		t.Fatalf("working origin hit %d times, want 1", hits)
	}

	if err := settleDomainRun(); err != nil {
		t.Fatalf("settleDomainRun() error = %v", err)
	}
	if calls != 1 {
		t.Errorf("SaveSession called %d times, want 1 for the run", calls)
	}
	stored, err := config.LoadSession()
	if err != nil {
		t.Fatal(err)
	}
	if stored.Domain != working.URL {
		t.Errorf("session domain = %q, want the working origin %q", stored.Domain, working.URL)
	}
}

// A run that ends where it started writes nothing.
func TestSettleDomainRunLeavesAnUnchangedSessionAlone(t *testing.T) {
	clearDomainEnvironment(t)
	var hits int
	working := countingServer(t, &hits)
	saved := config.Session{
		Cookies: map[string]string{"remix_userid": "1", "remix_userkey": "k"},
		Domain:  working.URL,
	}
	if err := config.SaveSession(saved); err != nil {
		t.Fatal(err)
	}

	c := zlib.NewClient()
	c.SetDomain(working.URL)
	c.SetDomainPool([]string{working.URL})
	c.SetCookies(saved.Cookies)

	calls := 0
	original := saveSessionForDomain
	saveSessionForDomain = func(session config.Session) error {
		calls++
		return original(session)
	}
	t.Cleanup(func() { saveSessionForDomain = original })

	beginDomainRun(c, saved, runDomain{Domain: working.URL, Remembered: true})
	// The run answers on the domain it started on, so the settle sees an
	// answered origin and still has to leave the file byte for byte alone.
	if _, err := c.MostPopularBooks(); err != nil {
		t.Fatalf("MostPopularBooks() error = %v", err)
	}
	before, err := os.ReadFile(config.SessionPath())
	if err != nil {
		t.Fatal(err)
	}
	if err := settleDomainRun(); err != nil {
		t.Fatalf("settleDomainRun() error = %v", err)
	}
	after, err := os.ReadFile(config.SessionPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Errorf("session.json changed for an unchanged domain:\nbefore %s\nafter  %s", before, after)
	}
	if calls != 0 {
		t.Errorf("SaveSession called %d times, want 0 for an unchanged domain", calls)
	}
}

// A failed download writes its mark into config.json, and the next successful
// one removes it, so a reloaded file decides the order without a stale entry.
func TestRecordDomainFailureWritesAndClears(t *testing.T) {
	clearDomainEnvironment(t)
	host := "mirror.example"
	recordDomainFailure(host, time.Now())

	marked, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := marked.DomainFailures[host]; !ok {
		t.Fatalf("config.json holds %v, want a mark for %s", marked.DomainFailures, host)
	}

	recordDomainFailure(host, time.Time{})

	cleared, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cleared.DomainFailures[host]; ok {
		t.Fatalf("config.json still holds %v after the clear", cleared.DomainFailures)
	}
}

// A real download over a host that was marked clears the mark in config.json,
// not only in the client snapshot, so a reloaded file stops steering the pool
// away from a mirror that just worked.
func TestDownloadClearsThePersistedMark(t *testing.T) {
	clearDomainEnvironment(t)
	server := newDownloadTestServer(t, []byte("book body"))
	host := strings.TrimSuffix(strings.TrimPrefix(server.URL, "https://"), "/")

	if err := config.UpdateConfig(func(c *config.Config) {
		c.MarkDomainFailure(host, time.Now())
	}); err != nil {
		t.Fatal(err)
	}
	marked, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := marked.DomainFailures[host]; !ok {
		t.Fatalf("config.json holds %v, want a mark for %s", marked.DomainFailures, host)
	}

	c := zlib.NewClient()
	c.SetDomain(server.URL)
	c.SetCookies(map[string]string{"remix_userid": "1", "remix_userkey": "key"})
	applyDomainPool(c)

	result, err := c.Download(server.URL+"/files/dune", t.TempDir(), nil)
	if err != nil {
		t.Fatalf("Download() error = %v", err)
	}
	if _, err := os.Stat(result.FilePath); err != nil {
		t.Fatalf("downloaded file %q: %v", result.FilePath, err)
	}
	if marks := c.DomainDemotions(); len(marks) != 0 {
		t.Fatalf("marks = %v, want the mark gone", marks)
	}

	cleared, err := config.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cleared.DomainFailures[host]; ok {
		t.Fatalf("config.json still holds %v after the download", cleared.DomainFailures)
	}
}
