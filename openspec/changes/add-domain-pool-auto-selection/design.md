# Design

## Context

The CLI resolves its domain once, at client construction: `NewClient` seeds `domain` from `CurrentDefaultDomain()` (`internal/zlib/client.go:67`), which today reads `ZLIB_DOMAIN` and otherwise returns `DefaultDomain` (`internal/zlib/urls.go:9,26-31`). `loadSessionClient` then applies the saved session domain and validates it against the allowlist (`internal/cli/root.go:54-85`). Every other domain input is a pin: `resolveClientDomain` (`root.go:39-48`), `resolveDomain` and its pin constants (`internal/cli/domain_run.go:21-34,76-103`), the `--domain` flags (`internal/cli/login.go`, `internal/cli/accounts.go:231`), the `.env` reader and writer (`internal/cli/dotenv.go`), and `DomainSource` in the session and in a saved account (`internal/config/session.go:15-16,23`, `internal/config/session_accounts.go:25`). This change deletes that layer.

The pool already exists and stays. `KnownDomains()` builds one origin per entry in `allowedDomainSuffixes` (`internal/zlib/domain_policy.go:26-41`) and appends the user's trusted mirrors (`internal/zlib/domain_probe.go:65-77`, persisted as `UserMirrors` in `internal/config/config.go:17`). `SelectDomain` (`internal/zlib/domain_select.go:80-173`) tries a remembered pool member first with zero probes (`:90-95`), otherwise probes concurrently through `ProbeDomainsEach` under the 10s probe timeout and a 250ms grace window (`:15,101-111`), and returns a `DomainPoolExhaustedError` when nothing usable answered (`:169-172`). Usability is `Status == DomainStatusHealthy && ZLibEAPI` (`:249-251`). `rankDomainCandidates` (`:287-322`) orders a run's candidates.

Rotation is in place. `eapiRequest` builds its candidates and delegates to `Client.rotate` (`internal/zlib/eapi.go:189-191`, `internal/zlib/domain_rotate.go:176-242`): retryable failures are transport errors, anti-bot answers and 500/502/503/504 without an envelope (`domain_rotate.go:37-64`); at most three domains and 20s counted from the first retry, 10s per retry (`:12-22`); a domain that failed once is skipped for the rest of the run (`:125-138`); a stopped loop returns `DomainRotationStoppedError` (`:224-235`, `internal/zlib/errors.go:48,107-134`).

Downloads are not rotated. `download` calls `openFile` (`internal/zlib/download.go:199-212`), which resolves the signed link through `resolveEAPIFileURL` (`internal/zlib/eapi_book.go:56-109`; the EAPI call at `:72` is a normal rotated request) and then fetches it with `openDownload` (`download.go:300-334`). The transfer retries only connection errors and 502/503/504 (`:391-398`), uses `c.Domain()` as Referer (`:344`), and sends credentials only when the signed link is on the mirror's own origin (`:359-368`). A non-200 answer (`:187-190`), a web page in place of a file (`:192-195`), or a failed body read (`:273-275`) ends the download. This is the gap the pool must learn from: a mirror can pass the probe and then mint a link that fails.

## Goals / Non-Goals

**Goals:**

- One command that needs a domain gets a working one with no configuration, and no file or flag can contradict the pool.
- A mirror that failed a download is not chosen again while an unmarked candidate is available, and is chosen again once it recovers or the mark ages out.
- The learning is bounded in size and time, survives a restart, and never turns a transient failure into a permanent ban.
- The decision stays inspectable: which domain, why the others lost, and which candidate is demoted.

**Non-Goals:**

- Rotating during a download transfer, re-fetching a signed URL, or retrying a partially written file.
- Adopting the server's own advertised domain list, or contacting an origin outside `KnownDomains()`.
- A user-facing preference, allow-list or block-list for domains. Mirrors add candidates; they do not express a preference.
- Replacing the per-account domain the sibling change stores in `session.json`.
- A new command; the demotion report attaches to `zlib doctor` and `zlib domain`.

## Decisions

### 1. The pool is `KnownDomains()`, and nothing else

