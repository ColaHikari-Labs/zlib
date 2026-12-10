# Spec Delta

## Purpose

Lets zlib choose a reachable Z-Library domain from the known pool by itself, keep an explicit user choice untouched, and fail over before the user sees a broken command.

## ADDED Requirements

### Requirement: Candidate domains come from one pool
The system SHALL build every automatic domain candidate from the existing pool — the built-in allowlist plus the user's trusted mirrors — and SHALL never contact an origin outside it.

#### Scenario: A trusted mirror joins the pool
- **WHEN** the user adds a mirror with `zlib mirrors add`
- **THEN** the mirror is reported by `zlib doctor` and is eligible for automatic selection without any other registration

#### Scenario: No origin outside the pool is tried
- **WHEN** automatic selection runs against a pool of allowlisted hosts and user mirrors
- **THEN** no request is made to any other host

### Requirement: An explicit domain choice is a pin
The system SHALL treat a domain as pinned when it comes from `ZLIB_DOMAIN` in the environment, a non-empty `ZLIB_DOMAIN` assignment in an `.env` file, `zlib login --domain`, or a selection in `zlib config network domain`, and SHALL never replace a pinned domain automatically.

#### Scenario: A pinned domain that stops answering is not replaced
- **WHEN** a command fails because the pinned domain is unreachable
- **THEN** the error names the pinned domain and the pin, and no other pool domain is contacted

#### Scenario: Logging in with a domain pins it
- **WHEN** the user runs `zlib login --domain https://z-lib.gd`
- **THEN** later commands use that domain and automatic selection does not move off it

### Requirement: One action releases a pin
The system SHALL provide one action — Automatic on the settings domain page — that releases a config-dir file pin and a session pin, and SHALL name the working-directory file or the environment variable when the pin is one the action cannot release.

#### Scenario: Choosing Automatic releases a config-dir file pin
- **WHEN** the user chooses Automatic on the settings domain page while the config-dir `.env` holds the `ZLIB_DOMAIN` assignment
- **THEN** the assignment is removed from that file, the saved session records the pool as the chooser, and the next command selects a domain from the pool

#### Scenario: A working-directory pin survives and is named
- **WHEN** the working-directory `.env` holds the `ZLIB_DOMAIN` assignment and the user chooses Automatic
- **THEN** that file is unchanged, the session records the pool as the chooser, and `zlib doctor` names the file path as the pin and the line to remove

#### Scenario: Choosing Automatic releases a session pin
- **WHEN** the domain was pinned by `zlib login --domain` and no `.env` assignment exists
- **THEN** choosing Automatic on the settings domain page records the pool as the chooser, and the next command selects a domain from the pool

#### Scenario: An environment pin is named, not silently ignored
- **WHEN** `ZLIB_DOMAIN` is exported in the shell and the user chooses Automatic on the settings domain page
- **THEN** the domain stays pinned, and `zlib doctor` says the environment variable holds the pin and that unsetting it is the release

### Requirement: Automatic selection is cheap and bounded
The system SHALL select a domain from the pool when nothing is pinned, SHALL try the remembered domain first without probing, and SHALL probe the pool concurrently only when no remembered domain is usable, within one probe timeout.

#### Scenario: A remembered domain is used without probing
- **WHEN** the session remembers a pool-selected domain
- **THEN** the command sends its first request to that domain and issues no probe request

#### Scenario: Nothing is known yet
- **WHEN** no domain is pinned and the session remembers none
- **THEN** the pool is probed concurrently and the first candidate that answers as the Z-Library EAPI becomes the domain for the command

#### Scenario: Every candidate fails the probe
- **WHEN** no pool domain answers as the Z-Library EAPI within the probe timeout
- **THEN** the command fails with the pool-exhausted error and the per-domain probe results

### Requirement: Signing in does not require a domain
The system SHALL sign in without `--domain` or `ZLIB_DOMAIN` by selecting a domain from the pool, and SHALL NOT stop with a missing-domain error.

#### Scenario: A plain login on a machine with no domain configured
- **WHEN** the user runs `zlib login` with no `--domain`, no session, and no `ZLIB_DOMAIN`
- **THEN** login selects a pool domain and proceeds to ask for credentials

#### Scenario: A pinned domain is used for login
- **WHEN** `ZLIB_DOMAIN` is set and the user runs `zlib login`
- **THEN** login uses the pinned domain and contacts no other domain

#### Scenario: Cookie import without a domain
- **WHEN** the user imports a cookie file without `--domain` and without `ZLIB_DOMAIN`
- **THEN** the import selects a pool domain and imports the cookies for it

### Requirement: Rotation happens before the caller sees bytes
The system SHALL retry a failed EAPI request on the next pool candidate when the failure is a transport error, an anti-bot answer, or a retryable 5xx, at most once per pool member and at most three domains per request, counting the retry budget from the first retry with each retry capped at ten seconds and at most twenty seconds of retrying, and SHALL NOT rotate a download or a response whose bytes have reached the caller.

#### Scenario: A transport error rotates
- **WHEN** the current domain refuses the connection for an EAPI request
- **THEN** the request is reissued on the next candidate and can succeed without user action

