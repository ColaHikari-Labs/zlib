# Configuration

[README](../README.md) · [Troubleshooting](troubleshooting.md)

zlib reads settings in this order, with the first value taking precedence:

1. Process environment variables.
2. `.env` in the working directory.
3. `~/.config/zlib/.env`.

Use the global `.env` for settings you want in every terminal. On Windows, `~`
is your user profile directory, usually `C:\Users\<name>`.

## Settings

### Theme

Run `zlib theme` to open the theme list. Move with ↑/↓ to preview
search results, format colors, and download status. Enter saves;
Esc or Ctrl+C cancels. Wide terminals show the preview beside the list;
narrow terminals show it below. PgUp/PgDn and Home/End navigate the list.

The default theme is `catppuccin-mocha`. Legacy `auto` values are treated as unset.
`zlib theme <name>` sets a theme directly; without a terminal, `zlib theme` prints the current
theme. `ZLIB_THEME` overrides the preference saved in `~/.config/zlib/config.json`.

### Interactive setup

```sh
zlib config
zlib config network
zlib config network domain
zlib config network proxy
zlib config download
zlib config download directory
zlib config download retries
zlib config search
zlib config search extensions
zlib config kindle
zlib config kindle to
zlib config kindle from
zlib config kindle host
zlib config kindle port
zlib config kindle security
zlib config weread
zlib config weread account
zlib config weread proxy
zlib config metadata
zlib config metadata google-key
```

