# Proposal

## Why

Every command talks to one Z-Library domain, resolved once per process from `ZLIB_DOMAIN`, the saved session, or `DefaultDomain` (`internal/zlib/urls.go:26-34`, `internal/zlib/client.go:50`). When that domain stops answering — a DNS failure, a DiamWall challenge, a 5xx — the command fails and the user has to find a working domain by hand and write it into `.env` or pass `zlib login --domain`. The pool of known domains already exists (`internal/zlib/domain_probe.go:65-77`), and `zlib doctor` already measures it, but nothing connects the measurement to the client. The cost is a dead CLI until the user reads an error message and edits a file.

## What Changes

- The domain pool becomes a live resource: when nothing is pinned, the client selects a domain from `KnownDomains()` automatically, preferring the domain that worked last.
- An `eapiRequest` that fails on transport, anti-bot protection, or a retryable 5xx is retried on the next pool candidate before any response reaches the caller, bounded in attempts and time. Downloads and any response already handed to the caller are never restarted on another domain.
- An explicit choice pins the domain: real `ZLIB_DOMAIN`, a `ZLIB_DOMAIN` line in `.env`, `zlib login --domain`, and picking a domain in `zlib config network domain` or settings are all respected and never auto-replaced. A pin and a pool choice are distinguished by a `domain_source` field in `session.json`.
- One action releases a config-dir file pin and a session pin: Automatic on the settings domain page clears the `ZLIB_DOMAIN` line from the config-dir `.env` and records the pool as the chooser. It does not edit a working-directory `.env`; `zlib doctor` names that file and the line to remove.
- `zlib login` no longer requires `--domain` or `ZLIB_DOMAIN`: with neither, it selects a pool domain. It stops writing `ZLIB_DOMAIN` to `.env`; the domain it used lives in the session.
- The chosen domain is remembered in `session.json` once per run, never over a pin, and never by rewriting `.env`.
- `ZLIB_DOMAIN_AUTO=0` turns the behaviour off, restoring one fixed domain per run.
- `zlib doctor` reports which domain the pool would pick and why the others lost, in a pipe and in a terminal; an empty pool says so, a rotation that stopped early says how many of the pool it tried and which it left, and a pin failure names the pin and what releases it, instead of telling the user to set `ZLIB_DOMAIN` by hand.
- `SetDefaultDomain` is removed; it has no production caller.

## Capabilities

### New Capabilities
- `domain-pool`: how the client chooses a Z-Library domain from the known pool, when an explicit choice pins it, when a failed request rotates, and how the choice and its reasons are reported.

### Modified Capabilities
<!-- None: the project has no specs yet. -->

## Impact

- `internal/zlib/urls.go` — remove `SetDefaultDomain` and `defaultDomainOverride`; add the `ZLIB_DOMAIN_AUTO` key; `CurrentDefaultDomain` keeps its env-or-default contract for the pinned case.
- `internal/zlib/domain_select.go` (new) — candidate ranking, remembered-domain-first selection, concurrent probe with a budget, pool-exhausted error.
- `internal/zlib/client.go` — guard `domain` with a mutex; carry the auto/pin state and the selection reason; `Domain()`/`SetDomain()` stay the public seam.
- `internal/zlib/eapi.go` — rotation loop inside `eapiRequest`; retryable-failure classification; drop `DefaultEAPIDomain` when the login missing-domain error goes.
- `internal/zlib/errors.go` — `ErrDomainPoolExhausted` (no candidate reachable) and `ErrDomainRotationStopped` (cap or budget), alongside `ErrNoDomain`.
- `internal/config/session.go` — `domain_source` (`user` or `pool`), backward compatible.
- `internal/cli/root.go` — `resolveClientDomain` distinguishes pin from auto; pool-aware error text at `:62` and `:126`, `networkFailure` at `:138-147`.
- `internal/cli/login.go` — select a domain when none is given; drop `reportPersistedDomain`; `--domain` records a pin.
- `internal/cli/dotenv.go` — auto selection has no write path; a login no longer writes `ZLIB_DOMAIN`.
- `internal/cli/doctor.go` — selection line and per-candidate reason.
- `internal/cli/settings_domains.go`, `internal/cli/settings_store.go`, `internal/cli/mirrors.go` — the Automatic row as the one unpin action, the pinned marker, and mirror wording.
- `internal/zlib/*_test.go`, `internal/cli/*_test.go` — selection, rotation, pin, persistence, doctor and error-text coverage.
- `docs/configuration.md`, `docs/troubleshooting.md`, `docs/env.example` — automatic behaviour, pinning, the new key; `site/index.html` if its doctor transcript goes stale.
