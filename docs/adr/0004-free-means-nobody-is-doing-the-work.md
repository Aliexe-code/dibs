# 4. FREE means nobody is doing the work

Status: accepted (amends 0003)

## Context

Up to v0.8 a comment decided whether an issue was taken. "I'll take this" or `/assign` made an
issue `CLAIMED`, and after 21 silent days `STALE-CLAIM`. Find showed `FREE` and `STALE-CLAIM`
issues, and the `f` toggle hid `STALE-CLAIM`. At the same time a commit that referenced the issue
did not count at all.

That is backwards for the person using Find. A comment is talk: many "can I work on this?"
comments never lead to a pull request, and hiding those issues hides some of the best ones. A
commit, an assignee or a pull request is work, or a maintainer's decision, and those are what a
newcomer must not compete with.

## Decision

- An issue is `FREE` when nobody is doing the work. It is not free when any of these is true:
  - it is assigned to anyone: `CLAIMED`, however long the assignee has been silent;
  - an open pull request cross-references it, or a pull request is linked in the Development
    sidebar (more `connected` than `disconnected` timeline events): `HAS-OPEN-PR`;
  - a commit references it (a `referenced` timeline event with a `commit_id`): the new verdict
    `HAS-COMMIT`;
  - a merged pull request references it while it is still open: `MAYBE-FIXED`;
  - it is a tracking issue (`TRACKING`) or closed (`CLOSED`).
  The order of the checks is closed, tracking, open or linked PR, merged PR, assignee, commit.
- A comment alone never changes the verdict. Claim comments are still detected and kept in
  `Report.Claims` with `via: "comment"`, so `dibs check` and the TUI list them as "comment only",
  and Find shows a muted note (`claim comment 3d ago` in the CLI, `claim comment 3d` after the
  title in the TUI) when there is room. The note never hides an issue.
- `STALE-CLAIM` is removed. It only existed for silent comment claimers; with comments ignored and
  assignees always counted, it has nothing left to mean. `--stale-days` stays: it marks an
  assignment as stale in `dibs check` and changes the `CLAIMED` advice to "ask them politely".
- Find (`find.Run`, and so `dibs find`, `dibs watch`, `dibs flaky` and the TUI's Find and Watch
  tabs) keeps only `FREE` issues by default, ranked by `find.Rank` from ADR 0003: newest opened
  first. `find.Query.Want` still lets a library caller ask for other verdicts.
- `--free-only` is accepted everywhere it was and does nothing, so scripts and saved searches keep
  working; `formatQueryLine` no longer writes it. The TUI `f` toggle is removed.
- Scopes accept what people paste: `https://github.com/owner/repo`, `github.com/owner/repo.git`,
  a trailing slash or a deeper path such as `/issues`, `git@github.com:owner/repo.git`, and
  `https://github.com/owner` (`find.NormalizeScope`).

## Consequences

- Find shows more issues than before: everything that only has claim comments is back. Some of
  them have someone quietly working without a pull request yet; the note makes that visible, and
  the advice for `FREE` still says to comment with your analysis before starting.
- An assignee who disappeared keeps the issue hidden from Find. That matches how maintainers use
  assignment, and `dibs check` still tells you when to ask.
- `dibs check --json` and `dibs find --json` never contain `STALE-CLAIM`; reports gain `commits`
  and `sidebar_pr`. A script that filtered on `STALE-CLAIM` gets nothing back.
- `dibs watch` state files are keyed without the free-only flag, so an existing watch starts a
  new state file once; its first poll records the current free issues silently, as usual.
- A commit that only mentions an issue in passing hides it too. We accept that: a commit is the
  strongest signal that someone has started, and `dibs check` shows the commit to read.
