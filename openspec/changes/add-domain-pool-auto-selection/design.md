# Design

## Context

The CLI resolves its domain once, at client construction: `NewClient` seeds `domain` from `CurrentDefaultDomain()` (`internal/zlib/client.go:48-63`), which reads `ZLIB_DOMAIN` and otherwise returns `DefaultDomain` (`internal/zlib/urls.go:26-34`). The saved session's domain overrides that default when present (`internal/cli/root.go:42-47`, applied at `:60-68`). `SetDefaultDomain` (`internal/zlib/urls.go:36-41`) exists but has no non-test caller.

The pool already exists. `KnownDomains()` builds one origin per entry in `allowedDomainSuffixes` (`internal/zlib/domain_policy.go:26-41`) and appends the user's trusted mirrors (`internal/zlib/domain_probe.go:65-77`, set at `domain_policy.go:137-166`, persisted as `UserMirrors` in `internal/config/config.go:17`). The allowlist is maintained from measurement because advertised hosts can be DiamWall-fronted (`domain_policy.go:14-25`), and the server's own `/eapi/info/domains` answer is validated for the `ZLibEAPI` marker but its `domains` array is never turned into candidates (`internal/zlib/domain_probe.go:222-228`).

The probe machinery is complete: statuses (`domain_probe.go:25-35`), one probe per domain with manual redirect handling, a 10s cap (`:17-19`), and a concurrent runner `ProbeDomainsEach` that reports each result as it arrives (`:92-106`). `zlib doctor` uses it and changes nothing (`internal/cli/doctor.go:18-116`).

The request seam is `eapiRequest` (`internal/zlib/eapi.go:185-269`): `endpoint := c.domain + path` at `:186`, exactly one `c.httpClient.Do(req)` at `:218`, then a fully buffered body capped at `maxEAPIResponse`, classified for challenge pages, anti-bot answers, non-2xx, expired sessions and daily limits (`:225-267`). All EAPI callers go through it (`eapi.go:65,137`, `eapi_profile.go:16,105`, `eapi_saved.go:24`, `eapi_feed.go:41`, `eapi_history_delete.go:28`, `eapi_book.go:29,72`). Downloads do not: they stream from a signed URL with `c.domain` as Referer (`internal/zlib/download.go:344-367`), and `c.domain` also builds book URLs (`eapi.go:344`), cover URLs (`internal/zlib/cover.go:28`) and download URLs (`eapi.go:404-406`, `eapi_book.go:63,108`).

A sibling change, `add-multi-account-download-balancing`, already rules that rotation must never happen on a network error once bytes have been read (`openspec/changes/add-multi-account-download-balancing/design.md:83`, `tasks.md:23`). Domain rotation inherits that rule.

Two facts shape the design. First, `.env` usually already exists for other settings (`ZLIB_SMTP_PWD`, `ZLIB_PROXY`), so "a dotenv file is present" cannot mean the user pinned a domain; only a `ZLIB_DOMAIN` assignment can. Second, `zlib login` currently writes its domain into the config-dir `.env` after every successful login (`internal/cli/login.go:180-192`, `internal/cli/dotenv.go:75-101`), so treating a `.env` value as a pin would make every login pin the pool permanently.

## Goals / Non-Goals

**Goals:**

- One command that needs a domain gets a working one without the user editing a file, when nothing says otherwise.
- A choice the user made is never silently undone, and the difference between "the user picked this" and "the pool picked this" survives restarts.
- Failover costs at most a bounded amount of time and never duplicates work whose result the caller already has.
- The decision is inspectable: the user can see what was picked and why each other candidate lost.

**Non-Goals:**

- Parsing the server's own advertised domain list into candidates.
- Rotating during a download transfer, re-fetching a signed URL, or retrying a partially written file.
- Solving browser challenges, or proxying around a network that blocks every pool member.
- Replacing the per-account domain the sibling change stores in `session.json`.
- A new command or subcommand; the behaviour attaches to the existing client, `doctor`, `login` and settings.

