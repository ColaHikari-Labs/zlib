package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/heartleo/zlib/internal/config"
	"github.com/heartleo/zlib/internal/zlib"
)

// servedFile is the name the fake file endpoint offers, and the fixture has no
// Content-Disposition, so the client names the download after the URL. The
// fixture and the assertions both read this constant: a hand-written literal
// could drift to another capitalisation, which a case-insensitive filesystem
// hides and a case-sensitive one fails.
const servedFile = "book.epub"

// quotaFixture is one fake Z-Library account: it answers the profile, the book
// and the file request, and it can run out of daily quota.
type quotaFixture struct {
	server    *httptest.Server
	remaining atomic.Int64
	exhausted atomic.Bool
	books     atomic.Int32
	files     atomic.Int32
	mu        sync.Mutex
	cookies   []string
}

func newQuotaFixture(t *testing.T, remaining int) *quotaFixture {
	t.Helper()
	f := &quotaFixture{}
	f.remaining.Store(int64(remaining))
	mux := http.NewServeMux()
	mux.HandleFunc("/eapi/user/profile", func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		limit := 20
		today := limit - int(f.remaining.Load())
		fmt.Fprintf(w, `{"success":1,"user":{"id":1,"email":"user@example.test","downloads_today":%d,"downloads_limit":%d}}`, today, limit)
	})
	mux.HandleFunc("/eapi/book/", func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		if strings.HasSuffix(r.URL.Path, "/file") {
			f.files.Add(1)
			if f.exhausted.Load() {
				fmt.Fprint(w, `{"success":0,"error":"Daily download limit reached"}`)
				return
			}
			fmt.Fprintf(w, `{"success":1,"file":{"downloadLink":%q}}`, "http://"+r.Host+"/"+servedFile)
			return
		}
		f.books.Add(1)
		id, hash := pathSegments(r.URL.Path, "/eapi/book/")
		fmt.Fprintf(w, `{"success":1,"book":{"id":"%s","hash":"%s","title":"Book","extension":"epub"}}`, id, hash)
	})
	mux.HandleFunc("/"+servedFile, func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		fmt.Fprint(w, "EPUB-CONTENT")
	})
	f.server = httptest.NewServer(mux)
	t.Cleanup(f.server.Close)
	return f
}

func (f *quotaFixture) record(r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cookies = append(f.cookies, r.Header.Get("Cookie"))
}

// cookieSeen reports whether this account received a request carrying its
// remix_userid, i.e. whether the download was account-bound.
func (f *quotaFixture) cookieSeen(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, cookie := range f.cookies {
		if strings.Contains(cookie, "remix_userid="+id) {
			return true
		}
	}
	return false
}

func pathSegments(path, prefix string) (string, string) {
	parts := strings.Split(strings.TrimPrefix(path, prefix), "/")
	if len(parts) < 2 {
		return "", ""
	}
	return parts[0], parts[1]
}

func (f *quotaFixture) account(id, label string) config.Account {
	return config.Account{
		Label:   label,
		Email:   label + "@example.test",
		Domain:  f.server.URL,
		Mode:    string(zlib.ClientModeEAPI),
		Cookies: map[string]string{"remix_userid": id, "remix_userkey": "FAKE-" + id},
	}
}

// resetQuotaCache clears the process-wide cache and restores the clock.
func resetQuotaCache(t *testing.T) {
	t.Helper()
	clearQuotaCache()
	t.Cleanup(func() {
		clearQuotaCache()
		quotaClock = time.Now
	})
}

func clearQuotaCache() {
	quotaCache.Lock()
	defer quotaCache.Unlock()
	quotaCache.entries = make(map[string]quotaEntry)
}