Candidates come from `KnownDomains()` only: the built-in suffixes plus the user's mirrors, deduplicated by `normalizeDomainPool` (`internal/zlib/domain_select.go:326-336`). The selector takes that slice as input and never contacts an origin outside it. Adding a mirror makes it a candidate with no other registration, and `ParseAllowedDomain` remains the gate for anything a redirect tries to adopt.

Alternative rejected: adopting the server's `/eapi/info/domains` array as extra candidates. The allowlist comment (`domain_policy.go:14-25`) records that advertised hosts are frequently DiamWall-fronted and that usable hosts are sometimes not advertised; the array would still have to be vetted against the allowlist, so it would add unvalidated input without adding a domain the pool cannot already reach.

### 2. There is no pin: selection is always automatic

`ZLIB_DOMAIN` and `ZLIB_DOMAIN_AUTO` are deleted from the product. `CurrentDefaultDomain` (`internal/zlib/urls.go:26-31`) returns `DefaultDomain` and reads no environment; `EnvDomain` and `EnvDomainAuto` (`:11,14`) go with it. No command reads either variable, no command writes one, and no documentation mentions them. Nothing replaces the off switch: automatic selection has one state, so no message, test or settings row has to branch on which state it is in.

The removed behaviour is stated as a requirement ("Selection is always automatic") rather than left as an absence. A reader of the archived spec then learns that a `ZLIB_DOMAIN` line has no effect, instead of inferring from silence that it might still work.

Alternative rejected: keeping a deprecation notice that recognises `ZLIB_DOMAIN`, warns, and then ignores it. The user rejected the notice. It would also put the variable back into every doc and error path it was just removed from, keep a reader that exists only to complain, and leave a stale `.env` line looking like configuration. The release notes, not the docs, explain what a stale line now means.

Alternative rejected: keeping `ZLIB_DOMAIN_AUTO` as a "freeze the remembered domain" switch. It restores two modes, and every error, doctor line and test would need both. It also freezes a domain that the pool cannot then rotate away from, which is the failure this change exists to remove.

**The session's domain source is deleted with it.** `DomainSource`, `DomainSourceUser`, `DomainSourcePool`, `resolveDomainSource` and `Account.DomainSource` are removed (`internal/config/session.go:15-16,23`, `internal/config/session_accounts.go:25`). A file that still contains `domain_source` loads; `encoding/json` ignores the unknown field, and the session's `Domain` is read as before. No rewrite is needed at upgrade.

Alternative rejected: keeping the field as provenance for a future feature. With no pin there is only one writer, so the value could only ever be `pool`; a second writer (the account pool) would still have to keep it true, and a field no code reads is the first thing to drift.

### 3. Manual choice leaves every surface, including the settings page

`zlib login --domain` and `zlib accounts add --domain` are removed, and the login form's domain path is deleted (both login forms carry only email and password; the domain came from `resolveLoginDomain` called with an empty flag at `internal/cli/shell.go:1109-1135`). The settings domain page becomes status-only: `domainAutomaticCursor`, the Automatic row, `useAutomatic` and the enter-to-save path on a domain row are deleted (`internal/cli/settings_domains.go:37,228-238,294-364`), and each remaining row shows the candidate and its probe status. `zlib mirrors add` and `remove` stay, because they change the pool rather than state a preference.

Alternative rejected: keeping a manual choice on the settings page as a "preferred domain" that the pool overrides only when the preferred one is unreachable. A visible preference that loses whenever the pool disagrees is a lie in the UI, and it needs exactly the pin bookkeeping this change deletes.

Alternative rejected: keeping `--domain` as a one-command override that persists nothing. It still needs an answer to "what does the next command use", which is a pin under another name, and it leaves the machine that needs the pool most (a script that names a domain) never exercising it.

### 4. Rotation lives in `eapiRequest`, not in a transport or in the callers

The retry wraps request construction and the single `Do` inside `eapiRequest` (`internal/zlib/eapi.go:189-191`). Every EAPI caller inherits it without knowing, and the download path — a different function that streams to a file — is untouched by construction.

