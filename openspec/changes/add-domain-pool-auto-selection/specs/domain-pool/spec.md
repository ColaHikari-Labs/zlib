# Spec Delta

## Purpose

Chooses a Z-Library domain from the known pool automatically, rotates a failed request before the caller sees bytes, and demotes a mirror that fails a download.

## ADDED Requirements

### Requirement: Candidate domains come from one pool
The system SHALL build every domain candidate from the existing pool — the built-in allowlist plus the user's trusted mirrors — and SHALL never contact an origin outside it.

#### Scenario: A trusted mirror joins the pool
- **WHEN** the user adds a mirror with `zlib mirrors add`
- **THEN** the mirror is reported by `zlib doctor` and is eligible for automatic selection without any other registration

#### Scenario: No origin outside the pool is tried
- **WHEN** automatic selection runs against a pool of allowlisted hosts and user mirrors
- **THEN** no request is made to any other host

### Requirement: Selection is always automatic
The system SHALL choose the domain from the pool on every run, SHALL treat the domain saved in the session as a starting hint rather than a choice, and SHALL NOT read `ZLIB_DOMAIN` or a saved `domain_source` from any source.

#### Scenario: An exported domain is ignored
- **WHEN** `ZLIB_DOMAIN` is exported in the shell and the exported host stops answering
- **THEN** the command continues on another pool candidate and `zlib doctor` reports the selection as automatic

#### Scenario: A domain in `.env` is ignored
- **WHEN** an `.env` file holds a `ZLIB_DOMAIN` assignment
- **THEN** the selection does not read it, and that host is used only if it is a pool member chosen by the pool

#### Scenario: A remembered domain that stops answering is replaced
- **WHEN** the saved session domain stops answering on the first request of a run
- **THEN** the request moves to another candidate without the user editing a file or passing a flag

#### Scenario: A legacy session field has no effect
- **WHEN** `session.json` still contains `domain_source` with any value
- **THEN** the session loads, its `Domain` is used as the starting hint, and no command reads the field

### Requirement: Automatic selection is cheap and bounded
The system SHALL try the remembered domain first, without probing, when it is a pool member that is not demoted, and SHALL probe the pool concurrently only on a miss, within one probe timeout. It SHALL take a demoted candidate only when no unmarked candidate answered.

#### Scenario: A remembered domain is used without probing
- **WHEN** the session remembers a pool-selected domain that is not demoted
- **THEN** the command sends its first request to that domain and issues no probe request

#### Scenario: Nothing is known yet
- **WHEN** the session remembers no usable domain
- **THEN** the pool is probed concurrently and the first unmarked candidate that answers as the Z-Library EAPI in pool order becomes the domain for the command, with a marked answer used only when no unmarked candidate answered

#### Scenario: Every candidate fails the probe
- **WHEN** no pool domain answers as the Z-Library EAPI within the probe timeout
- **THEN** the command fails with the pool-exhausted error and the per-domain probe results

### Requirement: Signing in does not require a domain
The system SHALL sign in or import cookies without a domain argument by selecting a domain from the pool, and SHALL NOT stop with a missing-domain error or accept a domain flag.

#### Scenario: A plain login on a machine with no domain configured
- **WHEN** the user runs `zlib login` with no session and no domain configured
- **THEN** login selects a pool domain and proceeds to ask for credentials

#### Scenario: A remembered domain is used for login
- **WHEN** the session remembers a usable pool domain and the user runs `zlib login`
- **THEN** login sends its request to that domain without probing

#### Scenario: Login moves off a mirror that stops answering
- **WHEN** the selected mirror fails the login request with a transport error or an anti-bot answer
- **THEN** login retries on another pool candidate before it reports a failure

#### Scenario: Cookie import without a domain
- **WHEN** the user imports a cookie file without naming a domain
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
The system SHALL remember the domain a run actually used in the saved session, writing at most once per run, and SHALL NOT write a domain to any `.env` file.

#### Scenario: A rotated domain is remembered
- **WHEN** a command finishes on a domain different from the saved one
- **THEN** the next command starts on that domain without probing

#### Scenario: One write per run
- **WHEN** several requests in one run rotate to different domains
- **THEN** the session file is written at most once

#### Scenario: Selection never writes `.env`
- **WHEN** the pool chooses a domain and the run succeeds
- **THEN** no domain assignment is created or changed in any `.env` file

