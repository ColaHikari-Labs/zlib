package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/heartleo/zlib/internal/config"
	"github.com/heartleo/zlib/internal/zlib"
	"github.com/spf13/cobra"
)

// A download is account-bound: the signed file URL answers the cookies that
// asked for it, and Z-Library charges the daily quota to that account. One
// attempt therefore fetches the record and transfers the file with the same
// account, and switching accounts means starting the pair again. These two
// interfaces keep that invariant at the call sites: a source starts an
// attempt, an attempt is one account bound to one book.
type downloadSource interface {
	Start(ctx context.Context, ref string) (downloadAttempt, error)
}

type downloadAttempt interface {
	Book() zlib.Book
	// Download saves the file to dir.
	Download(ctx context.Context, dir string, progress func(written, total int64)) (zlib.DownloadResult, error)
	// Open streams the file, which is what the OPDS server hands to a reader.
	Open(ctx context.Context) (*zlib.DownloadStream, error)
}

// singleAttempt serves a download from one client. It is the whole behaviour
// when only one account is saved, and what a direct URL (a signed link from
// history) must stay on.
type singleAttempt struct {
	client *zlib.Client
	book   zlib.Book
}

func (a singleAttempt) Book() zlib.Book { return a.book }

func (a singleAttempt) Download(ctx context.Context, dir string, progress func(written, total int64)) (zlib.DownloadResult, error) {
	return a.client.DownloadWithContext(ctx, a.book.DownloadURL, dir, progress)
}

func (a singleAttempt) Open(ctx context.Context) (*zlib.DownloadStream, error) {
	return a.client.OpenDownload(ctx, a.book.DownloadURL)
}

// oneAccount is the source for a single saved account or a pinned --account.
type oneAccount struct {
	client  *zlib.Client
	account config.Account
}

func (s oneAccount) Start(ctx context.Context, ref string) (downloadAttempt, error) {
	book, err := s.client.FetchBookContext(ctx, ref)
	if err != nil {
		return nil, err
	}
	// The client may rotate while the download runs; recording it here is
	// enough because the settle saves the domain that answered by the end.
	beginAccountDomainRun(s.client, s.account)
	return singleAttempt{client: s.client, book: book}, nil
}

// quotaCacheTTL is how long a probed remaining count is trusted. Downloads
// themselves also update it, so it only has to cover accounts nothing has
// touched yet, such as one added from another machine's cookie export.
const quotaCacheTTL = 10 * time.Minute

// The cache is process-wide because the MCP and OPDS servers build a pool per
// request: a per-pool cache would never survive long enough to save a probe.
var (
	quotaClock = time.Now
	quotaCache = struct {
		sync.Mutex
		entries map[string]quotaEntry
	}{entries: make(map[string]quotaEntry)}
)

type quotaEntry struct {
	remaining int
	checked   time.Time
}

func cachedQuota(key string) (int, bool) {
	quotaCache.Lock()
	defer quotaCache.Unlock()
	entry, ok := quotaCache.entries[key]
	if !ok || quotaClock().Sub(entry.checked) > quotaCacheTTL {
		return 0, false
	}
	return entry.remaining, true
}

func setCachedQuota(key string, remaining int) {
	quotaCache.Lock()
	defer quotaCache.Unlock()
	quotaCache.entries[key] = quotaEntry{remaining: remaining, checked: quotaClock()}
}

// accountPool spreads downloads over the saved accounts. It prefers the
// account with the most remaining downloads, takes turns between equals, and
// moves on when an account is out of quota or its session expired.
type accountPool struct {
	accounts []config.Account
	build    func(config.Account) *zlib.Client

	mu     sync.Mutex
	rotate int // where the next pick starts, so ties take turns
}

func newAccountPool(accounts []config.Account) *accountPool {
	return &accountPool{accounts: accounts, build: accountClient}
}

// accountClient builds the client for a saved account. The client is what
// carries the cookies, so nothing else may serve that account's download.
func accountClient(a config.Account) *zlib.Client {
	c := zlib.NewClient()
	c.SetDomain(a.Domain)
	applyDomainPool(c)
	c.SetCookies(a.Cookies)
	return c
}

func accountKey(a config.Account) string { return a.DisplayLabel() }

