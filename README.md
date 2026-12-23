# dibs

Run `dibs` in a terminal to open the interactive TUI. Use the commands below for focused or scripted work.

**Find open source issues that are actually free, and communities that welcome you.**

Labeled "good first issues" in popular projects often have three people working on them already.
`dibs` checks what the GitHub issue list doesn't show you: open PRs that only mention an issue,
commits that already reference it, and whether a project actually merges outside contributions.

```console
$ dibs health etcd-io/bbolt prometheus/prometheus charmbracelet/bubbles
REPO                   SCORE  AUTHORS  ACCEPT  1ST REPLY  MERGE  EASY  STARS  LAST PUSH  RELEASE
etcd-io/bbolt          87     12       84%     0.8d       1.6d   0     9.9k   just now   v1.5.1 (9d ago)
prometheus/prometheus  90     29       51%     0.8d       1.8d   83    68.4k  just now   v3.17.0 (6d ago)
charmbracelet/bubbles  70     32       88%     2.7d       60.4d  0     9.1k   11d ago    v2.2.2 (27d ago)

$ dibs check https://github.com/etcd-io/bbolt/issues/1365
etcd-io/bbolt#1365  db: Open accepts a file truncated below meta.Pgid, then faults on the first page access
...
Linked PRs (1)
  #1366  open  lsytj0413  13h ago  db: reject a file truncated below the meta high-water mark

VERDICT  HAS-OPEN-PR
  Someone has an open PR. Review or test it instead of competing; if it has stalled for weeks, offer to continue it with credit.
```

## Install

