# Login and connection recovery

Use this reference after a login, session, domain or network error. Use CLI error
messages and exit status; keep session cookies and passwords out of tool output.

## Missing or expired session

Run `zlib doctor --json` to obtain available candidates. It neither logs in nor
changes the saved domain. Its JSON uses `status: "healthy"`; the human table
labels those entries `Available`. An empty array means no available candidate
was found on this network.

Ask the user to complete the interactive login in their own terminal with
`zlib login`; it signs in on the domain the pool selects, so no domain has to be
chosen or passed. Then resume with `zlib profile --json`. The CLI saves the
session and the domain that answered; the agent does not need to read
`session.json` or receive the password.

If login returns `Authorization failed`, explain that some accounts require
importing an existing browser session. The user can export their own Netscape
Cookie file from the domain the pool uses and run this locally:

```sh
zlib login --cookies ./cookies.txt
```

Keep the exported file on the user's machine. Do not ask for its contents in chat.
For `Incorrect email or password`, have the user recheck credentials in the
interactive prompt. Do not retry a refused login across every domain.

## Domain or network failure

Run `zlib doctor --json` once. If the user has supplied a proxy, test it with
`zlib doctor --proxy "proxy-url" --json`; avoid placing proxy credentials in a
command or chat. Do not suggest choosing a domain by hand: the pool selects one
on each run and remembers the domain that answered.

A domain outside the built-in list (a self-hosted or personal mirror) must be
trusted first, because zlib sends the login to it. Never run
`zlib mirrors add` or pass `--yes` on the user's behalf: ask the user to run
`zlib mirrors add <domain>` in their own terminal and confirm it there.
`zlib mirrors list --json` shows the trusted mirrors; `doctor` probes them too.

A run starts on the domain remembered from the last request, and moves to
another pool member when that domain fails. A mirror that answers API requests
but fails a download is ordered after the others on the next run until its next
successful download. There is no environment variable and no saved preference to
read or edit for this: `zlib doctor` reports the selection and the reason for
every other candidate.

If configuration needs editing, identify the applicable file and explain the
change. Read or edit only the needed assignment; never dump `.env` or session
contents. Preserve other settings. When no candidate works, report the failed
connectivity check and suggest checking the network or configured proxy.

## Missing command or JSON flag

Inspect `zlib version` and `zlib <command> --help`. Explain that the installed
binary needs an update if it lacks the requested command. Do not fall back to
HTML scraping, raw authenticated requests, or bare interactive commands.
Features in a development checkout may require building that checkout rather
than installing the latest published release.
