# dibs

**Find open source issues that are actually free, and communities that welcome you.**

Labeled "good first issues" in popular projects often have three people working on them already.
`dibs` checks what the GitHub issue list doesn't show you: open PRs that only mention an issue,
claims buried in the comments, and whether a project actually merges outside contributions.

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

```sh
go install github.com/Aliexe-code/dibs/cmd/dibs@latest
```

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

| Verdict | What to do |
|---|---|
| `FREE` | Reproduce it, then comment with the root cause and your proposed fix |
| `CLAIMED` | Someone is on it: leave it, or offer specific help |
| `STALE-CLAIM` | The claimer went silent for 3+ weeks (`--stale-days`): ask politely |
| `HAS-OPEN-PR` | Review or test that PR instead of competing |
| `MAYBE-FIXED` | A linked PR was merged: check for backports or follow-ups |
| `TRACKING` | An umbrella issue: claim one specific sub-task |
| `CLOSED` | Pick another issue |

Both commands accept `--json` for scripting.

## Roadmap

- **v0.1**: `health`, `check`
- **v0.2**: `find` (free issues across repos), `watch` (be first on new issues), `who` (who to ask about a file)
- **v0.3**: `rules` (DCO/CLA/Prow detection), `mine` (your open PRs and who's waiting on whom), `flaky` (hunt flaky Go tests)
- **Later**: TUI, local cache, CV export, project recommendations

## Contributing

Issues and PRs are welcome. Please run `go vet ./... && go test -race ./...` before sending a PR.

## License

[Apache-2.0](LICENSE)
