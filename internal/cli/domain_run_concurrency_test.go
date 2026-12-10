package cli

import (
	"context"
	"sync"
	"testing"

	"github.com/heartleo/zlib/internal/config"
	zlib "github.com/heartleo/zlib/internal/zlib"
)

// TestConcurrentScopesSettleTheirOwnRun runs two requests at once, each with
// its own account client, and requires both remembered domains to land. A
// single shared slot would let the later begin overwrite the earlier run and
// lose one write; the settle lock also keeps the two saves from dropping each
// other. Both failures show up as a missing or stale domain below.
func TestConcurrentScopesSettleTheirOwnRun(t *testing.T) {
	clearDomainEnvironment(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	var hitsA, hitsB int
	serverA := countingServer(t, &hitsA)
	serverB := countingServer(t, &hitsB)
	for round := 0; round < 20; round++ {
		if err := config.SaveSession(config.Session{
			Label:   "a",
			Email:   "a@example.test",
			Cookies: map[string]string{"remix_userid": "1", "remix_userkey": "a"},
			Domain:  "https://old-a.example",
			Mode:    string(zlib.ClientModeEAPI),
			Accounts: []config.Account{{
				Label:   "b",
				Email:   "b@example.test",
				Cookies: map[string]string{"remix_userid": "2", "remix_userkey": "b"},
				Domain:  "https://old-b.example",
				Mode:    string(zlib.ClientModeEAPI),
			}},
		}); err != nil {
			t.Fatal(err)
		}

		// Each client answers a real request on its own origin. Settling saves
		// the origin that answered, not the one the client was set to, so the
		// test has to make the request the run would make.
		a := zlib.NewClient()
		a.SetDomain(serverA.URL)
		a.SetCookies(map[string]string{"remix_userid": "1", "remix_userkey": "a"})
		if _, err := a.MostPopularBooks(); err != nil {
			t.Fatalf("round %d: a.MostPopularBooks() error = %v", round, err)
		}
		b := zlib.NewClient()
		b.SetDomain(serverB.URL)
		b.SetCookies(map[string]string{"remix_userid": "2", "remix_userkey": "b"})
		if _, err := b.MostPopularBooks(); err != nil {
			t.Fatalf("round %d: b.MostPopularBooks() error = %v", round, err)
		}

		ctxA, scopeA := withDomainScope(context.Background())
		trackDomainRun(ctxA, a)
		beginAccountDomainRun(a, config.Account{Label: "a", Email: "a@example.test"})
		ctxB, scopeB := withDomainScope(context.Background())
		trackDomainRun(ctxB, b)
		beginAccountDomainRun(b, config.Account{Label: "b", Email: "b@example.test"})

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := scopeA.settle(); err != nil {
				t.Errorf("settle a: %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			if err := scopeB.settle(); err != nil {
				t.Errorf("settle b: %v", err)
			}
		}()
		wg.Wait()

		stored, err := config.LoadSession()
		if err != nil {
			t.Fatal(err)
		}
		if stored.Domain != serverA.URL {
			t.Fatalf("round %d: active domain = %q, want %q", round, stored.Domain, serverA.URL)
		}
		if len(stored.Accounts) != 1 || stored.Accounts[0].Domain != serverB.URL {
			t.Fatalf("round %d: account b = %+v, want domain %q", round, stored.Accounts, serverB.URL)
		}
	}
}
