package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/heartleo/zlib/internal/config"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// twoAccountPool builds a pool whose first account still claims quota but
// rejects the file, and whose second account can serve it.
func twoAccountPool(t *testing.T, firstRemaining, secondRemaining int) (config.Account, config.Account, downloadSource) {
	t.Helper()
	resetQuotaCache(t)
	first := newQuotaFixture(t, firstRemaining)
	first.exhausted.Store(true)
	second := newQuotaFixture(t, secondRemaining)
	a, b := first.account("1", "first"), second.account("2", "second")
	pool := newAccountPool([]config.Account{a, b})
	setCachedQuota("first", firstRemaining)
	setCachedQuota("second", secondRemaining)
	return a, b, pool
}

func TestFormatCLIErrorNamesEveryAccountItTried(t *testing.T) {
	resetQuotaCache(t)
	first := newQuotaFixture(t, 5)
	first.exhausted.Store(true)
	second := newQuotaFixture(t, 2)
	second.exhausted.Store(true)
	pool := newAccountPool([]config.Account{first.account("1", "first"), second.account("2", "second")})
	setCachedQuota("first", 5)
	setCachedQuota("second", 2)

	attempt, err := pool.Start(context.Background(), "1:abc")
	if err != nil {
		t.Fatal(err)
	}
	_, err = attempt.Download(context.Background(), t.TempDir(), nil)
	if err == nil {
		t.Fatal("download succeeded, want an exhausted pool")
	}
	message := formatCLIError(err)
	for _, want := range []string{"first", "second", "no saved account could download"} {
		if !strings.Contains(message, want) {
			t.Errorf("error for the user does not contain %q:\n%s", want, message)
		}
	}
}

func TestDownloadPageCompletesOnTheNextAccount(t *testing.T) {
	_, _, pool := twoAccountPool(t, 5, 2)

	m := newDownloadModel("1:abc", t.TempDir(), pool)
	next, _ := m.Update(m.fetchCmd()())
	m = next.(downloadModel)
	if m.state != stateDownloading {
		t.Fatalf("state = %v after the fetch", m.state)
	}

	deadline := time.After(10 * time.Second)
	for {
		select {
		case raw := <-m.downloadCh:
			switch msg := raw.(type) {
			case downloadDoneMsg:
				if _, err := os.Stat(msg.path); err != nil {
					t.Fatalf("saved file: %v", err)
				}
				return
			case errMsg:
				t.Fatalf("download failed: %v", msg.err)
			}
		case <-deadline:
			t.Fatal("the page never reported the download")
		}
	}
}

func TestMCPDownloadRotatesToAnotherAccount(t *testing.T) {
	isolateConfigHome(t)
	first, second, _ := twoAccountPool(t, 5, 2)
	for _, a := range []config.Account{first, second} {
		if _, err := saveAccount(a); err != nil {
			t.Fatal(err)
		}
	}

	session := connectMCPTestSession(t, mcpServerOptions{}, nil)
	ctx := context.Background()
	res, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "download_book",
		Arguments: map[string]any{"id": "1:abc", "dir": t.TempDir()},
	})
	if err != nil {
		t.Fatalf("download_book: %v", err)
	}
	if res.IsError {
		t.Fatalf("download_book failed: %+v", res.Content)
	}
	var got downloadResult
	decodeToolJSON(t, res, &got)
	if _, err := os.Stat(got.Path); err != nil {
		t.Fatalf("downloaded file missing: %v", err)
	}
}

func TestOPDSDownloadRotatesToAnotherAccount(t *testing.T) {
	resetQuotaCache(t)
	origin, upstream := opdsFixture(t, loopbackConfig(t))
	session, err := config.LoadSession()
	if err != nil {
		t.Fatal(err)
	}
	demo := session.ActiveAccount()
	exhausted := newQuotaFixture(t, 9)
	exhausted.exhausted.Store(true)
	for _, a := range []config.Account{exhausted.account("9", "exhausted"), demo} {
		if _, err := saveAccount(a); err != nil {
			t.Fatal(err)
		}
	}
	setCachedQuota("exhausted", 9)

	resp, err := http.Get(origin + "/download/27462851/4c0a7d.epub")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET = %d, %v", resp.StatusCode, err)
	}
	if len(body) == 0 {
		t.Error("empty body after the rotation")
	}
	if exhausted.files.Load() != 1 {
		t.Errorf("exhausted account got %d file requests, want 1", exhausted.files.Load())
	}
	if upstream.Load() == 0 {
		t.Error("the second account never served the file")
	}
}

// TestAccountsListJSONIsOneDocument guards the shape scripts parse.
func TestAccountsListJSONIsOneDocument(t *testing.T) {
	saveTwoAccounts(t)
	out, err := runAccountsCommand(t, "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("output is not one JSON document: %v\n%s", err, out)
	}
	if _, ok := doc["accounts"]; !ok {
		t.Errorf("document has no accounts key: %s", out)
	}
}
