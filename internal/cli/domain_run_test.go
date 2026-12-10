package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/heartleo/zlib/internal/config"
	"github.com/heartleo/zlib/internal/zlib"
)

// clearDomainEnvironment isolates a test from the developer's shell and from
// whatever an earlier test left in the settings snapshot.
func clearDomainEnvironment(t *testing.T) {
	t.Helper()
	t.Setenv(zlib.EnvDomain, "")
	t.Setenv(zlib.EnvDomainAuto, "")
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", os.Getenv("HOME"))
	saved := settingsEnvironment
	settingsEnvironment = nil
	t.Cleanup(func() { settingsEnvironment = saved })
}

func TestResolveDomainFollowsThePins(t *testing.T) {
	tests := []struct {
		name        string
		env         string
		auto        string
		dotEnv      string
		session     config.Session
		wantDomain  string
		wantPin     domainPin
		wantAutomat bool
		wantRememb  bool
	}{
		{
			name:        "environment pin",
			env:         "https://z-lib.example",
			session:     config.Session{Domain: "https://other.example", DomainSource: config.DomainSourcePool},
			wantDomain:  "https://z-lib.example",
			wantPin:     pinEnv,
			wantAutomat: false,
		},
		{
			name:        "dotenv pin",
			dotEnv:      "https://workdir.example",
			session:     config.Session{Domain: "https://other.example", DomainSource: config.DomainSourcePool},
			wantDomain:  "https://workdir.example",
			wantPin:     pinEnvFile,
			wantAutomat: false,
		},
		{
			name:        "session pin",
			session:     config.Session{Domain: "https://chosen.example", DomainSource: config.DomainSourceUser},
			wantDomain:  "https://chosen.example",
			wantPin:     pinSession,
			wantAutomat: false,
		},
		{
			name:        "pool session",
			session:     config.Session{Domain: "https://remembered.example", DomainSource: config.DomainSourcePool},
			wantDomain:  "https://remembered.example",
			wantAutomat: true,
			wantRememb:  true,
		},
		{
			name:        "empty session",
			session:     config.Session{},
			wantAutomat: true,
		},
		{
			name:        "automatic turned off",
			auto:        "0",
			session:     config.Session{Domain: "https://remembered.example", DomainSource: config.DomainSourcePool},
			wantDomain:  "https://remembered.example",
			wantAutomat: false,
			wantRememb:  true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			clearDomainEnvironment(t)
			workdir := t.TempDir()
			t.Chdir(workdir)
			if test.dotEnv != "" {
				path := filepath.Join(workdir, ".env")
				if err := os.WriteFile(path, []byte("ZLIB_DOMAIN="+test.dotEnv+"\n"), 0600); err != nil {
					t.Fatal(err)
				}
				// loadDotEnv would have exported it; the pin is the file.
				t.Setenv(zlib.EnvDomain, test.dotEnv)
			}
			if test.env != "" {
				t.Setenv(zlib.EnvDomain, test.env)
			}
			if test.auto != "" {
				t.Setenv(zlib.EnvDomainAuto, test.auto)
			}

			choice := resolveDomain(test.session)
			if choice.Domain != test.wantDomain {
				t.Errorf("Domain = %q, want %q", choice.Domain, test.wantDomain)
			}
			if choice.Pin != test.wantPin {
				t.Errorf("Pin = %q, want %q", choice.Pin, test.wantPin)
			}
			if choice.Automatic != test.wantAutomat {
				t.Errorf("Automatic = %v, want %v", choice.Automatic, test.wantAutomat)
			}
			if choice.Remembered != test.wantRememb {
				t.Errorf("Remembered = %v, want %v", choice.Remembered, test.wantRememb)
			}
			if test.wantPin == pinEnvFile && !strings.HasSuffix(choice.PinPath, ".env") {
				t.Errorf("PinPath = %q, want an .env path", choice.PinPath)
			}
		})
	}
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

func TestSettleDomainRunSavesTheWinnerOnce(t *testing.T) {
	clearDomainEnvironment(t)
	dead := []string{deadServerURL(t), deadServerURL(t), deadServerURL(t)}
	var hits int
	working := countingServer(t, &hits)

	saved := config.Session{
		Cookies:      map[string]string{"remix_userid": "1", "remix_userkey": "k"},
		Domain:       dead[0],
		DomainSource: config.DomainSourcePool,
	}
	if err := config.SaveSession(saved); err != nil {
		t.Fatal(err)
	}

	c := zlib.NewClient()
	c.SetDomain(dead[0])
	c.SetDomainPool(append(append([]string{}, dead...), working.URL))
	c.SetAutomaticDomain(true)
	c.SetCookies(saved.Cookies)

	calls := 0
	original := saveSessionForDomain
	saveSessionForDomain = func(session config.Session) error {
		calls++
		return original(session)
	}
	t.Cleanup(func() { saveSessionForDomain = original })

	choice := domainChoice{Domain: dead[0], Remembered: true, Automatic: true}
	beginDomainRun(c, saved, choice)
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
	if stored.Domain != working.URL || stored.DomainSource != config.DomainSourcePool {
		t.Errorf("session = %q/%q, want the working origin as a pool choice", stored.Domain, stored.DomainSource)
	}
}

func TestSettleDomainRunLeavesAPinAlone(t *testing.T) {
	clearDomainEnvironment(t)
	var hits int
	working := countingServer(t, &hits)
	pinned := config.Session{
		Cookies:      map[string]string{"remix_userid": "1", "remix_userkey": "k"},
		Domain:       "https://pinned.example",
		DomainSource: config.DomainSourceUser,
	}
	if err := config.SaveSession(pinned); err != nil {
		t.Fatal(err)
	}

	c := zlib.NewClient()
	c.SetDomain("https://pinned.example")
	c.SetDomainPool([]string{"https://pinned.example", working.URL})
	c.SetCookies(pinned.Cookies)

	calls := 0
	original := saveSessionForDomain
	saveSessionForDomain = func(session config.Session) error {
		calls++
		return original(session)
	}
	t.Cleanup(func() { saveSessionForDomain = original })

	beginDomainRun(c, pinned, domainChoice{Domain: "https://pinned.example", Pin: pinSession})
	if err := settleDomainRun(); err != nil {
		t.Fatalf("settleDomainRun() error = %v", err)
	}
	if calls != 0 {
		t.Errorf("SaveSession called %d times, want 0 for a pinned session", calls)
	}
}
