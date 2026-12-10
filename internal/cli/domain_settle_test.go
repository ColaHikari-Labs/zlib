package cli

import (
	"errors"
	"os"
	"testing"

	"github.com/heartleo/zlib/internal/config"
	"github.com/heartleo/zlib/internal/zlib"
	"github.com/spf13/cobra"
)

// useDomainPool points the next run at a pool of exactly these origins.
func useDomainPool(t *testing.T, origins ...string) {
	t.Helper()
	previous := domainPool
	domainPool = func() []string { return origins }
	t.Cleanup(func() { domainPool = previous })
}

func saveSignedInSession(t *testing.T, session config.Session) {
	t.Helper()
	if err := config.SaveSession(session); err != nil {
		t.Fatal(err)
	}
}

// A command that rotated to a working domain and then failed still remembers
// that domain. Cobra skips the post-run hook when RunE fails, so without the
// settle on Execute's error path the dead saved domain would survive the run.
func TestFailedCommandSettlesTheDomainThatAnswered(t *testing.T) {
	clearDomainEnvironment(t)
	writes := countSessionWrites(t)

	var hits int
	working := countingServer(t, &hits)
	dead := deadServerURL(t)
	useDomainPool(t, dead, working.URL)

	session := config.Session{
		Cookies: map[string]string{"remix_userid": "1", "remix_userkey": "k"},
		Domain:  dead,
		Mode:    string(zlib.ClientModeEAPI),
	}
	saveSignedInSession(t, session)
	t.Cleanup(func() { _ = settleDomainRun() })

	cmd := &cobra.Command{
		Use: "settle-error-probe",
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := loadClient()
			if err != nil {
				return err
			}
			if _, err := c.MostPopularBooks(); err != nil {
				return err
			}
			return errors.New("delivery failed")
		},
	}
	rootCmd.AddCommand(cmd)
	t.Cleanup(func() { rootCmd.RemoveCommand(cmd) })

	previousExit := exitProcess
	code := 0
	exitProcess = func(c int) { code = c }
	t.Cleanup(func() { exitProcess = previousExit })

	rootCmd.SetArgs([]string{"settle-error-probe"})
	t.Cleanup(func() { rootCmd.SetArgs(os.Args[1:]) })
	Execute()

	if code == 0 {
		t.Fatal("Execute exited 0, want the command's failure status")
	}
	if hits != 1 {
		t.Fatalf("working origin hit %d times, want 1", hits)
	}
	stored, err := config.LoadSession()
	if err != nil {
		t.Fatal(err)
	}
	if stored.Domain != working.URL {
		t.Errorf("saved domain = %q, want the origin that answered %q", stored.Domain, working.URL)
	}
	if *writes != 1 {
		t.Errorf("session written %d times, want 1 for the run", *writes)
	}
}

// A run that only failed writes nothing, so a candidate that never answered
// cannot replace the saved domain. The client ends on the last dead candidate;
// the settle must not treat that as the run's domain.
func TestRunThatOnlyFailedLeavesTheSessionAlone(t *testing.T) {
	clearDomainEnvironment(t)
	writes := countSessionWrites(t)

	dead := []string{deadServerURL(t), deadServerURL(t)}
	useDomainPool(t, dead...)
	session := config.Session{
		Cookies: map[string]string{"remix_userid": "1", "remix_userkey": "k"},
		Domain:  dead[0],
		Mode:    string(zlib.ClientModeEAPI),
	}
	saveSignedInSession(t, session)

	c := zlib.NewClient()
	c.SetDomain(dead[0])
	c.SetDomainPool(dead)
	c.SetCookies(session.Cookies)

	beginDomainRun(c, session, runDomain{Domain: dead[0], Remembered: true})
	if _, err := c.MostPopularBooks(); err == nil {
		t.Fatal("MostPopularBooks() error = nil, want every candidate to fail")
	}
	if c.Domain() == session.Domain {
		t.Fatalf("client domain = %q, want it moved to another candidate", c.Domain())
	}
	if c.AnsweredDomain() != "" {
		t.Fatalf("AnsweredDomain() = %q, want empty after only failures", c.AnsweredDomain())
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
		t.Errorf("session.json changed after a run that only failed:\nbefore %s\nafter  %s", before, after)
	}
	if *writes != 0 {
		t.Errorf("session written %d times, want 0 after only failures", *writes)
	}
}

// The shell settles each command as it ends, so a session that rotates keeps
// learning without waiting for an exit that a kill would take away.
func TestShellSettlesItsLastCommand(t *testing.T) {
	clearDomainEnvironment(t)
	writes := countSessionWrites(t)

	var hits int
	working := countingServer(t, &hits)
	dead := deadServerURL(t)
	useDomainPool(t, dead, working.URL)
	session := config.Session{
		Cookies: map[string]string{"remix_userid": "1", "remix_userkey": "k"},
		Domain:  dead,
		Mode:    string(zlib.ClientModeEAPI),
	}
	saveSignedInSession(t, session)
	t.Cleanup(func() { _ = settleDomainRun() })

	c, err := loadClient()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.MostPopularBooks(); err != nil {
		t.Fatalf("MostPopularBooks() error = %v", err)
	}

	m := newShellModel()
	m.dispatch("/most-popular")

	stored, err := config.LoadSession()
	if err != nil {
		t.Fatal(err)
	}
	if stored.Domain != working.URL {
		t.Errorf("saved domain = %q, want the origin that answered %q", stored.Domain, working.URL)
	}
	if *writes != 1 {
		t.Errorf("session written %d times before the shell exited, want 1", *writes)
	}
}
