package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/heartleo/zlib/internal/config"
)

// failingOrigin answers every request with a retryable server error and counts
// the attempts, so a test can prove the first domain was tried once.
func failingOrigin(t *testing.T, hits *int) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*hits++
		http.Error(w, "upstream unavailable", http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

// answeringOrigin answers a search with one book and counts the hits.
func answeringOrigin(t *testing.T, hits *int) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*hits++
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"success":1,"books":[{"id":1,"title":"Failover Book","hash":"h1","extension":"epub"}],"pagination":{"current":1,"total_pages":1}}`)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

// A command whose remembered domain stops answering finishes on another pool
// member, and the run remembers that member with a single session write.
func TestDomainFailover(t *testing.T) {
	clearDomainEnvironment(t)

	var deadHits, liveHits int
	dead := failingOrigin(t, &deadHits)
	live := answeringOrigin(t, &liveHits)

	if err := config.SaveSession(config.Session{
		Cookies:      map[string]string{"remix_userid": "1", "remix_userkey": "k"},
		Domain:       dead,
		DomainSource: config.DomainSourcePool,
	}); err != nil {
		t.Fatal(err)
	}

	previousPool := domainPool
	domainPool = func() []string { return []string{dead, live} }
	t.Cleanup(func() { domainPool = previousPool })

	writes := 0
	originalSave := saveSessionForDomain
	saveSessionForDomain = func(session config.Session) error {
		writes++
		return originalSave(session)
	}
	t.Cleanup(func() { saveSessionForDomain = originalSave })

	if _, err := executeRootForTest(t, "search", "go", "--json"); err != nil {
		t.Fatalf("search error = %v", err)
	}
	if deadHits != 1 {
		t.Errorf("the dead domain was contacted %d times, want 1", deadHits)
	}
	if liveHits != 1 {
		t.Errorf("the second pool domain answered %d times, want 1", liveHits)
	}
	if writes != 1 {
		t.Errorf("session written %d times, want exactly 1", writes)
	}

	stored, err := config.LoadSession()
	if err != nil {
		t.Fatal(err)
	}
	if stored.Domain != live || stored.DomainSource != config.DomainSourcePool {
		t.Errorf("saved domain = %q/%q, want the answering pool member", stored.Domain, stored.DomainSource)
	}
	if stored.Cookies["remix_userkey"] != "k" {
		t.Error("the session lost the login while the domain changed")
	}
}

// The same run stays put when the remembered domain answers: no second domain,
// no write.
func TestDomainFailoverLeavesAWorkingDomainAlone(t *testing.T) {
	clearDomainEnvironment(t)

	var liveHits int
	live := answeringOrigin(t, &liveHits)

	if err := config.SaveSession(config.Session{
		Cookies:      map[string]string{"remix_userid": "1", "remix_userkey": "k"},
		Domain:       live,
		DomainSource: config.DomainSourcePool,
	}); err != nil {
		t.Fatal(err)
	}
	previousPool := domainPool
	domainPool = func() []string { return []string{live} }
	t.Cleanup(func() { domainPool = previousPool })

	writes := 0
	originalSave := saveSessionForDomain
	saveSessionForDomain = func(session config.Session) error {
		writes++
		return originalSave(session)
	}
	t.Cleanup(func() { saveSessionForDomain = originalSave })

	if _, err := executeRootForTest(t, "search", "go", "--json"); err != nil {
		t.Fatalf("search error = %v", err)
	}
	if liveHits != 1 {
		t.Errorf("the remembered domain was contacted %d times, want 1", liveHits)
	}
	if writes != 0 {
		t.Errorf("session written %d times, want none", writes)
	}
}
