# Design

## Context

Today `~/.config/zlib/session.json` holds one account (`cookies`, `domain`, `mode`), `loadSessionClient` builds a `*zlib.Client` from it, and every download path uses that single client for both `FetchBook` and `DownloadWithContext`. The interactive download page (`downloadModel`) does the fetch in `fetchCmd` and the transfer in a goroutine; the plain path does both in `runPlain`. MCP (`mcp.go`) and OPDS (`opds.go`) have their own fetch+download pairs.

See proposal.md for the motivation and specs/account-pool/spec.md for the required behavior.

## Goals / Non-Goals

**Goals:**
- One stored file keeps working for old and new versions of zlib.
- Account selection and failover live in one place, so the CLI, the TUI page, MCP and OPDS share the same policy.
- No download ever runs with an account that is known to be out of quota.

**Non-Goals:**
- Balancing any request other than a download; search, history and profile stay on the active account.
- Sharing an account between machines or syncing quotas between processes.
- Changing Kindle/WeRead delivery, which runs after a file is saved.

## Decisions

### Store the pool in `session.json`, active account in the top-level fields

`Session` gains `label`, `email` and `accounts []Account`; `accounts` holds only the accounts that are *not* active. The top-level `cookies`/`domain`/`mode` remain the active account, so every existing reader (`shell.go`, `doctor.go`, `mirrors.go`, MCP, tests) keeps working untouched.

- Identity is the `remix_userid` cookie value: it is stable per Z-Library account, while the label and email can differ. Upsert matches on it.
- Label defaults to the profile email, then `remix_userid`, then `account-N`; a collision gets a numeric suffix.
- `LoadSession` tolerates a missing list. A file with an active account and an empty list behaves exactly like today.
- `SaveAccount(session, account)` is the only writer: it upserts into the list, makes the account active, and swaps the previous active account into the list. `UseAccount(label)` and `RemoveAccount(label)` reuse it so no call site hand-copies cookies.

Alternative rejected: a separate `accounts.json`. It would need its own lock, its own atomic write and a two-file consistency rule, and `logout` would have to remember to clear both.

Alternative rejected: a list with an `active` label and no top-level cookies. Cleaner on paper, but it rewrites every reader of `Session.Cookies` and breaks the saved file for older binaries.

### Choose the account with the most remaining quota, round-robin on ties

Remaining quota comes from `GetProfile` (`DownloadLimit.DailyRemaining`). The pool keeps an in-process cache per account: remaining, checked-at, and a 10-minute freshness window. A successful download decrements the cached value; a daily-limit rejection zeroes it. An account with no fresh value is probed before use, worst case once per account per process.

Ordering: known remaining > 0 first, highest first; equal values rotate through a cursor; unknown values are probed lazily as they come up; zero values are skipped. With one account the pool returns it without probing.

Alternatives rejected: strict round-robin (burns a low account before a fresh one), failover-only (no spreading, every pick pays a failed request), weighted by plan tier (no data exposes it).

### Add `zlib.ErrDailyLimit` and classify it in the EAPI envelope

`classifyEAPIError` (or its equivalent) maps a normalized server message containing `daily limit` / `daily download limit` to the new sentinel, next to `ErrSessionExpired`. Rotation tests on `errors.Is`, not on message text.

Alternative rejected: match the message in the CLI. It couples the retry policy to server wording and misses non-English variants.

### One download unit per account: fetch and transfer run against the same client

A `downloadPool` in `internal/cli` exposes:

```go
func (p *accountPool) Do(ctx context.Context, fn func(c *zlib.Client) error) error
```

`Do` walks the eligible accounts in the order above and reruns `fn` with the next account when it returns `ErrDailyLimit` or `ErrSessionExpired`, at most once per account. A successful call decrements the quota cache. `errNoAccount` reports the exhausted pool and carries each account's last error for the message.

Each caller wraps the same unit:

```go
pool.Do(ctx, func(c *zlib.Client) error {
    book, err := c.FetchBookContext(ctx, id)
    // ... emit the fetch result so the page can show the title
    result, err := c.DownloadWithContext(ctx, book.DownloadURL, dir, progress)
})
```

- `runPlain` and MCP/OPDS use the unit directly.
- `downloadModel` replaces its `*zlib.Client` with a small `downloadSource` interface implemented by both the pool and a single client (so tests and the direct-URL flow keep one account). The goroutine runs `Do` and emits the existing `fetchDoneMsg`, `progressMsg` and `downloadDoneMsg`; a second account re-emits `fetchDoneMsg`, which `Update` now accepts while downloading to refresh the title.
- A direct download URL (history item, OPDS stream target) stays pinned to the client that produced it: the URL is signed for that account.

### Account commands

`zlib accounts` adds `list`, `add`, `remove` and `use`. `add` reuses the login flags by extracting login's RunE body into `loginAccount(ctx, opts)`; `login` and cookie import call the same helper so all three entry points upsert identically. `accounts list` probes quotas with a bounded concurrency of 4 and prints `quota unknown` when a probe fails, so one dead session does not fail the list. `--json` prints the array.

`zlib download --account <label>` builds a pool with only that account. `zlib profile` keeps using `loadClient` (active account).

## Risks / Trade-offs

- [Quota probes cost one request per account and may be rate-limited] → cache per process, probe only accounts that can be picked, skip probing with a single account, and stop probing an account after it reports exhaustion.
- [Two accounts can be charged for one book if the transfer started and the server counted it before failing] → rotate only on `ErrDailyLimit`/`ErrSessionExpired`, never on a network error once bytes have been read; the existing temp-file commit keeps a partial file invisible.
- [A pool spreads downloads to accounts the user forgot about, or to a shared account] → `accounts list` shows every account and `accounts remove` deletes one; `--account` pins a download.
- [More cookies in one file raise the cost of a leak] → the file is already written 0600 atomically; documentation says to treat it as a credential file.
- [A stale account in the pool adds one failed request per download] → an expired session is removed from the candidate order after its first failure in the process and reported once.

## Migration Plan

1. Ship the reader first: `Session` accepts a missing `accounts` list, so no file rewrite is needed and a downgrade simply ignores the extra accounts.
2. Existing logins keep their cookies; the first `zlib login` after the change fills the label/email fields.
3. Rollback: an older binary reads the active account from the top-level fields and ignores `accounts`; no data is lost.

## Open Questions

None that change the specs or the approach.