func TestPoolPrefersTheAccountWithTheMostQuota(t *testing.T) {
	resetQuotaCache(t)
	rich := newQuotaFixture(t, 7)
	poor := newQuotaFixture(t, 2)
	pool := newAccountPool([]config.Account{poor.account("1", "poor"), rich.account("2", "rich")})
	setCachedQuota("poor", 2)
	setCachedQuota("rich", 7)

	attempt, err := pool.Start(context.Background(), "1:abc")
	if err != nil {
		t.Fatal(err)
	}
	if got := attempt.Book().Name; got != "Book" {
		t.Fatalf("book name = %q", got)
	}
	if rich.books.Load() != 1 || poor.books.Load() != 0 {
		t.Errorf("book requests = rich %d, poor %d; want the account with more quota", rich.books.Load(), poor.books.Load())
	}
	if !rich.cookieSeen("2") {
		t.Error("the record was not fetched with the chosen account's cookies")
	}

	if _, err := attempt.Download(context.Background(), t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	if remaining, _ := cachedQuota("rich"); remaining != 6 {
		t.Errorf("cached remaining = %d after a download, want 6", remaining)
	}
}

func TestPoolTakesTurnsBetweenEqualAccounts(t *testing.T) {
	resetQuotaCache(t)
	first := newQuotaFixture(t, 4)
	second := newQuotaFixture(t, 4)
	pool := newAccountPool([]config.Account{first.account("1", "first"), second.account("2", "second")})
	setCachedQuota("first", 4)
	setCachedQuota("second", 4)

	for i := range 3 {
		if _, err := pool.Start(context.Background(), "1:abc"); err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
	}
	total := first.books.Load() + second.books.Load()
	if total != 3 {
		t.Fatalf("book requests = %d, want 3", total)
	}
	if first.books.Load() == 0 || second.books.Load() == 0 {
		t.Errorf("requests split %d/%d; equal accounts should take turns", first.books.Load(), second.books.Load())
	}
}

func TestPoolSkipsAnAccountWithNoQuotaLeft(t *testing.T) {
	resetQuotaCache(t)
	empty := newQuotaFixture(t, 0)
	full := newQuotaFixture(t, 3)
	pool := newAccountPool([]config.Account{empty.account("1", "empty"), full.account("2", "full")})
	setCachedQuota("empty", 0)
	setCachedQuota("full", 3)

	if _, err := pool.Start(context.Background(), "1:abc"); err != nil {
		t.Fatal(err)
	}
	if empty.books.Load() != 0 {
		t.Error("the exhausted account was asked for the book")
	}
}

func TestPoolProbesAnUnknownQuotaBeforeUse(t *testing.T) {
	resetQuotaCache(t)
	empty := newQuotaFixture(t, 0)
	full := newQuotaFixture(t, 3)
	pool := newAccountPool([]config.Account{empty.account("1", "empty"), full.account("2", "full")})

	if _, err := pool.Start(context.Background(), "1:abc"); err != nil {
		t.Fatal(err)
	}
	if empty.books.Load() != 0 {
		t.Error("the probed-empty account was asked for the book")
	}
	if got, ok := cachedQuota("empty"); !ok || got != 0 {
		t.Errorf("cached remaining = %d (known %v), want the probe result", got, ok)
	}
	if got, ok := cachedQuota("full"); !ok || got != 3 {
		t.Errorf("cached remaining = %d (known %v), want 3", got, ok)
	}
}

func TestPoolRotatesWhenTheAccountRunsOut(t *testing.T) {
	resetQuotaCache(t)
	first := newQuotaFixture(t, 5)
	first.exhausted.Store(true)
	second := newQuotaFixture(t, 2)
	pool := newAccountPool([]config.Account{first.account("1", "first"), second.account("2", "second")})
	setCachedQuota("first", 5)
	setCachedQuota("second", 2)

	attempt, err := pool.Start(context.Background(), "1:abc")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if _, err := attempt.Download(context.Background(), dir, nil); err != nil {
		t.Fatalf("Download() error = %v, want the next account to serve it", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, servedFile))
	if err != nil {
		t.Fatalf("downloaded file: %v", err)
	}
	if string(data) != "EPUB-CONTENT" {
		t.Errorf("file = %q", data)
	}
	if second.files.Load() != 1 {
		t.Errorf("second account served %d files, want 1", second.files.Load())
	}
	if got, _ := cachedQuota("first"); got != 0 {
		t.Errorf("cached remaining for the exhausted account = %d, want 0", got)
	}
}

func TestPoolDoesNotRotateOnANetworkFailure(t *testing.T) {
	resetQuotaCache(t)
	first := newQuotaFixture(t, 5)
	second := newQuotaFixture(t, 5)
	pool := newAccountPool([]config.Account{first.account("1", "first"), second.account("2", "second")})
	setCachedQuota("first", 5)
	setCachedQuota("second", 5)

	err := pool.do(context.Background(), "", func(ctx context.Context, c *zlib.Client, key string) error {
		return fmt.Errorf("%w: connection reset", zlib.ErrDownloadFailed)
	})
	if !errors.Is(err, zlib.ErrDownloadFailed) {
		t.Fatalf("do() error = %v, want the download failure", err)
	}
}

func TestPoolStopsRotatingOnAnUnrelatedError(t *testing.T) {
	resetQuotaCache(t)
	first := newQuotaFixture(t, 5)
	second := newQuotaFixture(t, 5)
	pool := newAccountPool([]config.Account{first.account("1", "first"), second.account("2", "second")})
	setCachedQuota("first", 5)
	setCachedQuota("second", 5)

	calls := 0
	err := pool.do(context.Background(), "", func(ctx context.Context, c *zlib.Client, key string) error {
		calls++
		return zlib.ErrParseFailed
	})
	if calls != 1 {
		t.Errorf("fn ran %d times, want 1: only quota and session failures rotate", calls)
	}
	if !errors.Is(err, zlib.ErrParseFailed) {
		t.Errorf("do() error = %v", err)
	}
}

func TestPoolReportsEveryAccountItTried(t *testing.T) {
	resetQuotaCache(t)
	first := newQuotaFixture(t, 5)
	first.exhausted.Store(true)
	second := newQuotaFixture(t, 5)
	second.exhausted.Store(true)
	pool := newAccountPool([]config.Account{first.account("1", "first"), second.account("2", "second")})
	setCachedQuota("first", 5)
	setCachedQuota("second", 5)

	attempt, err := pool.Start(context.Background(), "1:abc")
	if err != nil {
		t.Fatal(err)
	}
	_, err = attempt.Download(context.Background(), t.TempDir(), nil)
	if err == nil {
		t.Fatal("Download() succeeded with no quota anywhere")
	}
	if !errors.Is(err, zlib.ErrDailyLimit) {
		t.Errorf("error = %v, want it to unwrap to ErrDailyLimit", err)
	}
	for _, want := range []string{"no saved account could download", "first", "second"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want %q", err, want)
		}
	}
}

