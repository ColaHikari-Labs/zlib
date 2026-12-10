# Troubleshooting

[README](../README.md) · [Configuration](configuration.md)

## No available domains

```sh
zlib doctor
```

zlib picks a domain itself: a run starts on the remembered one and moves to
another pool member when it stops answering. `doctor` shows what that run would
do. Its `Selection:` line names the domain a request would use, what decided it
(remembered, or the first healthy answer) and a reason for every other
candidate.

When nothing answers, `doctor` exits with an error and `--json` prints `[]`. The
selection line then lists each domain with `unreachable`, `challenge`,
`anti-bot`, an HTTP status, or `not the Z-Library EAPI`. Check your network, or
retry through a proxy:

```sh
zlib doctor --proxy http://127.0.0.1:7890
```

If that works, add `ZLIB_PROXY=http://127.0.0.1:7890` to your
[global `.env`](configuration.md#create-or-edit-the-global-file) so other commands
use the same proxy. You do not need to pick a domain by hand: the next command
selects one from the pool.

HTTP 517, redirect loops and HTML challenge responses can indicate anti-bot
protection. The CLI does not solve browser challenges. If no domain works, try
another network route or retry later.

A run that stopped after three domains says `stopped rotating domains: tried 3 of
14 candidate domains`, names what it did not try, and does not claim the pool is
exhausted. Run `zlib doctor` to see which of the remaining domains answer.

## Login returns `Authorization failed`

Some accounts have been observed to receive this error from EAPI login while
an existing session still works for search and profile requests. It does not,
by itself, establish that your password is wrong.

Log in through your browser and export your own session cookies in Netscape/Mozilla
format. Import the file for the matching domain:

```sh
zlib login --cookies ./cookies.txt
```

Import accepts unexpired root-path cookies that match the domain the pool
selects; export them from that domain. Keep both the export and saved session
private.

If the service reports `Incorrect email or password`, recheck your credentials.
Use the interactive login prompt so shell quoting cannot alter the password.

## Commands fail after login succeeds

A domain that worked yesterday can fail today. zlib moves to another pool member
when a request fails with a transport error, anti-bot protection or a retryable
5xx answer, and remembers the domain that answered. When the pool has no more
candidates the command says so, and `zlib doctor` prints the selection line with
a reason per candidate.

A domain can also answer API requests and still fail the download. A failure
after the file link resolves records that mirror in `domain_failures` in
`config.json`; later runs try it after the mirrors that have not failed, and its
next successful download clears the mark. If a download keeps failing on one
mirror, this is why another command may already be using a different domain.

HTTP 503 can be temporary; a saved login does not guarantee that a domain
remains reachable.

## Not logged in or session expired

Commands exit with code 3 and say whether there is no session or the server
rejected the saved one (`session expired or was revoked`). Run `zlib login` in
your terminal: it selects a domain from the pool.
If password login is refused, use the [Cookie import procedure](#login-returns-authorization-failed).

Agents need access to the same user environment and session. See
[agent setup](agents.md#prepare-the-agents-environment) if the CLI works in your
terminal but fails inside an agent.

## Downloads fail

Use the complete `id:hash` reference from current search or history results.
Old short IDs from earlier HTML-based versions are not EAPI references.

Check `zlib profile` for the remaining daily quota and confirm that the download
directory exists and is writable. Downloads default to `ZLIB_DOWNLOAD_DIR` when
set, otherwise the current directory; `--dir` overrides both.

For interrupted connections and HTTP 502/503/504, the downloader retries up to
`ZLIB_DOWNLOAD_RETRIES` times (default `3`). If failures continue, check the domain
and network before retrying the download. For mail failures, see [Kindle delivery](kindle.md#if-delivery-fails).

## Missing command or flag

Run `zlib version` and `zlib --help`. Upgrade using your
[installation method](installation.md#verify-and-upgrade). Features documented on
a development branch may require building that branch from source.

For a bug report, include the version, OS, command and error message in an
[issue](https://github.com/heartleo/zlib/issues). Remove passwords, Cookie headers,
session files and signed download URLs from the report.
