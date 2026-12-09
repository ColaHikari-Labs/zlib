# Tasks

## 1. Session file holds a pool of accounts

- [x] 1.1 Add `Account` (label, email, cookies, domain, mode) and `label`/`email`/`accounts` fields to `config.Session`, with the active account still in the top-level `Cookies`/`Domain`/`Mode`; `LoadSession` accepts a file without the new fields. Verify: table test in `internal/config/session_accounts_test.go` loads an old single-account file and a two-account file, and both resolve to the same active account.
- [x] 1.2 Implement `Session.UpsertAccount`, `Session.UseAccount(label)` and `Session.RemoveAccount(label)` with label defaults (`email`, `remix_userid`, `account-N`), collision suffixes, and identity matching on the `remix_userid` cookie; every write goes through the existing atomic `writeFileAtomic`. Verify: unit tests cover a second login, the same account again, a label collision, `use`, and removing the active account.
- [x] 1.3 Document the new `session.json` layout in `docs/configuration.md` next to the existing session row, including that the file now holds every account's cookies and stays private. Verify: the documented example parses as the struct in a test or `go test ./internal/config`.

## 2. Every sign-in path fills the pool

- [x] 2.1 Extract the body of `loginCmd.RunE` into `loginAccount(ctx, opts)` and save through `config.Session.UpsertAccount`; `zlib login` keeps its flags and output. Verify: `go test ./internal/cli -run TestLogin` passes, plus a new test that a second login leaves both accounts in the session.
- [x] 2.2 Route cookie import (`importCookieSession`) and the TUI shell login (`shellLogin`) through the same upsert helper. Verify: `cookies_test.go` and `shell_test.go` login cases pass and assert the saved file holds two accounts after two sign-ins.
- [x] 2.3 `zlib logout` still removes the whole session; `accounts remove` removes one account. Verify: a test removes one of two accounts and reloads the session, and a logout test confirms the file is gone.

## 3. Quota rejection is a typed error

- [x] 3.1 Add `zlib.ErrDailyLimit` to `internal/zlib/errors.go` and map the EAPI daily-limit message to it where the envelope's `error` field is classified, alongside `ErrSessionExpired`. Verify: unit test feeds `{"success":0,"error":"Daily download limit reached"}` and asserts `errors.Is(err, ErrDailyLimit)`.
- [x] 3.2 Make `formatCLIError` word the exhausted case for a user: no account has remaining downloads, naming the accounts tried. Verify: `internal/cli` test asserts the message names each account.

## 4. Account selection and failover

- [x] 4.1 Implement `accountPool` in `internal/cli/accounts_balancer.go`: build from `config.Session`, keep an in-process quota cache (remaining, checked-at, 10-minute window, decrement on success, zero on `ErrDailyLimit`), order known-positive accounts by remaining desc with a rotation cursor for ties, probe unknown ones lazily, and skip one account without probing. Verify: unit tests with a fake `zlib.Client` transport cover highest-first, tie rotation, unknown probing, skipped exhausted accounts, and the single-account no-probe case.
- [x] 4.2 Add `accountPool.Do(ctx, fn)` that reruns `fn` with the next account on `ErrDailyLimit`/`ErrSessionExpired`, at most once per account, and returns `errNoAccount` with each account's last error when none can serve. Verify: tests for success, one rotation, expired session, all exhausted, and no retry on a network error after the transfer started.
- [x] 4.3 Add `zlib download --account <label>` and an `errUnknownAccount` message naming saved labels. Verify: test asserts a pinned download only contacts that account, and an unknown label fails before any request.

## 5. Downloads use the pool

- [x] 5.1 Replace `downloadModel.client` with a `downloadSource` interface implemented by `*zlib.Client` and by `accountPool`; run fetch+transfer through one `Do` callback, re-emitting `fetchDoneMsg` on rotation. Verify: `go test ./internal/cli -run TestDownload` and `download_state_test.go` pass; add a TUI test where the first account reports `ErrDailyLimit` and the page completes with the second.
- [x] 5.2 Use the pool in the plain path (`runPlain`), keeping direct URLs pinned to the client that produced them and `--json` output unchanged. Verify: `download_test.go` passes and a new test asserts the JSON result after a rotation.
- [x] 5.3 Use the pool in the MCP `download_book` tool and the OPDS download handler. Verify: `mcp_test.go` and `opds_test.go` download cases pass; add one rotation case per entry point.
- [x] 5.4 Interactive shell download pages (`newDownloadModel` callers in `shell.go`) get the pool instead of a single client. Verify: `shell_test.go` download cases pass, including the existing download/return navigation.

## 6. Account management commands

- [x] 6.1 Add the `zlib accounts` group with `list`, `add`, `remove` and `use`; `list` prints label, email, remaining quota and the active marker, probes quotas with bounded concurrency (4), prints `quota unknown` on a failed probe, and supports `--json`. Verify: command tests cover text and JSON output, probe failure, and the empty pool.
- [x] 6.2 Register `accounts` on the root command and add it to the shell command list and docs command reference. Verify: `root_test.go` and `docs/commands.md`-style listing test (or the help snapshot) include the new group.
- [x] 6.3 `zlib profile` keeps reporting the active account; `accounts list` is the pool view. Verify: profile tests still pass and a two-account test shows different output for the two commands.

## 7. Integration checks

- [x] 7.1 Run `go test ./...` and `go vet ./...`. Verify: both pass.
- [x] 7.2 Run `scripts/check.sh` (format, lint, docs privacy, gitleaks). Verify: it exits zero.
- [ ] 7.3 Manually verify against two fixture accounts: first download uses the higher remaining quota, the second download (with a forced daily-limit answer) rotates, `accounts list --json` shows both, and `accounts use` changes only the non-download active account.

## Workflow follow-up

- Review the artifacts with the user before applying.
- Commit and push the implemented change.
- Replace the packaged binary in the user's Nix setup after the build artefacts are published.