`zlib config` shows network, download, search, Kindle, WeRead and metadata settings together. The
subcommands open the same TUI at a specific section or field. Use arrow keys
or Tab to select, Enter to edit, and Esc to return to the selected setting.
The settings list keeps its controls and save feedback next to the fields;
it shows an override notice only when another source supplies the active value.
The domain page lists your mirrors first, then the built-in domains, available
ones at the top of each group, and marks the current one with `●`. Each row shows the result of the same EAPI probe as
`doctor`: Available, Available via another host, or Unavailable (`zlib doctor
--json` gives the reason); `r` checks again.
Enter saves an available domain. `a` adds a mirror and `d` removes the selected
one (see [Your own mirrors](#your-own-mirrors)).

Editors have Save, Cancel and Reset actions, reached with Tab. Enter in the
input saves the value. Reset clears the global value after you save; higher
priority environment settings still apply. Unsaved changes can be discarded
when returning to the parent page.
For Kindle, Reset clears an address or restores the default SMTP host or port.

- **Proxy:** enter a URL; Ctrl+T tests it without saving. The editor shows the full URL. Settings lists hide embedded credentials.
  Clearing the global proxy returns to existing environment proxy behavior.
- **Directory:** enter a path or use Browse (Ctrl+B). In the directory browser,
  Enter opens a directory and Space selects the current directory. Selection
  fills the editor; Save persists it. Directories must exist; relative paths
  are saved as absolute paths. Enter a drive path to switch Windows drives.
- **Settings with a short list of values** open a list instead of a text box:
  Retries, Lookup results, File name format, SMTP port and SMTP security. ↑/↓
  move, the current value is marked `(•)`, Enter chooses a row and Esc cancels.
  Where another value makes sense, the last row (`Other number…`, `Other port…`,
  `Custom pattern…`) opens the text box, with what it accepts and, for a file
  name pattern, a preview; Esc there returns to the list. Choosing the default
  row removes the saved value. SMTP security has no such row, since only
  `starttls`, `tls` or following the port are valid.
- **Retries:** choose 0, 1, 3 (the default), 5 or 10, or enter a non-negative
  integer. Zero disables retries.
- **Search formats:** choose formats from a checklist. Arrow keys move; Space
  toggles a format; Ctrl+A checks every format, or clears them all when every
  format is already checked. Enter saves (Ctrl+S too) and Esc cancels. Save with
  nothing checked to allow any format.
  New TUI searches and CLI searches use this default;
  the search form or explicit `--ext` / `--format` flags override it.
  Use `--ext ""` to search all formats for one CLI query.
- **WeRead account:** shows whether a WeRead login is saved. Enter opens the
  account page: log in by scanning a QR code with WeChat (without leaving
  settings), log in again, or log out after a confirmation.
- **WeRead proxy:** empty uses the system proxy (`HTTPS_PROXY`), `direct`
  connects without any proxy, or enter an `http`, `https`, `socks5` or
  `socks5h` URL. Ctrl+T checks that WeRead answers through the value, without
  logging in. `ZLIB_PROXY` never applies to WeRead.
- **Google Books key:** an optional API key for [metadata lookups](metadata.md).
  Without one, Google Books answers from a quota shared with other users, so a
  lookup often reports it as rate limited and relies on Open Library. A key
  gives you your own quota. Create one for the Books API in the Google Cloud
  console. The editor opens empty and masks what you type: the saved key is
  never shown, in the TUI or in `--json`, which prints `Configured (hidden)`.
  Enter on an empty box keeps the saved key; press Ctrl+R, then Enter, to remove
  it. The key is sent only to Google, in a request header, never in a URL.

Network, download, search and metadata changes are saved to `~/.config/zlib/.env`, preserving unrelated settings.
Kindle address and SMTP server settings are saved to `~/.config/zlib/kindle.json`.
The UI reports when process or working-directory settings override a saved
network or download value. It does not change login cookies. If the SMTP password
is missing when you send to Kindle in the TUI, a masked form saves it to the
global `.env` and sets `ZLIB_SMTP_PWD` for the running process. It is not stored
in `kindle.json` or shown in the settings list.

Without a terminal, these commands print a read-only summary. Add `--json` for
values, sources and saved preferences; proxy credentials are redacted.

```sh
zlib config --json
zlib config network proxy --json
```

| Variable | Purpose | Default |
| --- | --- | --- |
| `ZLIB_DOMAIN` | Pin the EAPI domain instead of letting the pool choose | Unset (automatic) |
| `ZLIB_DOMAIN_AUTO` | Set to `0`, `false`, `off` or `no` to keep the remembered domain and never rotate | On |
| `ZLIB_PROXY` | HTTP, HTTPS or SOCKS proxy URL for Z-Library, and for online metadata lookups and cover downloads (`zlib meta --fetch`, `/meta`) | Standard `HTTP_PROXY` / `HTTPS_PROXY` environment settings |
| `ZLIB_DOWNLOAD_DIR` | Download destination when `--dir` is omitted | Current directory |
| `ZLIB_SEARCH_EXTENSIONS` | Default TUI and CLI search extensions, separated by commas | Unset (any format) |
| `ZLIB_DOWNLOAD_RETRIES` | Retries for interrupted downloads and HTTP 502/503/504 | `3` |
| `ZLIB_THEME` | Override the saved terminal theme | Saved preference |
| `ZLIB_SMTP_PWD` | SMTP password for Kindle delivery | Unset |
| `ZLIB_WEREAD_PROXY` | WeRead proxy URL, or `direct` for no proxy | Standard `HTTPS_PROXY` environment settings |
| `ZLIB_GOOGLE_BOOKS_KEY` | Google Books API key for metadata lookups (20 to 128 letters, digits, `-` and `_`). Keep it private. `GOOGLE_BOOKS_API_KEY` is read as well when this one is empty; `zlib config metadata google-key` shows which name supplied the key but only saves and removes this one | Unset (shared quota) |
| `ZLIB_METADATA_SOURCES` | Metadata lookup sources, separated by commas: `openlibrary`, `google`, `goodreads`, `douban`, `weread`. `zlib config metadata sources` shows, sets and clears it, `zlib meta --fetch --source` overrides it for one run, and Ctrl+D on the `/meta` prepare page saves it. See [Goodreads](metadata.md#goodreads), [Douban](metadata.md#douban) and [WeRead](metadata.md#weread) | By book language: `douban` for a Chinese book, else `openlibrary`, plus `google` when a Google Books key is set. See [Default sources](metadata.md#default-sources) |
| `ZLIB_METADATA_RESULTS` | How many matches a metadata lookup lists for each source, a whole number from 1 to 50. `zlib config metadata results` shows, sets and clears it. See [Metadata](metadata.md) | `10` |
| `ZLIB_FILENAME_FORMAT` | The order of the title and the authors in a file name `zlib meta --rename` and the rename page give: `title-author` (`Dune - Frank Herbert.epub`), `author-title`, `title-paren` (`Dune (Frank Herbert).epub`), or a custom pattern such as `{title} [{authors}]`. `zlib config metadata filename` shows, sets and clears it; the rename page saves its choice with Ctrl+D. See [File name format](metadata.md#file-name-format) | `title-author` |
| `ZLIB_WEREAD_API_KEY` | WeRead agent gateway API key (the WeRead skill key) for the `weread` metadata source, 8 to 128 letters, digits, `-` and `_`. Not the WeRead login. `zlib config metadata weread-key` sets and removes it, hidden. Keep it private | Unset |

See [env.example](env.example) for sample values.

## Create or edit the global file

macOS / Linux:

```bash
mkdir -p ~/.config/zlib
touch ~/.config/zlib/.env
chmod 600 ~/.config/zlib/.env
${EDITOR:-nano} ~/.config/zlib/.env
```

Windows (PowerShell):

```powershell
$zlibConfigDir = Join-Path $env:USERPROFILE '.config\zlib'
New-Item -ItemType Directory -Force -Path $zlibConfigDir | Out-Null
$zlibEnvFile = Join-Path $zlibConfigDir '.env'
if (!(Test-Path -LiteralPath $zlibEnvFile)) {
    New-Item -ItemType File -Path $zlibEnvFile | Out-Null
}
notepad $zlibEnvFile
```

Enter one `KEY=value` per line. You can also enter `ZLIB_SMTP_PWD` in the masked
TUI prompt before sending to Kindle. The prompt writes it to this file for
future runs. Use an editor to set it before a non-interactive send.

## Domains and proxies

Z-Library moves between mirror domains, so zlib chooses one for you.

- **Remembered first.** A run starts on the domain saved with your session. The
  first successful run after a domain stops answering remembers the domain that
  answered, so later runs start there without probing.
- **The pool.** When nothing is remembered, or the remembered domain fails,
  zlib checks the built-in domains and your mirrors and uses the first one that
  answers as Z-Library. A request tries at most three domains, and each retry
  gets 10 seconds within a 20-second budget, so a dead mirror cannot stall a
  command.
- **One failure, one move.** A domain that failed earlier in the same run is not
  tried again. A rejected session, an exhausted download limit, a login failure
  and any 4xx answer are the server's verdict, not a broken mirror, so zlib
  stops and reports them instead of rotating.

To see what the pool would use and why every other domain lost, run:

```sh
zlib doctor
zlib domain          # the selection and the probe results as JSON
```

`zlib doctor` prints a `Selection:` line naming the domain a request would use,
what decided it, and a reason per candidate (`unreachable`, `challenge`,
`anti-bot`, `HTTP 503`, `not the Z-Library EAPI`, `reachable, not first`).

### Pinning a domain

Automatic selection covers the common case; a pin overrides it. Three things
pin a domain, in this order:

| Pin | How it is set | How it is released |
| --- | --- | --- |
| `ZLIB_DOMAIN` in the environment | Your shell, a service unit, a container | Unset it and start zlib with the variable gone |
| `ZLIB_DOMAIN` in an `.env` file | `./.env` or `~/.config/zlib/.env`, one assignment per file | Delete the line, or choose Automatic in the domain page |
| The saved login | `zlib login --domain URL`, or picking a domain in the settings domain page | Choose Automatic in the domain page |

A pinned domain is never rotated away from: if it fails, zlib reports that
domain and names the pin rather than answering from a domain you did not choose.
An assignment with an empty value pins nothing.

Domain pins live in the global `.env` for the settings page; the working
directory `.env` belongs to your project and zlib never rewrites it, so a pin
there has to be released by hand.

`ZLIB_DOMAIN_AUTO=0` (also `false`, `off` or `no`, in the environment or either
`.env`) turns automatic selection off: zlib stays on the remembered domain and
reports a failure instead of moving.

```sh
zlib doctor                  # which domain a run would use, and why
ZLIB_DOMAIN=https://z-lib.gd zlib search dune    # one run, pinned
zlib config                  # Settings / Domains: choose Automatic to unpin
```

Domains must be HTTPS origins on the built-in allowlist or on your own mirror
list. A pool domain is only used when it answers as the Z-Library EAPI on that
host; `zlib doctor` shows which of them are reachable from your network.

### Your own mirrors

Z-Library invites readers to host their own mirrors, and donors get personal
domains. zlib sends your login only to domains it trusts, so add such a mirror
before you use it:

```sh
zlib mirrors add libb.la         # checks the domain, then asks you to confirm
zlib mirrors                     # opens the domain page (lists mirrors off a terminal)
zlib mirrors list --json
zlib mirrors remove libb.la
```

`add` first checks that `https://<domain>/eapi/info/domains` answers as Z-Library
on that same host; a domain that redirects elsewhere is refused, so add its
target instead. It then shows what is at stake (your `remix_userid` and
`remix_userkey` go to that host) and asks you to confirm. Off a terminal, or with
`--json`, which never prompts, pass `--yes` after reviewing the domain. A mirror is trusted as that exact host only,
not its subdomains. Only HTTPS hosts on the default port are accepted.

Mirrors are stored as `user_mirrors` in `config.json` and join the pool as soon as
you trust them, so the next run may select one. Removing a mirror drops it from
the pool; a run that was using it moves to another domain. A failed check exits
with code 4; an unconfirmed `add` without `--yes` exits with code 2.

To test a proxy for one request:

```sh
zlib doctor --proxy http://127.0.0.1:7890
```

To use it for subsequent commands, add `ZLIB_PROXY=http://127.0.0.1:7890` to
the global `.env`. The doctor's `--proxy` flag affects only that check.

## Download settings

Add this line to the global `.env` to use an existing Downloads directory:

```dotenv
ZLIB_DOWNLOAD_DIR=~/Downloads
```

An explicit `--dir` overrides the setting; `--dir .` selects the current
directory for that invocation. Both forms expand a leading `~`, and neither
creates the destination directory.

## Saved files

These files live under `~/.config/zlib/`:

| File | Contents |
| --- | --- |
| `.env` | Environment settings and any secrets you add |
| `session.json` | Login cookies and domain |
| `config.json` | Theme and last successful login email |
| `kindle.json` | Kindle recipient, sender and SMTP server settings |
| `weread.json` | WeRead login tokens, device ID and nickname from `zlib weread login` |

Login does not save your password. Session cookies provide account access, so
keep `session.json` and exported Cookie files private. The Kindle configuration
file does not contain the SMTP password; the CLI reads it from `ZLIB_SMTP_PWD`.
`weread.json` grants access to your WeRead account; keep it private and remove it
with `zlib weread logout` or the WeRead account page. WeRead requests ignore
`ZLIB_PROXY`; set `ZLIB_WEREAD_PROXY` to route them.

### Multiple accounts

`session.json` holds one active account in its top-level `cookies`, `domain` and
`mode` fields, plus `label`, `email`, and an `accounts` list with every other
saved account. `zlib accounts list` shows the pool and `zlib accounts use`
changes the active account. Downloads choose an account that still has daily
quota and move to the next one when it runs out, so the file holds the cookies
of every account you added: keep it private.

Interactive downloads show the destination before starting. Choose **Skip** (the default) or press Esc to keep it. Choose **Change directory** to enter a path; Ctrl+B opens the directory browser, Enter opens a folder, and Space selects it. The change applies only to that download. Ctrl+C cancels. An explicit `--dir` or non-interactive execution skips this prompt. Without `--dir` or `ZLIB_DOWNLOAD_DIR`, downloads still use the working directory.