## Decisions

### 1. The pool is `KnownDomains()`, and nothing else

Candidates come from `KnownDomains()` only: the 14 built-in suffixes plus the user's mirrors, deduplicated. The selector takes that slice as input; it does not re-declare a list, and it never contacts an origin outside it. Adding a mirror makes it a candidate with no other registration, and `ParseAllowedDomain` remains the gate for anything a redirect tries to adopt (`internal/cli/login.go:206-227`).

Alternative rejected: adopting the server's `/eapi/info/domains` array as extra candidates. The allowlist comment (`domain_policy.go:14-25`) records that advertised hosts are frequently DiamWall-fronted and that usable hosts are sometimes not advertised; the array would still have to be vetted against the allowlist, so it would add unvalidated input without adding a domain the pool cannot already reach.

### 2. A pin is `ZLIB_DOMAIN`, wherever it is set; the session records who chose

`session.json` gains `domain_source` with two values, `user` and `pool` (`internal/config/session.go:11` stays the domain field). A domain is pinned when any of these is true:

- `ZLIB_DOMAIN` is set in the real environment;
- a `ZLIB_DOMAIN` assignment exists in the working-directory or config-dir `.env` (`internal/cli/dotenv.go:14-33`);
- the session's `domain_source` is `user`.

Otherwise the client is in automatic mode. A session written before this change has no `domain_source` and is read as `pool`: the field never recorded intent, and treating absent as `user` would leave every existing user pinned to the domain that made this change necessary. `.env` is the documented way to keep a manual choice across the upgrade.

The unpin action is one action in one place: the **Automatic** row on the settings domain page (`zlib config network domain`, Domains). Choosing it calls `save("")`, which deletes the `ZLIB_DOMAIN` line from the config-dir `.env` (`internal/cli/settings_store.go:307-321`), and rewrites the session's `domain_source` to `pool`. Both halves are required. Deleting the line releases the config-dir file pin, but a domain pinned by `zlib login --domain` has no `.env` line to delete (decision 3), so only the session rewrite releases that pin.

The action deliberately does not touch a working-directory `.env`. The settings store writes `s.global` only (`internal/cli/settings_store.go:292-342`, set at `:92`); the working-directory file `s.local` is read for display (`:108`) and never written, for any key. Editing a project file from a global settings page would be a new behaviour introduced for one key. When the working-directory `.env` holds the assignment, choosing Automatic releases the session pin, leaves that file byte for byte, and `zlib doctor` names the file path and the line to remove. A real environment variable cannot be released from the CLI at all. Doctor and every pin error say which of the three holds the pin and name what releases that one — the Automatic row, the file path, or the variable — instead of a generic "remove the variable".

A `ZLIB_DOMAIN` assignment with an empty value is not a pin and reads exactly like an absent line (auto); the parser keeps the two apart, and automatic selection writes neither form.

The precedence inside automatic mode is: session domain (if it is in the pool) → pool probe → error. Inside pin mode it is the pinned domain and nothing else.

Alternative rejected: inferring the pin from the real environment only, with `.env` always meaning auto. `zlib config network domain` and the settings page save into `.env` (`internal/cli/settings_domains.go:294-324`, `internal/cli/settings_store.go:292-342`), so that rule would discard the user's most common explicit choice.

### 3. `zlib login` stops writing `ZLIB_DOMAIN`, and `--domain` records a pin in the session

`reportPersistedDomain` (`internal/cli/login.go:180-192`) and the auto-login call to `persistDotEnvDomain` go away. After a successful login the domain lives in the session with `domain_source: pool` when the pool chose it and `user` when `--domain` named it; the session is already what authenticated commands read (`root.go:42-47`), so nothing regresses. `persistDotEnvDomain` itself stays for the settings store, which writes on an explicit user action.