func TestPoolLeavesASingleAccountUnchanged(t *testing.T) {
	resetQuotaCache(t)
	only := newQuotaFixture(t, 0)
	only.exhausted.Store(true)
	pool := newAccountPool([]config.Account{only.account("1", "only")})

	// No quota is probed and no wrapper is added: the one account fails with
	// the server's own error, as a single-account install always did.
	attempt, err := pool.Start(context.Background(), "1:abc")
	if err != nil {
		t.Fatal(err)
	}
	if only.books.Load() != 1 {
		t.Errorf("book requests = %d, want 1", only.books.Load())
	}
	_, err = attempt.Download(context.Background(), t.TempDir(), nil)
	if !errors.Is(err, zlib.ErrDailyLimit) {
		t.Fatalf("error = %v, want ErrDailyLimit", err)
	}
	var exhausted *accountsExhaustedError
	if errors.As(err, &exhausted) {
		t.Errorf("error = %v; a single account must not be wrapped", err)
	}
	if !strings.Contains(err.Error(), "Daily download limit reached") {
		t.Errorf("error = %q, want the server's wording", err)
	}
}

func TestQuotaCacheExpires(t *testing.T) {
	resetQuotaCache(t)
	now := time.Unix(0, 0)
	quotaClock = func() time.Time { return now }
	setCachedQuota("work", 4)
	if got, ok := cachedQuota("work"); !ok || got != 4 {
		t.Fatalf("fresh cache = %d, %v", got, ok)
	}
	now = now.Add(quotaCacheTTL + time.Second)
	if _, ok := cachedQuota("work"); ok {
		t.Error("a stale entry was trusted")
	}
}