Alternative rejected: a `http.RoundTripper` that retries on failure. It would also wrap downloads, cover fetches and `zlib update`, where re-sending a request after bytes were consumed is exactly what must not happen, and it cannot see the EAPI envelope that distinguishes "this domain is blocked" from "this account is rejected".

### 5. Rotation triggers, ordering and bounds

A failure rotates only when it is a transport error from `Do`, an anti-bot answer (a DiamWall status or header, or an HTML challenge page served in place of JSON), or a retryable 5xx answered without an EAPI envelope (`domain_rotate.go:37-64`). Nothing else rotates: `ErrSessionExpired`, `ErrDailyLimit`, `ErrLoginFailed`, any 4xx and a malformed envelope are answers about the account or the request, and another domain would repeat them.

Ordering is `rankDomainCandidates` for this run (decision 13c): the current domain first, then the last probe's healthy candidates, then unprobed ones, with every domain that already failed in this run last; a domain that failed once in a run is not retried for the next request. Bounds: at most one attempt per pool member and at most three domains per request, whichever is smaller. The retry clock starts at the first retry, so the initial attempt keeps the client's 180s timeout (`internal/zlib/client.go:19`); each retry gets `domainRotateAttemptTimeout = 10s` from the request context, and rotation stops after `domainRotateBudget = 20s` counted from the first retry (`domain_rotate.go:12-22`).

Alternative rejected: walking the whole pool on every failure. Fourteen candidates against a 180s client timeout can hold a command for most of an hour, which is worse than the failure it is trying to fix.

Alternative rejected: moving the retry to each caller. There are eight call sites, each would need the same bounded loop, and a ninth added later would silently lose the behaviour.

### 6. `Client.domain` is mutex-guarded, and each attempt snapshots it

Concurrent book-detail requests already share one client (`internal/zlib/client.go:31-33`), so a rotation can race with a read of `c.domain`. `domain` has a `sync.RWMutex`; `Domain()` and `SetDomain()` take it (`:172-208`), `eapiRequest` snapshots the domain once per attempt, and `SetDomain` re-seats the cookie jar against the new origin.

Alternative rejected: rebuilding the client on each rotation. It would discard the cookie jar's warm state, break callers holding a `*Client` for a whole command (the TUI models, the sibling change's account pool), and still leave the domain field unguarded for the download Referer and the cover and book URL builders.

### 7. Startup selection is remembered-first; a probe happens on a miss, and a demoted domain does not win

Selection reads the session domain. If it is a pool member and not demoted, the first request goes there directly: zero probes, no added latency. Otherwise the client probes with `ProbeDomainsEach` under the existing 10s probe timeout, preferring the first usable unmarked candidate in pool order; a demoted healthy candidate is chosen only when no unmarked healthy candidate answered within the budget. The grace window stays 250ms (`domain_select.go:15,101-111`).

Alternative rejected: probing the pool at every startup. It adds up to 10s to every command, including the ones that already work, and turns a working CLI into a burst of fourteen requests on each keypress.

Alternative rejected: using the remembered domain even when it is demoted. The remembered-first shortcut would then defeat the only record of the download failure, and the next download would fail on the same mirror without a single request to another candidate.

### 8. The winner is remembered in `session.json`, once per run, with no marker

After a run whose final domain differs from the saved one, the client writes `Domain` through the same atomic session save the account pool uses (`internal/cli/domain_run.go:273-303`). A command-scoped flag makes it at most one write per process, whatever the number of rotations. `.env` is never written by selection, and there is no `domain_source` to write. When the sibling change is present, the active account's `Domain` is updated in the same write, so `accounts use` cannot reseat a dead domain.

Alternative rejected: storing the winner in `config.json` next to `UserMirrors`. Two stores would then disagree about the current domain, and the CLI already reads the session for it (`root.go:54-85`).

Alternative rejected: persisting on every rotation. It writes the same file several times per command, and a crash between writes leaves a domain that was already known bad.

### 9. `zlib doctor` and `zlib domain` explain the selection, including a demoted candidate