// Start picks an account and fetches the record with it.
func (p *accountPool) Start(ctx context.Context, ref string) (downloadAttempt, error) {
	var attempt *poolAttempt
	err := p.do(ctx, "", func(ctx context.Context, c *zlib.Client, key string) error {
		book, err := c.FetchBookContext(ctx, ref)
		if err != nil {
			return err
		}
		attempt = &poolAttempt{pool: p, ref: ref, key: key, book: book}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return attempt, nil
}

// poolAttempt downloads one book with the account that fetched it, moving to
// the next saved account when that one cannot serve it.
type poolAttempt struct {
	pool *accountPool
	ref  string
	key  string
	book zlib.Book
}

func (a *poolAttempt) Book() zlib.Book { return a.book }

func (a *poolAttempt) Download(ctx context.Context, dir string, progress func(written, total int64)) (zlib.DownloadResult, error) {
	var result zlib.DownloadResult
	err := a.eachAccount(ctx, func(ctx context.Context, c *zlib.Client, key string, book zlib.Book) error {
		res, err := c.DownloadWithContext(ctx, book.DownloadURL, dir, progress)
		if err != nil {
			return err
		}
		result = res
		a.pool.noteDownloaded(key)
		return nil
	})
	if err != nil {
		return zlib.DownloadResult{}, err
	}
	return result, nil
}

func (a *poolAttempt) Open(ctx context.Context) (*zlib.DownloadStream, error) {
	var stream *zlib.DownloadStream
	err := a.eachAccount(ctx, func(ctx context.Context, c *zlib.Client, key string, book zlib.Book) error {
		opened, err := c.OpenDownload(ctx, book.DownloadURL)
		if err != nil {
			return err
		}
		stream = opened
		a.pool.noteDownloaded(key)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return stream, nil
}

// eachAccount runs fn with the account that fetched the book, asking any other
// account for its own signed URL: the first one's URL only answers its own
// cookies.
func (a *poolAttempt) eachAccount(ctx context.Context, fn func(ctx context.Context, c *zlib.Client, key string, book zlib.Book) error) error {
	return a.pool.do(ctx, a.key, func(ctx context.Context, c *zlib.Client, key string) error {
		book := a.book
		if key != a.key {
			fetched, err := c.FetchBookContext(ctx, a.ref)
			if err != nil {
				return err
			}
			if fetched.DownloadURL == "" {
				return fmt.Errorf("no download URL available for book %s", a.ref)
			}
			book = fetched
		}
		return fn(ctx, c, key, book)
	})
}

// do runs fn with an account, then with the next one while the failure is one
// another account can fix (no quota left, expired session). Everything else,
// including a cancelled context, is returned as it is: a network failure after
// bytes reached the disk must not download the book a second time.
//
// With a single saved account fn runs once, with no probe and no wrapping: the
// domain pool still rotates that account's client, and the domain it ends on is
// remembered against the account.
func (p *accountPool) do(ctx context.Context, first string, fn func(context.Context, *zlib.Client, string) error) error {
	if len(p.accounts) == 0 {
		return errNotLoggedIn
	}
	if len(p.accounts) == 1 {
		a := p.accounts[0]
		c := p.build(a)
		if err := fn(ctx, c, accountKey(a)); err != nil {
			return err
		}
		beginAccountDomainRun(c, a)
		return nil
	}

	tried := make(map[string]bool, len(p.accounts))
	var failures []string
	var firstErr error
	attempt := func(a config.Account) bool {
		key := accountKey(a)
		tried[key] = true
		c := p.build(a)
		err := fn(ctx, c, key)
		if err == nil {
			// The download may have rotated: remember where it ended.
			beginAccountDomainRun(c, a)
			return true
		}
		failures = append(failures, key+": "+strings.TrimPrefix(err.Error(), "zlibrary: "))
		if firstErr == nil {
			firstErr = err
		}
		return false
	}

	if first != "" {
		if a, ok := p.find(first); ok {
			if attempt(a) {
				return nil
			}
			if ctx.Err() != nil || !p.noteFailure(first, firstErr) {
				return firstErr
			}
		}
	}
	for {
		a, ok := p.next(ctx, tried)
		if !ok {
			break
		}
		if attempt(a) {
			return nil
		}
		if ctx.Err() != nil || !p.noteFailure(accountKey(a), firstErr) {
			return firstErr
		}
	}
	if firstErr == nil {
		firstErr = zlib.ErrDailyLimit
	}
	return &accountsExhaustedError{failures: failures, first: firstErr}
}

// noteFailure records what a failed attempt says about the account and reports
// whether another account is worth trying.
func (p *accountPool) noteFailure(key string, err error) bool {
	switch {
	case errors.Is(err, zlib.ErrDailyLimit):
		setCachedQuota(key, 0)
		return true
	case errors.Is(err, zlib.ErrSessionExpired):
		return true
	default:
		return false
	}
}

// noteDownloaded spends one download from a cached remaining count, so the
// next pick in this process does not need a probe to see it shrink.
func (p *accountPool) noteDownloaded(key string) {
	if remaining, ok := cachedQuota(key); ok && remaining > 0 {
		setCachedQuota(key, remaining-1)
	}
}

func (p *accountPool) find(key string) (config.Account, bool) {
	for _, a := range p.accounts {
		if accountKey(a) == key {
			return a, true
		}
	}
	return config.Account{}, false
}

// next returns the best account that has not been tried in this call, probing
// accounts whose quota is unknown before using them.
func (p *accountPool) next(ctx context.Context, tried map[string]bool) (config.Account, bool) {
	order := p.rotation(len(p.accounts))
	var known []int
	var unknown []int
	for _, i := range order {
		a := p.accounts[i]
		if tried[accountKey(a)] {
			continue
		}
		if remaining, ok := cachedQuota(accountKey(a)); ok {
			if remaining > 0 {
				known = append(known, i)
			}
			continue
		}
		unknown = append(unknown, i)
	}
	if len(known) > 0 {
		// known is already in rotation order, so a stable sort keeps equal
		// accounts taking turns.
		sort.SliceStable(known, func(a, b int) bool {
			ra, _ := cachedQuota(accountKey(p.accounts[known[a]]))
			rb, _ := cachedQuota(accountKey(p.accounts[known[b]]))
			return ra > rb
		})
		p.advance(known[0])
		return p.accounts[known[0]], true
	}
	for _, i := range unknown {
		a := p.accounts[i]
		c := p.build(a)
		// A probe is a real request on that account's client, so it rotates
		// like a download. Remember where it ended: otherwise every future pick
		// of this account probes the same dead mirror again.
		trackDomainRun(ctx, c)
		beginAccountDomainRun(c, a)
		profile, err := c.GetProfileContext(ctx)
		_ = settleClientDomain(c)
		switch {
		case err != nil && errors.Is(err, zlib.ErrSessionExpired):
			// A save login from another machine can be revoked; another
			// account may still work.
			continue
		case err != nil:
			if ctx.Err() != nil {
				return config.Account{}, false
			}
			// Probing is an optimisation. A failed probe must not stop a
			// download that may still succeed.
			p.advance(i)
			return a, true
		case !profile.QuotaKnown:
			// The server did not report a quota; the download decides.
			p.advance(i)
			return a, true
		}
		setCachedQuota(accountKey(a), profile.DailyRemaining)
		if profile.DailyRemaining > 0 {
			p.advance(i)
			return a, true
		}
	}
	return config.Account{}, false
}

// rotation lists every index starting at the cursor, wrapping once.
func (p *accountPool) rotation(n int) []int {
	p.mu.Lock()
	start := p.rotate % max(1, n)
	p.mu.Unlock()
	order := make([]int, 0, n)
	for i := range n {
		order = append(order, (start+i)%n)
	}
	return order
}

func (p *accountPool) advance(index int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.rotate = (index + 1) % max(1, len(p.accounts))
}

// labels lists the saved accounts for messages.
func (p *accountPool) labels() []string {
	out := make([]string, 0, len(p.accounts))
	for _, a := range p.accounts {
		out = append(out, a.DisplayLabel())
	}
	return out
}

// loadDownloadSource returns what a download should use: the account pinned
// with --account, the single saved account, or the pool of accounts.
func loadDownloadSource(cmd *cobra.Command) (downloadSource, error) {
	return loadDownloadSourceWith(cmd, nil)
}

func loadDownloadSourceWith(cmd *cobra.Command, build func(config.Account) *zlib.Client) (downloadSource, error) {
	session, err := config.LoadSession()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("could not read %s: %w", config.SessionPath(), err)
	}
	if label := flagString(cmd, "account"); label != "" {
		return pinnedSource(session, label, build)
	}
	return sourceFromSession(session, build)
}

// sourceFromSession builds the source from saved accounts. One account keeps
// the old single-account path, with no probing. build may be nil; servers pass
// one to put their shared transport on every account client.
func sourceFromSession(session config.Session, build func(config.Account) *zlib.Client) (downloadSource, error) {
	accounts := session.SavedAccounts()
	if build == nil {
		build = accountClient
	}
	switch len(accounts) {
	case 0:
		return nil, errNotLoggedIn
	case 1:
		return oneAccount{client: build(accounts[0]), account: accounts[0]}, nil
	default:
		pool := newAccountPool(accounts)
		pool.build = build
		return pool, nil
	}
}

// pinnedSource restricts a download to one saved account, for when a specific
// account's quota must be spent.
func pinnedSource(session config.Session, label string, build func(config.Account) *zlib.Client) (downloadSource, error) {
	if build == nil {
		build = accountClient
	}
	accounts := session.SavedAccounts()
	for _, a := range accounts {
		if strings.EqualFold(a.DisplayLabel(), label) || strings.EqualFold(a.Label, label) {
			return oneAccount{client: build(a), account: a}, nil
		}
	}
	saved := make([]string, 0, len(accounts))
	for _, a := range accounts {
		saved = append(saved, a.DisplayLabel())
	}
	if len(saved) == 0 {
		return nil, fmt.Errorf("%w: %q; no accounts are saved", config.ErrUnknownAccount, label)
	}
	return nil, fmt.Errorf("%w: %q (saved: %s)", config.ErrUnknownAccount, label, strings.Join(saved, ", "))
}

func flagString(cmd *cobra.Command, name string) string {
	if cmd == nil || cmd.Flags().Lookup(name) == nil {
		return ""
	}
	value, _ := cmd.Flags().GetString(name)
	return strings.TrimSpace(value)
}

// accountsExhaustedError reports that every saved account was tried and why
// each one failed. It unwraps to the first failure, so errors.Is still sees a
// quota or expired-session case.
type accountsExhaustedError struct {
	failures []string
	first    error
}

func (e *accountsExhaustedError) Error() string {
	if len(e.failures) == 0 {
		return "no saved account could download this book"
	}
	return "no saved account could download this book: " + strings.Join(e.failures, "; ")
}

func (e *accountsExhaustedError) Unwrap() error { return e.first }