When `--domain` is given and the config-dir `.env` already contains a `ZLIB_DOMAIN` line, login rewrites that line to the chosen origin: a stale pin that contradicts the login the user just performed would otherwise win, and rewriting an existing assignment is one write, not the creation of a new pin. `--domain` never creates a `ZLIB_DOMAIN` line in a file that had none.

Alternative rejected: keeping the current write and marking login-written values as auto with a second key in `.env`. It makes `.env` carry a provenance format, and the marker can drift from the value it describes; the session already has a field for it.

### 4. Rotation lives in `eapiRequest`, not in a transport or in the callers

The retry wraps the request construction and the single `Do` at `internal/zlib/eapi.go:218`, inside `eapiRequest`. Every EAPI caller inherits it without knowing, and the download path — a different function that streams to a file — is untouched by construction.

Alternative rejected: a `http.RoundTripper` that retries on failure. It would also wrap downloads, cover fetches and `zlib update`, where re-sending a request after bytes were consumed is exactly what must not happen, and it cannot see the EAPI envelope that distinguishes "this domain is blocked" from "this account is rejected".

### 5. Rotation triggers, ordering and bounds

A failure rotates only when it is one of:

- a transport error from `Do` (no response at all);
- an anti-bot answer: a DiamWall status or header, or an HTML challenge page served in place of JSON (`eapi.go:233-245`);
- a retryable 5xx (`500`, `502`, `503`, `504`) answered without an EAPI envelope.

Nothing else rotates. `ErrSessionExpired`, `ErrDailyLimit`, `ErrLoginFailed`, any 4xx, and a malformed envelope are answers about the account or the request, and another domain would repeat them.

Ordering is the client's rank for this run: the current domain first, then the last probe's healthy candidates in pool order, then unprobed candidates in pool order, with every domain that already failed in this run last. A domain that failed once in a run is not retried for the next request, so a dead mirror costs one attempt per run rather than one per request.

Bounds: at most one attempt per pool member and at most three domains per request, whichever is smaller. The retry clock starts at the **first retry**, not at the initial attempt: the initial attempt keeps the client's 180s timeout (`internal/zlib/client.go:19`) because a slow but working EAPI is not a failure, and a clock started at the initial attempt would be spent by exactly the timeout it exists to escape, so a hanging domain would never be rotated away. Each retry then gets its own `domainRotateAttemptTimeout = 10s` derived from the request context, and rotation stops after `domainRotateBudget = 20s` counted from the first retry.

The bound is observable: after the initial attempt, a request performs at most two retries, each capped at 10s, and never spends more than 20s retrying. A test lowers both constants through the client's unexported fields, makes every retry hang, and asserts the rotation-stopped error arrives after the budget, not after a timeout of the initial attempt.

Alternative rejected: walking the whole pool on every failure. Fourteen candidates against a 180s client timeout can hold a command for most of an hour, which is worse than the failure it is trying to fix.

Alternative rejected: moving the retry to each caller. There are eight call sites, each would need the same bounded loop, and a ninth added later would silently lose the behaviour.

### 6. `Client.domain` becomes mutex-guarded, and each attempt snapshots it

Concurrent book-detail requests already share one client (`internal/zlib/client.go:31-33`), so a rotation can race with a read of `c.domain`. `domain` gets a `sync.RWMutex`; `Domain()` and `SetDomain()` take it, `eapiRequest` snapshots the domain once per attempt, and `SetDomain` keeps re-seating the cookie jar against the new origin (`client.go:165-185`).

Alternative rejected: rebuilding the client on each rotation. It would discard the cookie jar's warm state, break callers holding a `*Client` for a whole command (the TUI models, the sibling change's account pool), and still leave the domain field unguarded for `eapi.go:344` and `download.go:344`.

### 7. Startup selection is remembered-first; a probe only happens on a miss