Both doctor surfaces — the plain table and `newDoctorPageModel` (`internal/cli/doctor.go:29-58`) — and `zlib domain` keep the `Selection:` line and a reason per candidate it did not choose (`doctor.go:76-118`). The mode text loses its pin forms and says automatic: remembered or first healthy answer (`doctorModeText`, `:122-133`). `doctorPinText` (`:137-154`) and its call in `doctorSelectionFor` (`:97`), along with the `.env` path and line they print, are deleted. A candidate that is demoted and was not chosen gains `DomainReasonDemoted` ("demoted after a failed download"); a healthy candidate that lost only to the order still says `reachable, not first`.

`--json` keeps printing the same array of `DomainCheck` with no wrapper object and no reordering.

Alternative rejected: adding a `selected` or `demoted` boolean to each JSON element. It changes the shape of every element for scripts that filter on `status`, and the selection is already derivable from the text line; the demoted state is shown where a person reads it.

### 10. `SetDefaultDomain` stays removed

It had no non-test caller, and with the pool as the only chooser a package-global override would be a third way to set a domain that no command path consults. `DefaultDomain` itself stays, because a `Client` built by a library caller with no CLI still needs a starting origin (`internal/zlib/urls.go:9`).

Alternative rejected: giving the selector `SetDefaultDomain` as a caller, so selection writes the package default. That global is read at `NewClient` time only, so it would not affect a live client's rotation, and it would race with concurrent clients.

Decision 11 of the earlier revision, the `ZLIB_DOMAIN_AUTO` off switch, is deleted with decision 2. The numbers after it are unchanged so references in already-completed tasks still resolve.

### 12. Errors say what happened, and none of them names a pin

Two failures get two messages: `ErrDomainPoolExhausted` only when a selection or a probe found no reachable candidate (the message lists each probe result and points at `zlib doctor`), and `ErrDomainRotationStopped` when one request stopped at the attempt cap or the budget (it says how many of how many were tried, names the untried ones, and does not claim the pool is exhausted). A failure on a host outside the pool keeps the generic network message (`internal/cli/root.go:161-175`). The pin paragraph and `activePin` are deleted with decision 2.

Alternative rejected: one "no domain worked" error for both cases. A user whose request stopped after three of fourteen candidates would be sent to `zlib doctor`, which reports the other eleven as reachable; the report would contradict the error, and the next failure would be ignored.

### 13. The pool learns from a download failure: a per-host demotion

A mirror that answers the probe and then fails a download is recorded, and stays a candidate ordered after unmarked ones until a successful download from it or the mark ages out.

**a. What counts, and why the mirror rather than the CDN.** A mark is recorded only after `resolveEAPIFileURL` has returned a link, that is, after the mirror has answered the EAPI request (`internal/zlib/eapi_book.go:56-109`). The failures that record it are the ones in the transfer phase: `openDownload` exhausting its retries, a non-200 answer, `rejectWebPage` rejecting the body, and a response-body read failure (`internal/zlib/download.go:200-217,309-310`). A failure of `resolveEAPIFileURL` itself does not record a mark: it happens before the mirror produced a link, and `eapiRequest` already rotated past that mirror (`eapi.go:189-191`), so a mark would punish it twice. A local write, chmod or rename error does not record a mark, and neither does caller-initiated cancellation. A read failure caused by the stall timer does record one: the timer cancels the request with `errDownloadStalled` (`internal/zlib/download.go:80`), and that reaches the caller as the same read error as any other (`:309-310`), so `saveDownload` (`:279-326`) returns body-read failures as `errDownloadRead` (`:309-310`) while `download` (`:221-248`), which holds the context and turns it into `ErrDownloadFailed`, classifies the failure by `context.Cause`: `errDownloadStalled` marks the host, a cancelled context does not, and `saveDownload` stays context-free. A stream handed out by `OpenDownload` is out of scope: it returns the body at `download.go:133-138`, `stallBody` (`:143-148`) holds no client, and a failure after that point records and clears no mark; failures before `OpenDownload` returns still demote through the shared `openFile` (`internal/zlib/download.go:185-219`), so a stream that never reaches a file can still mark the mirror.