func TestLoadDownloadSourceChoosesPoolOrOneAccount(t *testing.T) {
	isolateConfigHome(t)
	if _, err := loadDownloadSource(nil); !errors.Is(err, errNotLoggedIn) {
		t.Fatalf("with no session error = %v, want errNotLoggedIn", err)
	}

	if err := config.SaveSession(config.Session{
		Cookies: map[string]string{"remix_userid": "1", "remix_userkey": "FAKE"},
		Domain:  "https://z-lib.gd",
		Label:   "work",
	}); err != nil {
		t.Fatal(err)
	}
	source, err := loadDownloadSource(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := source.(oneAccount); !ok {
		t.Errorf("one saved account gave %T, want the single-account source", source)
	}

	session, err := config.LoadSession()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := session.UpsertAccount(config.Account{
		Label:   "home",
		Cookies: map[string]string{"remix_userid": "2", "remix_userkey": "FAKE-2"},
		Domain:  "https://z-lib.gd",
	}); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveSession(session); err != nil {
		t.Fatal(err)
	}
	source, err = loadDownloadSource(nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := source.(*accountPool); !ok {
		t.Errorf("two saved accounts gave %T, want the pool", source)
	}
}

func TestPinnedAccountUsesOnlyThatAccount(t *testing.T) {
	isolateConfigHome(t)
	session := config.Session{}
	if _, err := session.UpsertAccount(config.Account{
		Label:   "work",
		Cookies: map[string]string{"remix_userid": "1", "remix_userkey": "FAKE"},
		Domain:  "https://work.example.test",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := session.UpsertAccount(config.Account{
		Label:   "home",
		Cookies: map[string]string{"remix_userid": "2", "remix_userkey": "FAKE-2"},
		Domain:  "https://home.example.test",
	}); err != nil {
		t.Fatal(err)
	}

	source, err := pinnedSource(session, "work", nil)
	if err != nil {
		t.Fatal(err)
	}
	if account, ok := source.(oneAccount); !ok {
		t.Fatalf("pinned source = %T, want one account", source)
	} else if account.client.Domain() != "https://work.example.test" {
		t.Errorf("pinned domain = %q", account.client.Domain())
	}

	_, err = pinnedSource(session, "missing", nil)
	if !errors.Is(err, config.ErrUnknownAccount) {
		t.Fatalf("unknown label error = %v", err)
	}
	if !strings.Contains(err.Error(), "work") || !strings.Contains(err.Error(), "home") {
		t.Errorf("error = %q, want the saved labels listed", err)
	}
}

func TestPlainDownloadRotatesToAnotherAccount(t *testing.T) {
	resetQuotaCache(t)
	first := newQuotaFixture(t, 5)
	first.exhausted.Store(true)
	second := newQuotaFixture(t, 2)
	pool := newAccountPool([]config.Account{first.account("1", "first"), second.account("2", "second")})
	setCachedQuota("first", 5)
	setCachedQuota("second", 2)

	m := newDownloadModel("1:abc", t.TempDir(), pool)
	m, err := m.runPlain(io.Discard)
	if err != nil {
		t.Fatalf("runPlain() error = %v", err)
	}
	if m.state != stateComplete {
		t.Fatalf("state = %v, want complete", m.state)
	}
	if _, err := os.Stat(m.savedPath); err != nil {
		t.Fatalf("saved file: %v", err)
	}
}

// A logged-in download must rotate and remember failures exactly like the
// session client: the account client is the only client those paths build.
func TestAccountClientRotatesAndRecordsFailures(t *testing.T) {
	isolateConfigHome(t)
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(dead.Close)
	var hits int
	live := countingServer(t, &hits)

	previous := domainPool
	domainPool = func() []string { return []string{dead.URL, live.URL} }
	t.Cleanup(func() { domainPool = previous })

	account := config.Account{
		Domain:  dead.URL,
		Cookies: map[string]string{"remix_userid": "1", "remix_userkey": "key"},
	}
	c := accountClient(account)
	if c.Domain() != dead.URL {
		t.Fatalf("account client domain = %q, want the account's own domain", c.Domain())
	}
	if _, err := c.MostPopularBooksContext(context.Background()); err != nil {
		t.Fatalf("MostPopularBooksContext() error = %v", err)
	}
	if c.Domain() != live.URL {
		t.Fatalf("domain after the request = %q, want the pool's second candidate", c.Domain())
	}
	if hits == 0 {
		t.Fatal("the second candidate never answered, so no rotation happened")
	}

	host := strings.TrimPrefix(live.URL, "https://")
	c.DemoteDomain(host)
	saved, err := config.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig() error = %v", err)
	}
	if _, marked := saved.DomainFailures[host]; !marked {
		t.Fatalf("domain_failures = %v, want %q recorded", saved.DomainFailures, host)
	}
	if _, marked := accountClient(account).DomainDemotions()[host]; !marked {
		t.Fatal("a new account client did not read the recorded mark")
	}
}

// TestQuotaProbeRemembersTheDomainItUsed covers the probe path rather than the
// download path: an account whose saved domain refuses must not leave the
// session pointing at it, or every later pick probes the dead mirror again.
func TestQuotaProbeRemembersTheDomainItUsed(t *testing.T) {
	isolateConfigHome(t)
	resetQuotaCache(t)

	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(dead.Close)
	live := newQuotaFixture(t, 5)

	previous := domainPool
	domainPool = func() []string { return []string{dead.URL, live.server.URL} }
	t.Cleanup(func() { domainPool = previous })

	account := live.account("1", "probe")
	account.Domain = dead.URL
	if err := config.SaveSession(config.Session{
		Label:   account.Label,
		Email:   account.Email,
		Cookies: account.Cookies,
		Domain:  account.Domain,
		Mode:    account.Mode,
	}); err != nil {
		t.Fatal(err)
	}

	ctx, scope := withDomainScope(context.Background())
	t.Cleanup(func() { _ = scope.settle() })
	pool := newAccountPool([]config.Account{account})
	if _, ok := pool.next(ctx, map[string]bool{}); !ok {
		t.Fatal("next() found no account")
	}

	stored, err := config.LoadSession()
	if err != nil {
		t.Fatal(err)
	}
	if stored.Domain != live.server.URL {
		t.Fatalf("session domain = %q, want the domain the probe used %q", stored.Domain, live.server.URL)
	}
}