#### Scenario: A session without the deleted field still loads
- **WHEN** the session file was written by a version that recorded a domain source
- **THEN** it loads, the recorded domain is the starting hint, and the file is rewritten without the field on the next save

### Requirement: A mirror that failed a download is demoted
The system SHALL record a per-host mark after a download it saves to a file fails once the mirror has returned the file URL, SHALL keep the mark in `config.json` under `domain_failures` with at most `domainDemotionLimit` (32) hosts and no effect after `domainDemotionTTL` (24 hours), SHALL clear the mark when a download it saves to a file from that host succeeds, and SHALL only order a marked host after unmarked candidates, without removing it from the pool or making it ineligible.

#### Scenario: A failed download demotes the mirror
- **WHEN** a download fails after the mirror returned the file URL while another usable candidate is unmarked
- **THEN** the failed host carries a mark and the next download starts on the unmarked candidate

#### Scenario: A successful download clears the mark
- **WHEN** a download the client saves to a file from a marked host completes
- **THEN** the mark is gone and that host ranks with the unmarked candidates on the next selection

#### Scenario: A stream read after `OpenDownload` changes no mark
- **WHEN** a caller reads a body returned by `OpenDownload` and the read fails
- **THEN** no mark is recorded and no existing mark is cleared, because the client no longer holds the stream

#### Scenario: An old mark stops demoting
- **WHEN** a mark is older than 24 hours
- **THEN** the host is ordered as if it were unmarked

#### Scenario: A local write error does not demote
- **WHEN** a download fails while writing the file to disk, or the user cancels it
- **THEN** no host is marked

#### Scenario: The only candidate is still tried
- **WHEN** a marked host is the only candidate left, or the only pool member
- **THEN** the request or download is still sent to it

#### Scenario: Every candidate is marked
- **WHEN** every candidate carries a mark and the pool answers
- **THEN** selection and rotation proceed in the demoted order, and neither the exhausted-pool error nor the stopped-rotation error claims a domain was unreachable

#### Scenario: The mark never changes a probe verdict
- **WHEN** a marked host answers the probe as the Z-Library EAPI
- **THEN** `zlib doctor` reports it as healthy and selectable, and labels it as demoted after a failed download

#### Scenario: The store stays bounded
- **WHEN** marks are recorded for more than 32 hosts
- **THEN** `config.json` holds at most 32, with the oldest dropped first

### Requirement: Doctor explains the selection
The system SHALL report which domain the client would use and a reason each other candidate was not chosen, in the plain table and on the interactive page, SHALL name a candidate demoted after a failed download, and SHALL NOT describe any candidate as pinned.

#### Scenario: Automatic selection, in a pipe and in a terminal
- **WHEN** the user runs `zlib doctor`, once with output piped and once in a terminal
- **THEN** both the plain table and the interactive page name the selected domain and give each other candidate a reason such as unreachable, challenge, anti-bot protection, an HTTP status, not the Z-Library EAPI, demoted after a failed download, or reachable but not first

#### Scenario: A selected domain is reported as automatic
- **WHEN** the user runs `zlib doctor` with a saved session domain
- **THEN** the selection line reports the domain as chosen automatically, either remembered or the first healthy answer

#### Scenario: JSON output keeps its shape
- **WHEN** the user runs `zlib doctor --json`
- **THEN** it prints the same array of domain checks as before, with no wrapper object and no added element fields

### Requirement: Failures name the pool and the next step
The system SHALL report an exhausted pool only when no candidate answered at all, SHALL report a rotation that stopped early as a rotation that stopped early — with the number tried out of the pool size and the untried candidates — and SHALL NOT tell the user to set a domain by hand for a failure the pool could have fixed.

#### Scenario: The pool is exhausted
- **WHEN** no candidate answered a probe or a selection attempt
- **THEN** the error says the domain pool is exhausted, lists the probe results, and suggests `zlib doctor`

#### Scenario: Rotation stops before the pool is exhausted
- **WHEN** a request stops at the attempt cap or the retry budget while untried candidates remain
- **THEN** the error says how many candidates were tried out of how many, names the untried ones, and does not say the pool is exhausted

#### Scenario: A host outside the pool keeps the generic message
- **WHEN** a network failure names a host that is not a pool member, such as a CDN
- **THEN** the error stays generic and offers no domain advice