The mark is for the mirror host that minted the link, not for the host the link points to: the code attributes it to the client's domain at failure time, which is that mirror inside one download call because rotation happens before the link exists, and a caller that shared one client across concurrent downloads would need the minting host threaded through instead. The mirror chooses and signs the URL, and a CDN host is not a pool member: `KnownDomains()` and `ParseAllowedDomain` describe Z-Library mirrors (`domain_policy.go:26-41`), so the pool has no candidate to mark there and no way to choose a different CDN for the next request. The signed link is single-use and cannot be replayed against another mirror, so the only lever the pool has is which mirror mints the next one. `sendsCredentials` already treats the CDN as a foreign origin (`download.go:359-368`), which is the same boundary. The attribution is a heuristic, so its effect is bounded: it changes ordering only (c), it ages out (b), and it never suppresses a candidate (e).

Alternative rejected: recording every download error, including local I/O and cancellation. A full disk or a user pressing Ctrl-C would demote every mirror in turn, and the pool would learn nothing about the network.

Alternative rejected: recording the CDN host that failed. It never enters the pool, so the mark could never change a choice; the set of CDN hosts is unbounded, so the store would grow without a meaningful cap.

**b. Where the mark lives: `config.json`, bounded and decaying.** `internal/config/config.go:12-18` gains `DomainFailures map[string]time.Time` (`json:"domain_failures,omitempty"`), keyed by the mirror host. `UpdateConfig` (`:43-52`) already holds `configMu` and `SaveConfig` (`:54-64`) writes atomically, so the CLI's writer and readers share it without a new lock. The ranker reads the marks through a client field, `domainDemotions map[string]time.Time`, guarded like the pool by `domainsMu` and filled from `config.json` by the CLI when it builds the client. `internal/zlib` does not import `internal/config`, so the download path reports a failure through a hook the CLI wires to `UpdateConfig` rather than writing the file itself. The hook also writes the mark into that snapshot under `domainsMu`, so one client — the TUI holds one for a whole session — learns from its own failed download without being rebuilt; the snapshot is what the ranker reads, `config.json` is what survives the process, and both are written from the same failure. The store is capped at `domainDemotionLimit = 32` hosts; on write the oldest marks are dropped first. A mark is cleared by a successful download from that host, and stops demoting when older than `domainDemotionTTL = 24h`; an expired entry is dropped on the next read or write. Both are constants of `internal/zlib`, not user settings.

The time bound is needed in addition to the success rule, not instead of it: a demoted mirror is only tried when unmarked candidates fail, so a fixed mirror may never get the successful download that would clear it. Without the TTL it would stay demoted forever, which is the punishment the requirement forbids.

Alternative rejected: a new state file, such as `domains.json` next to the session. It adds a third file to lose or corrupt and a second writer next to `config.json`, which already holds `UserMirrors` (`config.go:17`) and already provides the locked, atomic update this needs.

Alternative rejected: an in-memory mark only. The lesson of a failed download would die with the process, and the next run would pick the same mirror again, which is the behaviour this decision exists to change.

**c. How the mark interacts with ranking.** Demotion is a key in `rankDomainCandidates` (`internal/zlib/domain_select.go:287-322`), not a filter. The exact order, with the existing stable sort keeping pool order inside each rank:

1. unmarked, current domain
2. unmarked, probe-usable
3. unmarked, not probed
4. demoted, current domain
5. demoted, probe-usable
6. demoted, not probed
7. unmarked, probe-unusable
8. demoted, probe-unusable
9. failed in this run, marked or not

A demoted candidate therefore stays a candidate and stays selectable: it is ordered after every unmarked candidate the probe accepted or has not probed, and before an unmarked candidate the probe rejected. A probe-unusable candidate is only reached when nothing viable is left, so a demoted mirror that the probe accepted is a better bet than an unmarked one the probe already refused; demotion informs the order, it does not overrule a probe verdict. Rank 9 is unchanged: a domain that failed a request in this run stays last whatever its mark (`:291-305`).

Alternative rejected: filtering demoted candidates out of the pool. A user with one mirror would have no domain at all, and the pool would never see the successful download that proves a mirror recovered.

Alternative rejected: demoting below the failed-this-run group. A failure this run is direct evidence that the domain just refused a request; a demotion is older, indirect evidence. Mixing them would retry a dead domain before a merely suspect one.

