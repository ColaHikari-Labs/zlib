package cli

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/heartleo/zlib/internal/config"
	zlib "github.com/heartleo/zlib/internal/zlib"
)

// TestOPDSReadRemembersARotatedDomain drives a catalog read, not a download,
// through a saved domain that refuses. The read rotates to the second pool
// member, and the request's settle must remember where it ended: otherwise the
// next tool call pays the dead domain again. Deleting the scope's settle in
// guard turns this red.
func TestOPDSReadRemembersARotatedDomain(t *testing.T) {
	clearDomainEnvironment(t)
	t.Setenv(zlib.EnvProxy, "")
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	live := newDemoServer()
	t.Cleanup(live.Close)

	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	t.Cleanup(dead.Close)

	if err := config.SaveSession(config.Session{
		Cookies: map[string]string{"remix_userid": "1", "remix_userkey": "demo"},
		Domain:  dead.URL,
		Mode:    string(zlib.ClientModeEAPI),
	}); err != nil {
		t.Fatal(err)
	}

	previousPool := domainPool
	domainPool = func() []string { return []string{dead.URL, live.URL} }
	t.Cleanup(func() { domainPool = previousPool })

	// The real session client, so this covers the wiring a catalog fetch uses.
	previousLoad := loadClient
	loadClient = loadSessionClient
	t.Cleanup(func() { loadClient = previousLoad })

	transport := zlib.NewClient()
	t.Cleanup(transport.CloseIdleConnections)
	server := httptest.NewServer(newOPDSHandler(loopbackConfig(t), slog.New(slog.DiscardHandler), transport))
	t.Cleanup(server.Close)

	getFeed(t, server.URL+"/search?q=go")

	stored, err := config.LoadSession()
	if err != nil {
		t.Fatal(err)
	}
	if stored.Domain != live.URL {
		t.Fatalf("session domain = %q, want the domain that served %q", stored.Domain, live.URL)
	}
}
