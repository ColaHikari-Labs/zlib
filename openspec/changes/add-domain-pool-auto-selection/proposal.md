# Proposal: add-domain-pool-auto-selection

## Why

An earlier revision of this change shipped a pin layer next to automatic selection: `ZLIB_DOMAIN`, `ZLIB_DOMAIN_AUTO`, `zlib login --domain`, a `domain_source` marker in `session.json`, and an Automatic row on the settings domain page. That layer was cut deliberately. Two ways to choose a domain made every failure message, every `zlib doctor` line and every settings row explain which one won, and the pin gave the user a lever that could not fix the failure that matters: a mirror can pass the probe, be chosen, and then fail the download at `/eapi/book/.../file`. Downloads never rotate, so with a pin the user was stuck on that mirror and had to edit a file to escape. Automatic selection always wins now, and the pool learns: a mirror that failed a download is ordered after the ones that have not. The domain is still resolved once per process from `DefaultDomain` and the saved session (`internal/zlib/urls.go:9`, `internal/zlib/client.go:67`, `internal/cli/root.go:54-85`); what goes away is every other way to set it.

## What Changes

- Automatic selection is the only way a domain is chosen. `ZLIB_DOMAIN` is no longer read from the environment or either `.env` file, `ZLIB_DOMAIN_AUTO` no longer exists, and `zlib login --domain` and `zlib accounts add --domain` are removed.
- `DomainSource` is removed from `session.json` and from a saved account. A session or account file that still carries `domain_source` loads and its value is ignored.
- `resolveClientDomain`, `CurrentDefaultDomain`'s environment read, `EnvDomain`, `EnvDomainAuto`, and the `.env` domain reader and writer are deleted. `DefaultDomain` stays as the fallback for a client built without the CLI.
- A download that fails after the mirror returned the file URL records a per-host mark in `config.json`. The mark is bounded, stops demoting after 24 hours, and is cleared by a successful download from that host. A demoted mirror stays a candidate and stays selectable; it is only ordered after unmarked candidates and reported with its own reason.
- The settings domain page stops choosing a domain: no Automatic row, no manual selection. It lists the candidates and their probe health, and `zlib mirrors add` / `remove` stay as the way to change the pool.
- The client still rotates a failed EAPI request before the caller sees bytes, within the same attempt and time bounds, and still never restarts a download. `zlib doctor` still explains the selection; its wording no longer names a pin.
- `SetDefaultDomain` and `DefaultEAPIDomain` stay removed; they have no caller.

## Capabilities

### New Capabilities

- `domain-pool`: how the client chooses a Z-Library domain from the known pool, orders and demotes candidates after failed downloads, rotates a failed request before the caller sees bytes, and reports the choice and its reasons.

### Modified Capabilities

<!-- None: the project has no specs yet. -->

## Impact

- `internal/zlib/urls.go` — delete `EnvDomain`, `EnvDomainAuto` and the environment read in `CurrentDefaultDomain`; keep `DefaultDomain` and `TorDomain`.
- `internal/zlib/client.go` — remove the automatic/pin mode switch; keep the guarded `domain`; add the demotion lookup the ranker reads.
- `internal/zlib/domain_select.go` — demoted candidates rank after unmarked ones; remembered-first selection skips a demoted domain; a demoted reason is reported.
- `internal/zlib/domain_rotate.go` — `rankDomainCandidates` gains the demotion key; rotation itself is unchanged.
- `internal/zlib/download.go` — record a demotion when a download fails after the file URL; classify a response-body read error as `ErrDownloadFailed`, not as a local write error.
- `internal/zlib/eapi_book.go` — no hand-off: a mark is attributed to the client's domain at failure time, which inside one download call is the mirror that minted the file URL, because rotation happens before the link exists.
- `internal/config/config.go` — `domain_failures` (host → timestamp), bounded and pruned by `UpdateConfig`.
- `internal/config/session.go`, `internal/config/session_accounts.go` — delete `DomainSource`, its constants and `resolveDomainSource`.
- `internal/cli/root.go` — delete `resolveClientDomain`, the pin matching in `formatCLIError` and `networkFailure`, and `activePin`.
- `internal/cli/domain_run.go` — delete the pin types, `resolveDomain`, `domainPinFor`, `domainAutoEnabled`, `loginDomainChoice`, and the pin branches of the run and its settle step.
- `internal/cli/login.go`, `internal/cli/accounts.go` — remove the `--domain` flag and the `.env` write after login; sign in on the selected domain.
- `internal/cli/dotenv.go` — delete `persistDotEnvDomain`, `updateDotEnvDomainIfPresent`, `readDotEnvDomain`, `hasDotEnvDomain`, `replaceDotEnvDomain` and `dotEnvDomainLine`. `.env` keeps serving other keys.
- `internal/cli/settings_domains.go`, `internal/cli/settings_store.go`, `internal/cli/settings_model.go` — the domain page becomes status-only; the Automatic row and `useAutomatic` go.
- `internal/cli/doctor.go`, `internal/cli/domain.go` — drop the pin text and add the demoted reason.
- `internal/zlib/*_test.go`, `internal/cli/*_test.go` — replace pin coverage with always-automatic and demotion coverage.
- `docs/configuration.md`, `docs/troubleshooting.md`, `docs/eapi.md`, `docs/tui.md`, `docs/env.example` — remove every `ZLIB_DOMAIN`, `ZLIB_DOMAIN_AUTO` and `--domain` mention.
- `site/index.html`, `site/zh/index.html` — remove the manual domain-switch copy and regenerate the Chinese page.