**d. When every candidate is marked, nothing special happens.** The order still exists, starting at rank 4, so selection and rotation proceed normally. The errors keep their meaning: `ErrDomainPoolExhausted` (`internal/zlib/errors.go:45,78-101`) is returned only when no candidate answered at all, and a mark is not an answer; `ErrDomainRotationStopped` (`:48,107-134`) still reports how many candidates were tried and which were left. Neither error gains a sentence about demotion, because a demoted mirror is not an unreachable one and the reader would be told to fix a pool that is merely ordered differently. The readable signal is the candidate reason (decision 9).

Alternative rejected: a third sentinel, "every domain is demoted", or an extra clause in the two existing errors. It would claim a failure that did not happen, and a user would go looking for a network problem where the only fact is an old download failure.

**e. A demoted mirror is still tried, and the mark never touches the probe verdict.** With one candidate, or when every candidate is demoted, the first-ranked candidate is still selected and its request is still attempted. `domainCheckUsable` (`domain_select.go:249-251`) is unchanged: a demoted host that answers the probe with `healthy` and `ZLibEAPI` is usable, is reported healthy, and can be chosen. The mark only orders it; it never removes it from the usable set and never rewrites a probe result.

Alternative rejected: treating a mark as a failed probe check. It would make `zlib doctor` report a reachable mirror as unreachable, and `ErrDomainPoolExhausted` would name a domain that answers.

## Migration

This is a breaking change. `ZLIB_DOMAIN` and `ZLIB_DOMAIN_AUTO` are no longer read, and `zlib login --domain` / `zlib accounts add --domain` no longer exist. A stale `ZLIB_DOMAIN` line in an `.env` file or a shell profile has no effect and can be deleted; the docs do not mention it, and the release notes, which this change does not write, carry that explanation. A `session.json` or account entry with `domain_source` loads with the field ignored; the saved `Domain` is used as the first candidate, which is a domain that answered at least one request, so the first command after the upgrade behaves as before unless that domain fails. Rollback is safe: an older binary ignores nothing it needs, and `Domain` is always a domain that answered. The first `zlib doctor` after the upgrade is the place to see the selection and any demoted candidate.

## Risks / Trade-offs

- [A download failure is attributed to the mirror when the CDN was at fault] → the mark changes ordering only, never selection eligibility, and ages out after 24h; a working mirror is used again as soon as it is the best remaining candidate.
- [A demoted mirror is never tried while unmarked ones work, so it never earns its clear-on-success] → the 24h TTL drops the mark independently of a success.
- [A second process keeps the marks it loaded at start until it reloads `config.json`] → the mark is an ordering hint, never a filter, and the probe still decides usability, so a stale snapshot costs one try on a suspect mirror, not a failed command.
- [The `config.json` write races with a mirror add or a theme change] → every writer goes through `UpdateConfig` under `configMu`, which already serialises them.
- [Rotation multiplies requests against mirrors that rate-limit] → at most three domains per request, a failed domain is skipped for the rest of the run, and a successful run writes one session update.
- [A live host that answers non-Z-Library JSON is selected and every request fails] → only `ZLibEAPI`-confirmed candidates are preferred from a probe, and the remembered domain was only remembered after a successful request.
- [Rotation re-seats the cookie jar on a new origin, so a session could leak to a mirror] → rotation moves only between pool members, which are exactly the origins `ParseAllowedDomain` accepts for a login, and `SetDomain` scopes cookies to the origin.
- [A download URL signed for domain A is fetched after the client rotates to domain B] → downloads are never rotated; the Referer (`download.go:380`) and credential scoping (`:395-404`) read the client's current domain, so only a link pre-signed for a domain the client has since left can carry a mismatched Referer, credentials are withheld from a foreign origin either way, and a failed download is not reissued on another domain.
- [The bounded probe still costs up to 10s on a fresh install] → it happens once, because the winner is remembered; later runs pay nothing.
- [A stopped rotation is reported as an unreachable pool] → the two errors are separate sentinels (decision 12), and the rotation error prints the tried and untried counts, so `zlib doctor` cannot contradict it.
