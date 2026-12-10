package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/heartleo/zlib/internal/config"
)

// bookOrigin serves one EAPI book, its file link and the file itself, so an
// account download runs to completion against a local origin.
func bookOrigin(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/eapi/book/1/h1":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"success":1,"book":{"id":1,"title":"Account Book","hash":"h1","extension":"epub"}}`)
		case "/eapi/book/1/h1/file":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"success":1,"file":{"downloadLink":%q}}`, "http://"+r.Host+"/files/book.epub")
		case "/files/book.epub":
			w.Header().Set("Content-Disposition", `attachment; filename="book.epub"`)
			fmt.Fprint(w, "book body")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL
}

// savedAccountSession saves one account whose domain is the dead origin.
func savedAccountSession(t *testing.T, dead string) config.Session {
	t.Helper()
	session := config.Session{
		Label:   "work",
		Email:   "reader@example.test",
		Cookies: map[string]string{"remix_userid": "1", "remix_userkey": "k"},
		Domain:  dead,
	}
	if err := config.SaveSession(session); err != nil {
		t.Fatal(err)
	}
	return session
}

// countSessionWrites counts the atomic saves a run makes.
func countSessionWrites(t *testing.T) *int {
	t.Helper()
	writes := 0
	original := saveSessionForDomain
	saveSessionForDomain = func(session config.Session) error {
		writes++
		return original(session)
	}
	t.Cleanup(func() { saveSessionForDomain = original })
	return &writes
}

// An account download that rotates remembers the domain that actually served
// it on that account, so the next run starts there.
func TestAccountDownloadRemembersTheDomainThatServed(t *testing.T) {
	clearDomainEnvironment(t)

	var deadHits int
	dead := failingOrigin(t, &deadHits)
	live := bookOrigin(t)

	previousPool := domainPool
	domainPool = func() []string { return []string{dead, live} }
	t.Cleanup(func() { domainPool = previousPool })

	session := savedAccountSession(t, dead)
	writes := countSessionWrites(t)

	source, err := sourceFromSession(session, nil)
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := source.Start(t.Context(), "1:h1")
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if _, err := attempt.Download(t.Context(), t.TempDir(), nil); err != nil {
		t.Fatalf("Download() error = %v", err)
	}
	if err := settleDomainRun(); err != nil {
		t.Fatalf("settleDomainRun() error = %v", err)
	}
	if *writes != 1 {
		t.Errorf("session written %d times, want exactly 1", *writes)
	}

	stored, err := config.LoadSession()
	if err != nil {
		t.Fatal(err)
	}
	active := stored.ActiveAccount()
	if active.Domain != live {
		t.Errorf("account domain = %q, want the origin that served %q", active.Domain, live)
	}
	if stored.Domain != live {
		t.Errorf("session domain = %q, want the active account's %q", stored.Domain, live)
	}
	if stored.Cookies["remix_userkey"] != "k" {
		t.Error("the download lost the account cookies while the domain changed")
	}
}

// A download that stayed on the account's domain leaves session.json untouched.
func TestAccountDownloadAtTheSameDomainWritesNothing(t *testing.T) {
	clearDomainEnvironment(t)

	live := bookOrigin(t)
	previousPool := domainPool
	domainPool = func() []string { return []string{live} }
	t.Cleanup(func() { domainPool = previousPool })

	session := savedAccountSession(t, live)
	before, err := os.ReadFile(config.SessionPath())
	if err != nil {
		t.Fatal(err)
	}
	writes := countSessionWrites(t)

	source, err := sourceFromSession(session, nil)
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := source.Start(t.Context(), "1:h1")
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	if _, err := attempt.Download(t.Context(), t.TempDir(), nil); err != nil {
		t.Fatalf("Download() error = %v", err)
	}
	if err := settleDomainRun(); err != nil {
		t.Fatalf("settleDomainRun() error = %v", err)
	}
	if *writes != 0 {
		t.Errorf("session written %d times, want none", *writes)
	}
	after, err := os.ReadFile(config.SessionPath())
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Errorf("session.json changed without a rotation:\nbefore: %s\nafter: %s", before, after)
	}
}