#### Scenario: A retryable 5xx rotates
- **WHEN** the current domain answers an EAPI request with HTTP 503
- **THEN** the request moves to the next candidate

#### Scenario: An anti-bot answer rotates
- **WHEN** the current domain serves an HTML challenge or a DiamWall block instead of an EAPI answer
- **THEN** the request moves to the next candidate

#### Scenario: A download that already started is never restarted elsewhere
- **WHEN** a download has written bytes from a domain and the transfer then fails
- **THEN** the download fails without contacting another domain and without re-sending the request

#### Scenario: An account answer does not rotate
- **WHEN** EAPI answers with an expired session, a daily-limit message, or a rejected login
- **THEN** the error reaches the caller and no other domain is tried

#### Scenario: The attempt cap stops rotation
- **WHEN** a request has tried three candidates and untried candidates remain
- **THEN** it fails with an error giving the number tried out of the pool size and naming the untried candidates, without calling the pool exhausted

#### Scenario: The retry budget stops rotation
- **WHEN** twenty seconds of retrying pass with no successful answer
- **THEN** the request fails with its last failure and the number of candidates tried and left untried

#### Scenario: A hanging first attempt still leads to a retry
- **WHEN** the initial attempt consumes its full client timeout and then fails
- **THEN** the retry budget starts at the first retry and the request still moves to another candidate

### Requirement: The selected domain is remembered quietly
The system SHALL remember the domain a run actually used in the saved session, marked as pool-chosen, writing at most once per run and never overwriting a pinned choice or a value in `.env`.

#### Scenario: A rotated domain is remembered
- **WHEN** a command finishes on a domain different from the saved one
- **THEN** the next command starts on that domain without probing

#### Scenario: One write per run
- **WHEN** several requests in one run rotate to different domains
- **THEN** the session file is written at most once

#### Scenario: A pinned choice is never overwritten
- **WHEN** the saved session records a user-chosen domain
- **THEN** automatic selection and rotation leave that field unchanged

#### Scenario: Automatic selection never writes `.env`
- **WHEN** the pool chooses a domain and the run succeeds
- **THEN** no `ZLIB_DOMAIN` assignment is created or changed in any `.env` file

### Requirement: Doctor explains the selection
The system SHALL report which domain the client would use and a reason each other candidate was not chosen, in the plain table and on the interactive page, and SHALL say when a pin decided it, which kind of pin it is, and — for a working-directory `.env` — the path and the line that hold it.

#### Scenario: Automatic mode, in a pipe and in a terminal
- **WHEN** the user runs `zlib doctor` with nothing pinned, once with output piped and once in a terminal
- **THEN** both the plain table and the interactive page name the selected domain and give each other candidate a reason such as unreachable, challenge, anti-bot protection, an HTTP status, or not the Z-Library EAPI

#### Scenario: A pinned domain
- **WHEN** `ZLIB_DOMAIN` is set and the user runs `zlib doctor`
- **THEN** the output names the domain as pinned, says whether the environment, an `.env` line, or the session holds the pin, and says automatic selection is not used

#### Scenario: JSON output keeps its shape
- **WHEN** the user runs `zlib doctor --json`
- **THEN** it prints the same array of domain checks as before, with no wrapper object

### Requirement: Failures name the pool and the next step
The system SHALL report an exhausted pool only when no candidate answered at all, SHALL report a rotation that stopped early as a rotation that stopped early — with the number tried out of the pool size and the untried candidates — SHALL name the kind of pin and the one action that releases it when a pin caused the failure, and SHALL NOT tell the user to set `ZLIB_DOMAIN` by hand for a failure the pool could have fixed.

#### Scenario: The pool is exhausted
- **WHEN** no candidate answered a probe or a selection attempt
- **THEN** the error says the domain pool is exhausted, lists the probe results, and suggests `zlib doctor`

#### Scenario: Rotation stops before the pool is exhausted
- **WHEN** a request stops at the attempt cap or the retry budget while untried candidates remain
- **THEN** the error says how many candidates were tried out of how many, names the untried ones, and does not say the pool is exhausted

#### Scenario: The pinned domain is blocked
- **WHEN** the pinned domain answers with anti-bot protection
- **THEN** the error names the pinned domain, says which kind of pin holds it, and names the action that releases it

#### Scenario: A host outside the pool keeps the generic message
- **WHEN** a network failure names a host that is not a pool member, such as a CDN
- **THEN** the error stays generic and offers no domain advice

### Requirement: Automatic selection can be turned off
The system SHALL read `ZLIB_DOMAIN_AUTO` from the environment or an `.env` file, default to on, and use only the configured domain with no probing and no rotation when it is off.

#### Scenario: The switch is off
- **WHEN** `ZLIB_DOMAIN_AUTO=0` is set
- **THEN** commands use the pinned or session domain, probe no candidate, and never rotate

#### Scenario: The switch defaults to on
- **WHEN** `ZLIB_DOMAIN_AUTO` is unset
- **THEN** automatic selection applies whenever nothing is pinned