There are no install scripts: dibs is installed with Homebrew, `go install`, or a release
archive, and it updates itself with `dibs upgrade` (see [Upgrade](#upgrade)).

### Quick install

With [Homebrew](https://brew.sh) (macOS and Linux):

```sh
brew install Aliexe-code/tap/dibs
```

Without Homebrew, download the archive for your OS and CPU (Linux, macOS or Windows; amd64 or
arm64) and `checksums.txt` from the [releases page](https://github.com/Aliexe-code/dibs/releases),
check the archive, and put the `dibs` binary somewhere on your `PATH`:

```sh
grep ' dibs_0.7.0_linux_amd64.tar.gz$' checksums.txt | sha256sum -c -   # shasum -a 256 -c - on macOS
tar -xzf dibs_0.7.0_linux_amd64.tar.gz dibs
mkdir -p ~/.local/bin && mv dibs ~/.local/bin/
```

On Windows the archive is a zip: unzip `dibs_0.7.0_windows_amd64.zip` and put `dibs.exe`
somewhere on your `PATH`, such as `%LOCALAPPDATA%\Programs\dibs`.

### Other ways

With Go 1.26 or newer:

```sh
go install github.com/Aliexe-code/dibs/cmd/dibs@latest
```

### Get started

1. Sign in with `gh auth login`, or set a token (see [Authentication](#authentication)).
2. Run `dibs doctor` to check the token, rate limits and terminal.
3. Run `dibs` in a terminal to open the TUI (or `dibs tui org:<owner> --label "good first issue"` to start with a search). Inside, press `s` on the Find tab to search somewhere else.

### Upgrade

`dibs upgrade` replaces the running binary with the latest release. It downloads the archive for
your OS and CPU, checks it against the release's `checksums.txt`, and puts it in place:

```sh
dibs upgrade
```

- `dibs upgrade --version v0.5.0` installs a specific release (`0.5.0` works too).
- `dibs upgrade --dir /usr/local/bin` installs somewhere else; writing there usually needs `sudo`.
- `dibs upgrade --check` only reports whether a newer release exists.

Right after a release is published its binaries take a minute or two to upload. If `dibs upgrade`
runs in that window it says the release has no download for your platform yet; run it again a few
minutes later.

Homebrew installs are upgraded with `brew upgrade dibs` (`dibs upgrade` refuses to overwrite them);
an install from `go install` is updated by running `go install
github.com/Aliexe-code/dibs/cmd/dibs@latest` again.

### Uninstall

With Homebrew: `brew uninstall dibs`. Otherwise delete the binary: `~/.local/bin/dibs` (or the
directory you gave `dibs upgrade --dir`) on macOS and Linux, `%LOCALAPPDATA%\Programs\dibs\dibs.exe`
on Windows if that is where you put it, or `$(go env GOPATH)/bin/dibs` if you used `go install`.
To remove cached data too, delete `~/.cache/dibs` (Linux), `~/Library/Caches/dibs` (macOS) or
`%LocalAppData%\dibs` (Windows).

### Build from source

You need Go 1.26 or newer.

```sh
git clone https://github.com/Aliexe-code/dibs
cd dibs
go install -ldflags "-X main.version=$(git describe --tags --always --dirty)" ./cmd/dibs
dibs version
```

`go install` puts the binary in `$(go env GOPATH)/bin` (usually `~/go/bin`), so make sure that
directory is on your `PATH`. The `-ldflags` part is optional: without it `dibs version` prints the
version Go derives from the checkout, or `dev`. To try a change without installing it, use
`go run ./cmd/dibs <command>`, or build to a path outside the repo with
`go build -o /tmp/dibs ./cmd/dibs`.

Then check your setup with `dibs doctor`: it reports the token, rate limits, cache and terminal.

## Authentication

`dibs` uses the first of: `$GITHUB_TOKEN`, `$GH_TOKEN`, or the token of a logged-in
[GitHub CLI](https://cli.github.com) (`gh auth login`). It works without a token, but GitHub
then allows only 60 requests per hour.

## Commands

### `dibs health <owner/repo>...`

How welcoming is a project to **outside** contributors? Computed from the PRs merged and closed
in the last 90 days (`--days N` to change). Repositories are checked concurrently.

| Column | Meaning |
|---|---|
| `SCORE` | 0–100 summary; higher is friendlier to outsiders |
| `AUTHORS` | distinct outside people who got PRs merged |
| `ACCEPT` | share of outside PRs that were merged rather than closed |
| `1ST REPLY` | median days until an outside PR got its first human response |
| `MERGE` | median days from opening an outside PR to merging it |
| `EASY` | open, unassigned `good first issue` / `help wanted` issues |

Rule of thumb: under 5 `AUTHORS` means the project is effectively closed to outsiders;
a `1ST REPLY` under 3 days is great, over 14 days is painful.

> Caveat: GitHub reports company staff who hide their org membership as `CONTRIBUTOR`,
> so company-run projects can look more open than they are.

### `dibs check <issue>`

Is this issue free to work on? `<issue>` can be a URL, `owner/repo#123`, or `owner/repo 123`.
An issue is `FREE` when nobody is doing the work: nobody is assigned, no pull request is open or
linked, no commit references it, and no merged fix exists.

| Verdict | Means | What to do |
|---|---|---|
| `FREE` | Nobody is assigned, no open or linked PR, no referencing commit, no merged fix | Reproduce it, then comment with the root cause and your proposed fix |
| `CLAIMED` | Assigned to someone | Leave it, or offer specific help; if the assignee has been silent for 3+ weeks (`--stale-days`), ask politely |
| `HAS-OPEN-PR` | An open PR references the issue, or a PR is linked in the Development sidebar | Review or test that PR instead of competing |
| `HAS-COMMIT` | A commit references the issue (`Fixes #12` or `#12` in a pushed commit) | Read the commit: someone has started, or landed, a fix |
| `MAYBE-FIXED` | A linked PR was merged but the issue is still open | Check for backports or follow-ups |
| `TRACKING` | An umbrella issue | Claim one specific sub-task |
| `CLOSED` | | Pick another issue |

A comment alone never makes an issue taken. "I'd like to work on this" or `/assign` without an
assignment, a PR or a commit is talk, not work: the issue stays `FREE`, and the comment is listed
under Claims as "comment only". `STALE-CLAIM` is gone since v0.9 (see
[ADR 0004](docs/adr/0004-free-means-nobody-is-doing-the-work.md)).

### `dibs find [flags] <scope>...`

List the open issues that are **actually free** across repos and orgs, newest opened first. Each
`<scope>` is `owner/repo`, `org:owner`, a bare `owner` (treated as `org:owner`), or a pasted
github.com URL of a repository or owner (`https://github.com/etcd-io/bbolt`). Only `FREE` issues
are listed: anything assigned, with an open or linked PR, referenced by a commit, already fixed by
a merged PR, or a tracking issue is hidden, using the same verdicts as `dibs check`. A claim
comment alone does not hide an issue; it shows as a note after the URL, for example
`(claim comment 3d ago)`, so you can see that someone spoke up.

```console
$ dibs find etcd-io/bbolt etcd-io --label "help wanted" --label "good first issue" --days 60 --limit 15
VERDICT  ISSUE               OPENED      ACTIVE   COMMENTS  LABELS                    TITLE
FREE     etcd-io/bbolt#42    2d ago new  2d ago   0         good first issue, bug +2  db: Open accepts a file truncated below meta.Pgid
  https://github.com/etcd-io/bbolt/issues/42
FREE     etcd-io/etcd#19310  40d ago     3d ago   4         help wanted, docs         clientv3: document the retry interceptor
  https://github.com/etcd-io/etcd/issues/19310  (claim comment 3d ago)
scanned 23 issues · kept 5 · dropped: HAS-OPEN-PR 9, CLAIMED 6, TRACKING 3 · errors 0
```

The list puts the issues you are most likely to get first: the most recently **opened** issue
first (ties go to the most recent activity, then repo and number). `OPENED` is how long ago
the issue was opened, and issues opened less than 7 days ago are marked `new`: a fresh issue is
the one nobody has had time to claim. `ACTIVE` is the last comment or event, and `COMMENTS` the
total comment count. `LABELS` puts the most useful labels first: good first issue, help wanted,
bug, feature, documentation, then the rest, whatever the spelling (`good-first-issue`,
`kind/bug`, `type: bug`). Labels are shown whole, `+2` counts the ones that did not fit, and
`-` means the issue has none. `--json` has them all, in GitHub's order. The TUI's Find tab uses
the same orders and the same 7-day rule.

Flags: `--label` (repeatable, OR-ed), `--text` (extra search terms), `--days N` (only issues
updated in the last N days), `--limit N` (default 20), `--stale-days N` (default 21; when an
assignment counts as stale in `dibs check`), `--json`, `--retry-failed N` (default 1),
`--max-requests N` (default 0, no cap). `--free-only` is still accepted and does nothing, so old
scripts and saved searches keep working.

When stderr is a terminal, `find` shows one updating progress line while it works, for example
`searched 2/3 scopes · checked 37/120 issues · 85 requests`, and clears it before printing the
results. Nothing is written to stderr when it is not a terminal.

An issue whose details cannot be fetched is not silently skipped. It is counted in `errors` and
listed under the summary with a short reason, and `--json` carries the same list in `failed`
(`repo`, `number`, `url`, `error`), sorted by repo and number:

```console
scanned 120 issues · kept 8 · dropped: CLAIMED 90, HAS-OPEN-PR 20 · errors 2
failed:
  etcd-io/etcd#12  GET /repos/etcd-io/etcd/issues/12/timeline: 502 Bad Gateway
  etcd-io/etcd#31  not found
```

`--retry-failed N` retries a failed detail fetch up to N more times, waiting 1s, 2s, 4s and so on
between attempts (`0` turns retries off). `--max-requests N` stops the scan cleanly once N API
requests were sent and prints what it has, marked `partial: request budget reached (K
unchecked)`; the issues it did not get to are counted as unchecked, not as failed. Requests
already in flight when the budget is reached may finish, so the total can overshoot slightly.

### `dibs watch [flags] <scope>...`

Keep polling and announce issues the moment they become **free**, so you see them in the
first hour, before anyone claims them. It uses the same scopes and verdicts as `dibs find`,
and remembers what it has already announced in a state file: an issue that stops being free
is forgotten, and is announced again if it becomes free later. On the very first run the
already-free issues are recorded silently as a baseline, unless `--all` is given. Use
`--once` for cron: one poll, announce what's new since the last run, exit.

```console
$ dibs watch etcd-io --label "help wanted" --interval 10m --notify
watching 1 scope(s) every 10m0s · state ~/.cache/dibs/watch-0123456789ab.json · Ctrl-C to stop
2026-12-16 09:30  FREE  etcd-io/bbolt#42  db: Open accepts a file truncated below meta.Pgid
  https://github.com/etcd-io/bbolt/issues/42
```

Each announcement starts with the issue's last activity time, like `find`'s ACTIVE column.

Flags: the shared find flags (`--label`, `--text`, `--days`, `--stale-days`),
plus `--interval` (default 10m, minimum 1m), `--once`, `--all`, `--notify` (desktop
notification per new issue), `--state PATH` (default: a per-query file under the user cache
directory), `--json` (one JSON object per new issue), `--retry-failed N` (default 1) and
`--max-requests N` (default 0, no cap; applies to each poll), and `--verbose`.

`--verbose` prints one line to stderr after every poll, for example
`poll 3: scanned 120 issues · kept 8 · dropped: CLAIMED 90 · errors 1 · 85 requests`, followed
by the failed issues in the same format as `find`. An issue that failed to load, or that a partial
poll did not reach, keeps its place in the state file, so it is not announced again once it loads.

`dibs watch` and the TUI's Watch tab share the state file, and a `<state>.lock` file next to it
keeps two polls from writing it at once. A running poll keeps the lock fresh; a lock left behind
by a watch that crashed or was killed is taken over after two minutes, so a later watch never
waits on it forever.

### `dibs who [flags] <owner/repo> <path>`

Who should you ask, or ping for review, about a file or directory? It combines the **declared
owners** of the path — CODEOWNERS, plus OWNERS `approvers:` and `reviewers:` walking up from the
path — with the people actually active on it: recent committers and reviewers of merged PRs that
touched it. People are scored by reviews and commits, with a bonus for declared owners, and up to
three people active in the last 90 days are suggested as reviewers.

`<path>` can also be given as a single GitHub blob/tree URL.

```console
$ dibs who etcd-io/bbolt internal/freelist
etcd-io/bbolt  internal/freelist

Owners
  @ahrtr  CODEOWNERS (.github/CODEOWNERS: /internal/)

People active on this path (last 365d)
  LOGIN   SCORE  REVIEWS  COMMITS  LAST ACTIVE  ROLES
  ahrtr   23     4        6        2d ago       owner

Suggested reviewers: @ahrtr, @tjungblu
```

Flags: `--days N` (look-back window for commits and reviews, default 365), `--prs N` (how many of
the most recent commits to trace to merged PRs for reviews, default 20), `--json`.

### `dibs rules [flags] <owner/repo | repo URL>`

What do you have to do so your PR isn't blocked on process? Run it before writing code. It
detects DCO sign-off, a CLA, Prow commands, commit-message style, the PR template, release
notes and the changelog from the repo's contribution files, its recent commits and the checks
and labels on its recent merged PRs. Each rule says what to **do** and shows its **evidence**.
Rules are **required** when a machine enforces them (a bot check, a config file, a label) and
**likely** when only docs or convention suggest them.

```console
$ dibs rules etcd-io/etcd
etcd-io/etcd  ·  read first: CONTRIBUTING.md

REQUIRED
  dco           Sign off every commit (DCO)
                do: git commit -s; fix old commits with git rebase --signoff <base>
                evidence: check "DCO" on 9/10 recent merged PRs; 30/30 recent commits signed off
LIKELY
  commit-style  Prefix the subject with the area, e.g. "server: fix nil lease"
                do: start the commit subject with the package or area you changed, then a colon: server: fix nil lease
                evidence: 27/30 recent commit subjects start with an area prefix
```

Flags: `--prs N` (how many recent merged PRs to sample for checks and labels, default 10), `--json`.

### `dibs mine [flags]`

Where are your open PRs stuck, and who are they waiting on? For each open PR it says whether the
ball is in **your** court and why (draft, CI failing, merge conflict, changes requested, or a
comment to reply to). If it is waiting on **reviewers** or **maintainers**, it says for how long
and flags a polite ping once that passes 7 days. It also lists PRs where someone requested
**your** review. PRs whose details could not be fetched go in a final `COULD NOT INSPECT` section.

```console
$ dibs mine
alice · 4 open PRs · 2 on you · 1 review requested from you

ON YOU
  etcd-io/bbolt#812           fix freelist leak on reopen    CI failing: DCO                3d
  kubernetes/kubernetes#1234  kubelet: retry probe           changes requested by @liggitt  1d
WAITING ON OTHERS
  prometheus/prometheus#99    tsdb: faster head compaction   review requested from @bwplotka  12d  ← ping?
  etcd-io/etcd#17001          server: trim lease logs        approved — waiting to merge      2d
REVIEW REQUESTED FROM YOU
  org/repo#5                  add retries                    by @bob                          updated 2d ago
```

Flags: `--user LOGIN` (default: the authenticated user), `--limit N` (own PRs to inspect, default 50,
at most 100), `--json`.

### `dibs tui [flags] [scope]...`

An interactive terminal UI built on [Bubble Tea](https://github.com/charmbracelet/bubbletea) v2.
It needs a real terminal (stdin and stdout); otherwise it prints
`dibs tui needs an interactive terminal` and exits 1. With a search on the command line
(`dibs tui etcd-io/bbolt`, or `--search NAME`) it opens on Find and searches at once; otherwise it
opens on My PRs, or on Find when there is no search yet. Four tabs:

1. **My PRs**: your open PRs, grouped like `dibs mine` (on you, then waiting on others, then
   could not inspect), with the reason first and the title last. `enter` opens the details.
   Rows appear as soon as the search returns and fill in as each PR is checked. To stay fast
   the tab uses a summary: it reads each PR's reviews and checks but not its comments and
   commits, so a reply newer than the last review can be missed. Opening a PR with `enter`
   reads that PR's full history and updates its status in the details and in the list
   (`R` there reads it again). `dibs mine` always reads the full history.
2. **Find**: only `FREE` issues, the same search and order as `dibs find`: newest opened first,
   with issues opened in the last 7 days marked `new`, and a muted `claim comment 2d` note after
   the title when someone said they would work on it (wide enough terminals). Give it scopes and
   the same flags: `dibs tui org:etcd-io --label "good first issue"`, or press `s` inside and
   type or paste a search, such as `etcd-io/bbolt` or `https://github.com/etcd-io/bbolt` (see
   [Searching from the TUI](#searching-from-the-tui)). It loads the first time you open it, and
   `R` searches again. When every issue is in one repo, the rows show `#1402` and leave the space
   to the title. `enter` shows the issue's `dibs check` report (verdict and advice, labels,
   claims, linked PRs), its description (the first 40 lines) and the last 3 comments by people;
   bot comments are left out. `c` re-checks it. While it loads, the tab shows "Checking 37/120…". If
   some issues could not be fetched, the footer says "N failed, press F to retry them"; `F`
   re-fetches only those issues and merges them into the list, showing its own progress count
   while it runs.

   A search checks 50 issues per scope at a time, because every issue costs two requests. The
   footer says how far it got, as in `27 free · checked 50 of 312 · n loads more`: press `n` to
   check the next 50 and add the free ones to the list. `R` starts again from the first 50.
3. **Review requests**: PRs waiting for your review. `enter` opens the link.
4. **Watch**: newly free issues for the current Find search. It polls every
   `--watch-interval` (minimum one minute); `R` polls immediately. The first poll
   records existing issues silently, and `a` shows all current issues. New issues
   stay marked until opened. Use `--notify` for desktop notifications and
   `--max-requests` to cap GitHub requests per poll.

From any row or detail view, `r` shows the repo's contribution rules (`dibs rules`) and `h` its
health (`dibs health`). Both scroll, are cached for the session, and `R` fetches them again.
`g` does the same for any issue or repo, not just the row you are on (see
[Going to an issue or repo](#going-to-an-issue-or-repo)).

```text
 dibs · alice · org:etcd-io --label "good first issue"
  1 My PRs · 2 Find · 3 Review requests · 4 Watch

  ISSUE                        TITLE                          LABELS                  OPENED  ACTIVE
▸ etcd-io/bbolt#1402           db: document the freelist sy…  good first issue +1   new   5h      5h
  etcd-io/etcd#19001           server: lease renewal can ra…  bug                   new   3d      1d
  etcd-io/raft#88              tracker: add a progress test   help wanted           new   6d      3d
  etcd-io/bbolt#1300           cmd: print page stats as JSON  help wanted                20d      9d
  kubernetes/kubernetes#99999  kubelet: stop leaking a goro…  good first issue +1       146d      2d

  etcd-io/bbolt#1402  db: document the freelist sync option

 5 free · checked 30 · hidden: 25 assigned
s search • enter details • o open • g go to • r rules • / filter • R refresh • ? help • q quit …
```

Every list has a header row naming its columns; it stays in place while the list scrolls and
lines up with the rows at any width. Rows cut long titles, so the selected row's reference and
full title (up to two lines) are shown under the list. On a narrow terminal, columns give way to the title in a
fixed order, and the header follows:

| Tab | Columns | Dropped first when narrow |
|---|---|---|
| My PRs | `STATUS` (on you, waiting, unknown), `PR`, `REASON`, `SINCE`, `PING` (a nudge is due), `TITLE` | `TITLE`, then `REASON` and `PR` are cut |
| Find | `ISSUE`, `TITLE`, `LABELS` (most useful first, `+2` for the rest), `OPENED` (with `new` under 7 days), `ACTIVE`, `COMMENTS` | `COMMENTS`, `ACTIVE`, then `LABELS` |
| Review requests | `PR`, `TITLE`, `AUTHOR`, `UPDATED` | `AUTHOR` |
| Watch | `NEW` (not opened yet), `VERDICT`, `ISSUE`, `FOUND`, `TITLE` | `TITLE` |

Find is ranked like `dibs find`: the newest opened issue first. It has no `VERDICT` column,
because every issue in it is `FREE`. Colour adds to the text and
never replaces it, and the palette has a light and a dark variant: verdicts are green (`FREE`),
amber (`MAYBE-FIXED`, `TRACKING`) or red, `new` and recent ages are teal while ages over 30 days are dimmed,
repositories are blue, and a comment count is dimmed at zero and amber from 10
up (a long thread is worth reading before you claim the issue). Labels are green (good first
issue, help wanted), red (bug, regression), blue (feature, enhancement), purple
(documentation) or dimmed (everything else).

| Key | Action |
|---|---|
| `1` `2` `3` `4`, `tab`, `shift+tab` | switch tabs |
| `↑` `↓` `j` `k` | move, or scroll a detail, rules or health view |
| `enter` | details (My PRs, Find, Watch) or open the link (Review requests) |
| `/` | filter the list; `enter` keeps the filter and shows how many rows match, `esc` clears it |
| `c` | re-check the issue on screen (issue details) |
| `r` / `h` | the repo's rules / health |
| `o` | open the selected link in the browser |
| `y` | copy the selected link (OSC 52, works over SSH in most terminals) |
| `s` | type a new search (Find, Watch); `enter` runs it, `tab` fills an example, `esc` cancels |
| `S` | save the current search under a name (Find) |
| `a` | toggle between newly free and all current free issues (Watch) |
| `g` | jump to an issue by URL or `owner/repo#123`, or a repo by URL or `owner/repo` |
| `↑` `↓` in the search prompt | pick a saved or recent search; `ctrl+d` makes it the default, `ctrl+x` deletes it |
| `R` | refresh what is on screen |
| `n` | check the next 50 issues of the search and add the free ones (Find, when there are more) |
| `F` | retry the Find issues that failed to load (Find, when some failed) |
| `?` | toggle full help (it lists only the keys that work on the current screen) |
| `esc`, `q` | go back one view (or close the filter); `q` on the top level and `ctrl+c` quit |

Flags: `--user LOGIN` (default: the authenticated user), `--limit N` (issues listed in Find,
default all of them; `n` stops once it is reached), `--search NAME` (run a saved search), `--watch-interval D` (Watch poll interval,
default 10m, minimum 1m), `--max-requests N` (cap GitHub requests per Find or Watch poll),
`--notify` (desktop notification for newly free Watch issues), and every `dibs find` flag:
`--label`, `--text`, `--days`, `--stale-days` (`--free-only` is accepted and does nothing). The terminal must be at least 60x15. Colours follow your terminal's light or
dark background and turn off with `NO_COLOR` or `TERM=dumb`. The design decision is recorded in
[docs/adr/0001-tui-on-bubble-tea.md](docs/adr/0001-tui-on-bubble-tea.md).

#### Searching from the TUI

`s` on the Find tab opens a one-line prompt. Type exactly what you would type after
`dibs find`, for example `org:etcd-io --label "good first issue" --days 30`. The line is parsed by
the same code as the command line, quoting included, and `--limit` works too. `enter` runs it
and `esc` cancels. If the line is wrong, the reason is shown under the prompt (for example
`flag provided but not defined: -nope`) and the text stays so you can fix it.

Under the prompt, saved searches are listed first, then the last 10 recent ones, which dibs
remembers on its own. `↑` and `↓` copy an entry into the prompt. `ctrl+d` makes a picked saved
search the default (or clears it again) and `ctrl+x` deletes the picked entry. `S` saves the
current search under a name; if it is already saved, the name is filled in. The Find tab's header
shows the current search, or its name when it is saved. `R` runs the current search again
without adding a recent entry.

When you start `dibs tui`, the Find search is the first of these that exists:

1. the scopes and flags on the command line,
2. `--search NAME`, which runs a saved search (an unknown name lists the saved ones),
3. your default saved search,
4. your most recent search,
5. otherwise the Find tab opens the search prompt with an example.

`--search` cannot be combined with scopes.

#### Going to an issue or repo

`g`, from any tab or view, opens a one-line "go to" prompt:

- an issue or PR URL, or `owner/repo#123`, opens the issue's details, the full
  `dibs check` report (verdict, advice, claims, linked PRs and recent comments);
- a GitHub repo URL, or `owner/repo`, opens the repo's contribution rules; `h`
  switches to its health, as from a row.

```text
go to  https://github.com/etcd-io/bbolt/issues/1400
go to  etcd-io/bbolt#1400
go to  https://github.com/etcd-io/bbolt
go to  etcd-io/bbolt
```

The input is trimmed, and a trailing `.git` or `/` is ignored. Anything else shows
the reason under the prompt and keeps the text so you can fix it. `enter` opens the
target, and `esc` cancels the prompt or, once open, returns to where you were.
Pasting a full URL works. The prompt remembers the last 10 targets: `↑` recalls the
newest first, `↓` walks back, and the history lasts for the session. Repo rules and
health opened with `g` share the session cache with `r` and `h`.

Saved and recent searches are kept in `dibs/config.json` under your user config directory:

| OS | File |
|---|---|
| Linux | `~/.config/dibs/config.json` (or under `$XDG_CONFIG_HOME`) |
| macOS | `~/Library/Application Support/dibs/config.json` |
| Windows | `%AppData%\dibs\config.json` |

```json
{
  "version": 1,
  "default": "gfi",
  "searches": [
    { "name": "gfi", "query": "org:etcd-io --label \"good first issue\"" },
    { "name": "prom", "query": "prometheus/prometheus --days 14" }
  ],
  "recent": [
    "org:kubernetes --label \"help wanted\""
  ]
}
```

It is plain JSON and safe to edit by hand while dibs is not running. dibs writes it atomically, so a
crash cannot leave half a file. A file dibs cannot read (a typo in the JSON, or a newer
`version`) is never overwritten: the TUI shows the error, searches still work for the session,
and nothing is saved until you fix the file.

### `dibs flaky [flags] <owner/repo | repo URL>`

A flaky test is a real bug that nobody has claimed, which makes it one of the best first
contributions in projects like etcd or Kubernetes. This lists the open flaky-test issues in a
repo that are **free to take**, with the Go test names pulled out of their titles. It searches by
the usual flaky labels (`flaky`, `kind/flake`, ...) and by title, merges the two, and uses the same
verdicts as `dibs find`: only `FREE` issues are listed.

```console
$ dibs flaky etcd-io/etcd
etcd-io/etcd · 2 open flaky-test issues free to take

ISSUE   VERDICT  AGE      TESTS                           TITLE
#19870  FREE     12d ago  TestMemberPromote               Flaky TestMemberPromote in integration
#19521  FREE     3mo ago  TestV3WatchRestoreSnapshotUns…  Flaky TestV3WatchRestoreSnapshotUnsync

scanned 31 issues · kept 2 · dropped: CLAIMED 20, HAS-OPEN-PR 7 · errors 0

reproduce locally: dibs flaky run -run 'TestMemberPromote|TestV3WatchRestoreSnapshotUnsync' ./...
```

An issue found by both searches is counted twice in `scanned`.

Flags: `--limit N` (default 20), `--json`. `--free-only` is accepted and does nothing.

### `dibs flaky run [flags] <packages...> [-- extra go test flags]`

Reproduce a flaky test: runs `go test` many times with the race detector and shuffled test
order (run it from the repo root), and reports the tests that fail only sometimes (`FLAKY`) or
every time (`BROKEN`), how many runs hit a data race, the output of each test's first failure, and
packages that failed to build, panicked or timed out. It replaces the `oss-flaky` shell script.
Packages go before `--`; everything after it is passed to `go test` unchanged. The exit code is 0
whether or not flakes are found.

```console
$ dibs flaky run --count 20 ./tests/... -- -cpu=1,4
running: go test -json -shuffle=on -count=20 -race -timeout 30m0s -cpu=1,4 ./tests/...
FAIL go.etcd.io/etcd/tests/v3/integration TestWatchRestore
FLAKY   TestWatchRestore  go.etcd.io/etcd/tests/v3/integration  failed 3/20  races 1
BROKEN  TestCompactAll    go.etcd.io/etcd/server/v3/mvcc        failed 20/20

--- TestWatchRestore (first failure)
        watch_test.go:120: timed out waiting for event
    --- FAIL: TestWatchRestore (0.50s)
PACKAGE go.etcd.io/etcd/raft: timeout
    panic: test timed out after 30m0s

1140 runs of 57 tests · 1 flaky · 1 broken · 1 package failure
```

At most 15 output lines are shown per test or package. When nothing fails it prints
`clean: no failures in N runs of M tests.`

Flags: `--count N` (runs per test, default 20), `--run REGEX`, `--race` (default true),
`--timeout D` (default 30m), `--json`.

### `dibs doctor [flags]`

Check that dibs can do its job before you debug anything else. It reports, one line each: whether
a token was found and where from (`$GITHUB_TOKEN`, `$GH_TOKEN` or `gh auth token`) and whether
GitHub accepts it, the token's scopes, the remaining REST, search and GraphQL rate limits and when
they reset, the cache, whether stdout is a terminal (`dibs tui` needs one), and the dibs and Go
versions. The token itself is never printed.

```console
$ dibs doctor
ok    token     from $GITHUB_TOKEN, logged in as octocat
ok    scopes    classic token, scopes: (none); every dibs command only reads public data, so none is required
ok    core      4990/5000 left, resets in 42m
ok    search    30/30 left, resets in 1m
ok    graphql   5000/5000 left, resets in 59m
ok    cache     no cache
ok    terminal  stdout is a terminal; TERM=xterm-256color; NO_COLOR unset
ok    version   dibs v0.5.0, built with go1.26.1
```

Each line starts with `ok`, `warn` or `fail`. A rate limit warns when under 10% is left and fails
at zero. Exit codes: 0 when nothing failed (warnings are fine), 1 when any check failed.

Flags: `--json`.

### `dibs cache info [--json]` and `dibs cache clear`

`dibs cache info` shows where the response cache lives, how many entries it holds and how big it
is. `dibs cache clear` deletes every entry and says how many it removed. See [Cache](#cache).

```console
$ dibs cache info
location  /home/alice/.cache/dibs/http
entries   412
size      9.3 MiB (limit 200.0 MiB)
```

### `dibs upgrade [flags]`

Replace the running binary with a release from GitHub, checked against the release's
`checksums.txt`. With no flags it installs the latest release over the binary you are running;
running it again later is how dibs updates itself.

```console
$ dibs upgrade
downloading dibs v0.5.0 (linux/amd64)
installed dibs v0.5.0 to /home/alice/.local/bin/dibs
```

Flags: `--version TAG` (install a specific release, such as `v0.5.0`), `--dir DIR` (install
elsewhere), `--check` (only report whether a newer release exists). A Homebrew install is left
alone: `dibs upgrade` says so and you run `brew upgrade dibs` instead. See [Upgrade](#upgrade).

All commands accept `--json` for scripting, and `--refresh` and `--no-cache` (see [Cache](#cache)).

## Cache

dibs keeps GitHub responses on disk between runs, so `watch`, `tui`, `rules`, `health` and `who`
spend less time and fewer API requests. It lives in `dibs/http` under your user cache directory
(`~/.cache/dibs/http` on Linux).

There are two kinds of data:

- **Issue data is always rechecked with GitHub.** Searches, issues, comments, timelines and pull
  requests are never served without asking first. dibs sends the stored `ETag`, and GitHub either
  answers "not modified" or sends the new data. A verdict is therefore never stale, and a "not
  modified" answer does not count against your core rate limit (searches still count against the
  search limit).
- **Slow repo data is reused for 24 hours.** Repo metadata, the contents of files such as
  CONTRIBUTING and workflow files, the latest release and the commit list used by `rules`,
  `health` and `who` rarely change, so they are not requested again within a day.

Flags that work on every command:

- `--refresh` asks GitHub again about everything, including data that would be reused for 24 hours.
  In `dibs tui`, `R` does the same.
- `--no-cache` neither reads nor writes the cache for that run.

The cache holds at most 200 MB; the oldest entries are removed first. Entries are kept per
GitHub account, so two logins never share data. Your token is never stored and never part of a
cache key. The directory is private to you (mode 0700) and so are the files (0600). A damaged
entry is treated as missing. `dibs doctor` reports the cache, and `dibs cache clear` empties it.

### `dibs preflight [flags] [path]`

Run local checks before opening a pull request. `preflight` verifies that the
path is a Git repository on a branch with an upstream and no uncommitted or
untracked changes. It does not contact GitHub.

```console
$ dibs preflight
repository  ok    /home/ali/src/project
worktree    ok    clean
branch      ok    feat/fix
upstream    ok    origin/feat/fix
```

Use `--json` for scripts and CI.

## Roadmap

- **v0.1**: `health`, `check`
- **v0.2**: `find` (done — free issues across repos), `watch` (done — be first on new issues), `who` (done — who to ask about a file)
- **v0.3**: `rules` (done — DCO/CLA/Prow detection), `mine` (done — your open PRs and who's waiting on whom), `flaky` (done — flaky-test issues to take, and local reproduction)
- **v0.4**: `tui` (done — your PRs, free issues, review requests, and rules/health drill-down)
- **v0.5**: `doctor` (done — token, rate limits, cache and terminal checks), response cache (done — `--refresh`, `--no-cache`, `dibs cache`), scan progress (done — progress line, named failures with retry, `--max-requests`)
- **v0.6**: search from the TUI with saved and recent queries (`config.json`, done), go to any issue or repo (`g`, done), Watch tab in the TUI (done), bare `dibs` opens the TUI (done), Homebrew tap (done)
- **v0.7**: `dibs upgrade` (done — self-update with checksum checks, replaces the install scripts), opt-in `preflight` (done — local checks before a PR), faster loading (done — My PRs rows appear at once and fill in, fewer requests, connection and response reuse)
- **v0.7.1, v0.7.2**: nothing waits forever (done — stale watch locks are taken over, a clear `dibs upgrade` message while release binaries upload, CI time limits), full PR history when you open a My PRs row (done), progress during an `F` retry (done)
- **v0.8**: Find puts free, fresh issues first (done — column headers on every TUI list, `FREE` then newest opened in both `dibs find` and the TUI, an `OPENED` column with a `new` marker under 7 days, a calm light and dark palette)
- **v0.9**: `FREE` means nobody is doing the work (done — an assignee, an open or linked PR, a referencing commit or a merged fix hides an issue; a claim comment alone no longer does and shows as a note; `STALE-CLAIM` and the `f` toggle are gone, `--free-only` is a no-op; paste `owner/repo` or a github.com URL as a scope)
- **v0.10**: labels you can read at a glance in Find (done — `LABELS` in `dibs find` and at 100 columns in the TUI, the most useful first, coloured by kind, `+2` for the rest; no `VERDICT` column in the Find tab)
- **v0.11**: easier triage in the TUI (done — titles second in Find, short `#n` references in a one-repo list, the full title of the selected row under every list, the description in the issue view, no bot comments, a search on the command line opens Find)
- **v0.12**: Find shows every free issue it checked and `n` loads more, a plain-language footer, the selected row highlighted (done)
- **Later**: CV export, project recommendations

## Contributing

Issues and PRs are welcome. Before sending a PR, run the same checks as CI:

```sh
gofmt -l .                      # must print nothing
go vet ./...
go test -race -count=1 ./...
```

The tests use fake GitHub servers and never touch the network, so they need no token. To see
coverage for one package, run `go test -cover ./internal/find`. The TUI has golden-file tests in
`internal/tui/testdata`; after an intended change to the screen, regenerate them with
`go test ./internal/tui -update` and review the diff.

To try a change against real GitHub without touching your own cache, point the cache at a scratch
directory (Linux; on macOS use `--no-cache` instead):

```sh
XDG_CACHE_HOME=/tmp/dibs-cache go run ./cmd/dibs find etcd-io/etcd --label "good first issue"
```

Releases (maintainers): push the tag and let the release workflow create the GitHub release
with its binaries; add the hand-written notes afterwards with `gh release edit <tag> --notes-file
<file>`. Creating the release by hand first makes it "latest" before its binaries exist, and
`dibs upgrade` fails for anyone who runs it in that window. CI jobs have time limits, and a newer
push cancels an older run, so a job stuck waiting for a runner cannot keep a branch pending forever.

Core packages use only the Go standard library. Charm (Bubble Tea, Bubbles, Lip Gloss) is allowed
only in `internal/tui` and `cmd/dibs/tui.go`, and a test enforces this
(see `docs/adr/0001-tui-on-bubble-tea.md`).

## License

[Apache-2.0](LICENSE)