Automatic mode reads the session domain. If it is in the pool, the first request goes there directly: zero probes, no added latency. Only when it is missing or the run's first attempt fails does the client probe, using `ProbeDomainsEach` so candidates are checked concurrently and a healthy `ZLibEAPI` answer (`domain_probe.go:222-228`) can end the wait. The whole probe phase is bounded by the existing 10s probe timeout (`domain_probe.go:17`), since every probe carries its own cap and they run in parallel. The first healthy answer in pool order wins; the rest are cancelled, with a short grace window (`domainSelectGrace = 250ms`) so a slightly faster later candidate does not beat a built-in one for no reason.

Alternative rejected: probing the pool at every startup. It adds up to 10s to every command, including the ones that already work, and turns a working CLI into a burst of 14 requests on each keypress.

Alternative rejected: a background refresh that probes while the command runs. The first command after a long pause would still have to wait, and a background write to the session adds a race with the account pool's session writes for no user-visible gain.

### 8. The winner is remembered in `session.json`, once per run

After a run whose final domain differs from the saved one, the client writes `Domain` and `domain_source: pool` through the same atomic session save the account pool uses. A command-scoped `sync.Once` (or an equivalent flag) makes it at most one write per process, whatever the number of rotations. A session with `domain_source: user` is never written. `.env` is never written by automatic selection.

When the sibling change is present, the active account's `Domain` is updated in the same write, so `accounts use` cannot reseat a dead domain.

Alternative rejected: storing the winner in `config.json` next to `UserMirrors`. Two stores would then disagree about the current domain, and `resolveClientDomain` (`root.go:42-47`) already reads the session.

Alternative rejected: persisting on every rotation. It writes the same file several times per command, and a crash between writes leaves a domain that was already known bad.

### 9. `zlib doctor` gains a selection line; its JSON does not change

Both doctor surfaces gain the same content: the plain table (`internal/cli/doctor.go:49-74`) and the interactive page `newDoctorPageModel` (`doctor.go:29-37`), so the surface most users see is not the one without it. Each gains a `Selection:` line naming the domain the client would use and its mode (`pool`, or pinned by the environment, by an `.env` line, or by the saved session), and a reason per candidate it did not choose: `unreachable`, `challenge`, `anti-bot`, `HTTP 503`, `not the Z-Library EAPI`, or `reachable, not first`. The reasons come from the existing `DomainCheck` fields plus the rank the selector computed, so doctor and the client cannot disagree about the ordering, and the two surfaces are asserted against the same fixture.

`--json` keeps printing the same array of `DomainCheck` (additive fields in `DomainCheck` are visible, but no new wrapper object and no reordering).

Alternative rejected: adding a `selected` boolean to each JSON element. It changes the shape of every element for scripts that only filter on `status`, and the selection is already derivable from the text line.

### 10. `SetDefaultDomain` is removed

It has no non-test caller (`internal/zlib/urls.go:36-41`; only `internal/zlib/constants_test.go:41-89` and `internal/cli/dotenv_test.go:128-129` use it). With the pool as the source of the domain, a package-global override would be a third way to set a domain that no command path consults.

Alternative rejected: giving it the pool as its caller, so selection writes the package default. That global is read at `NewClient` time only, so it would still not affect a live client's rotation, and it would race with concurrent clients.

### 11. The off switch is `ZLIB_DOMAIN_AUTO`

The key is read from the real environment or either `.env` file, defaults to on, and accepts `0`/`false`/`off` as off. When off, the client uses the pinned domain if there is one and the session domain otherwise, probes nothing, and rotates nothing — today's behaviour, including the "set ZLIB_DOMAIN" error text.

Alternative rejected: a `zlib config` setting in `config.json`. The switch has to work before the CLI can reach a domain, which is exactly when the config file may be unreadable, and `.env` is where every other network override already lives (`ZLIB_PROXY`, `ZLIB_DOWNLOAD_RETRIES`).

### 12. Errors say what happened, and a pin error names one action

Three failures get three messages:

- `ErrDomainPoolExhausted` only when a selection or a probe found no reachable candidate: every pool member failed, the message lists each probe result, and it points at `zlib doctor`.
- `ErrDomainRotationStopped` when one request stopped at the three-domain cap or the retry budget: the message says how many candidates were tried out of how many, names the untried ones, and does not claim the pool is exhausted, because most of the pool may still be reachable.
- A failure on a pinned domain names the pin (the environment variable, the config-dir `.env`, the working-directory `.env` with its path, or the saved session) and what releases it (decision 2); it never suggests a domain the user did not choose.

A host outside the pool keeps the generic network message (`internal/cli/root.go:138-147`).

Alternative rejected: one "no domain worked" error for both cases. A user whose request stopped after three of fourteen candidates would be sent to `zlib doctor`, which reports the other eleven as reachable; the report would contradict the error, and the next failure would be ignored.

## Risks / Trade-offs

- [Rotation multiplies requests against mirrors that rate-limit] → at most three domains per request, a domain that failed is skipped for the rest of the run, and a successful run writes one session update instead of a probe storm.
- [A live host that answers non-Z-Library JSON is selected and every request fails] → only `ZLibEAPI`-confirmed candidates are preferred from a probe, and the remembered domain is only remembered after a successful EAPI request.
- [Rotation re-seats the cookie jar on a new origin, so a session could leak to a mirror] → rotation only moves between pool members, which are exactly the origins `ParseAllowedDomain` accepts for a login, and `SetDomain` already scopes cookies to the origin (`client.go:165-185`).
- [A download URL signed for domain A is fetched after rotation to domain B] → downloads are never rotated; `download.go` keeps using `c.domain` for Referer and credential scoping, and a failed download is not reissued on another domain.
- [Automatic mode moves a user off a domain they liked] → pins win, `zlib doctor` says which domain is in use and why, and the release notes name `ZLIB_DOMAIN` as the pin.
- [The session write races with the account pool's writes, losing an account update] → both go through one atomic save under the config package's lock; the task says so explicitly.
- [The bounded probe still costs up to 10s on a fresh install] → it happens once, because the winner is remembered; later runs pay nothing.
- [`.env` pin detection surprises a user whose shell exports `ZLIB_DOMAIN` for another tool] → the error text names the pin and the variable, and `ZLIB_DOMAIN_AUTO=0` is not needed to clear it.
- [A stopped rotation is reported as an unreachable pool] → the two errors are separate sentinels (decision 12), and the rotation error always prints the tried and untried counts, so `zlib doctor` cannot contradict it.

## Migration Plan

1. Ship the reader first: `config.Session` accepts a missing `domain_source`, and `LoadSession` defaults it to `pool`. No file rewrite is needed at upgrade.
2. A session written before this change keeps its domain as the first candidate, so the first command after the upgrade behaves exactly as before unless that domain fails.
3. `zlib login` stops adding `ZLIB_DOMAIN` to `.env`. An existing line keeps working and is now a pin; release notes say so and name `ZLIB_DOMAIN_AUTO` and the `ZLIB_DOMAIN` pin explicitly.
4. Rollback: an older binary ignores `domain_source` and uses `Domain`, which is always a domain that answered at least one request. No data is lost.
5. The first `zlib doctor` after the upgrade is the place to confirm the selection and the pins.

## Open Questions

- The rotation rule says "never after the first response body byte is read", while the same rule lists a challenge page as a rotation trigger. Classifying a 200 HTML challenge needs the body (`eapi.go:233-237`); `eapiRequest` already reads it whole and discards it before returning, so no byte ever reaches the caller. This design reads the rule as "no byte handed to the caller", plus "a download that started is never restarted". If the stricter reading is meant, challenge-page rotation must be dropped and only transport errors, anti-bot statuses and 5xx decided from the status line can rotate.
- `DefaultEAPIDomain` (`internal/zlib/eapi.go:17`) duplicates `DefaultDomain` and is used only by the missing-domain error at `internal/cli/login.go:246`. Decision 3 removes that error; the spec assumes the constant goes with it. If some path still needs a sample domain for a message, it should use `DefaultDomain` rather than keep two constants.
