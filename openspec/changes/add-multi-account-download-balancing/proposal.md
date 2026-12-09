# Proposal

## Why

Z-Library caps downloads per account per day, and zlib currently keeps exactly one saved session (`~/.config/zlib/session.json`). A user with several accounts has to log in again each time one runs out, which also discards the previous session. Downloads should draw from every configured account, spreading them over the accounts that still have quota.

## What Changes

- Save multiple accounts. `session.json` keeps the active account in its current top-level fields and gains an `accounts` list for the others, so existing files keep working unchanged.
- `zlib login` adds the account to the pool (or refreshes it when it is already there) instead of replacing the saved session. Cookie import does the same.
- New `zlib accounts` command group:
  - `accounts list [--json]` — label, email, remaining daily quota per account, active marker.
  - `accounts add` — same flags as `login` (`--email/--password/--cookies/--domain/--label`).
  - `accounts remove <label>` and `accounts use <label>`.
- Downloads pick an account by remaining quota: highest remaining first, round-robin on ties, unknown quota probed before use. A quota rejection (`Daily download limit reached`) or an expired session rotates to the next account and retries the download once per remaining account.
- `zlib download --account <label>` pins one account for that download. `zlib profile` keeps reporting the active account; `accounts list` reports the pool.
- A new `zlib.ErrDailyLimit` sentinel maps the EAPI quota rejection, so failover does not depend on matching the server's message text.

Out of scope: replacing the packaged binary in the user's Nix setup (handled outside this change), sharing one account across machines, and per-account Kindle/WeRead settings.

## Capabilities

### New Capabilities
- `account-pool`: how multiple signed-in accounts are stored, selected for a download, rotated on quota exhaustion or an expired session, and managed from the CLI.

### Modified Capabilities
<!-- None: the project has no specs yet. -->

## Impact

- `internal/config/session.go` — account list, upsert/remove/activate helpers, migration of the single-account file.
- `internal/config/config.go` — optional `LastLoginEmail` reuse; no format change beyond `session.json`.
- `internal/cli/login.go`, `internal/cli/cookies.go`, `internal/cli/shell.go` (shell login) — save through the pool helper.
- `internal/cli/logout.go` — `logout` keeps removing every saved account; `accounts remove` removes one.
- New `internal/cli/accounts.go` and `internal/cli/accounts_balancer.go` — command group and selection/failover.
- `internal/cli/download.go` — fetch and transfer run against a selected account, with rotation between attempts.
- `internal/cli/profile.go`, `internal/cli/root.go` — pool-aware client loading.
- `internal/zlib/eapi.go`, `internal/zlib/errors.go` — `ErrDailyLimit` classification.
- `docs/configuration.md` (session file layout) and the CLI reference for the new commands.
