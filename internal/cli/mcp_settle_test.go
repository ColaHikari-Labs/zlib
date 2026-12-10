package cli

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/heartleo/zlib/internal/config"
	zlib "github.com/heartleo/zlib/internal/zlib"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// TestMCPReadRemembersARotatedDomain drives one MCP read tool call through a
// saved domain that refuses. The read rotates to the second pool member, and
// the wrapper's settle must remember where it ended: otherwise the next tool
// call pays the dead domain again. No-op'ing the settle in addMCPTool turns
// this red while the OPDS counterpart stays green.
func TestMCPReadRemembersARotatedDomain(t *testing.T) {
	clearDomainEnvironment(t)
	t.Setenv("ZLIB_DEMO_FAST", "1")
	t.Setenv(zlib.EnvProxy, "")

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

	// The real session client, so this covers the wiring a tool call uses.
	previousLoad := loadClient
	loadClient = loadSessionClient
	t.Cleanup(func() { loadClient = previousLoad })

	session := connectMCPTestSession(t, mcpServerOptions{}, nil)
	res, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name:      "search_books",
		Arguments: map[string]any{"query": "go"},
	})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if res.IsError {
		t.Fatalf("search_books failed: %+v", res.Content)
	}

	stored, err := config.LoadSession()
	if err != nil {
		t.Fatal(err)
	}
	if stored.Domain != live.URL {
		t.Fatalf("session domain = %q, want the domain that served %q", stored.Domain, live.URL)
	}
}
