# 3. Find ranks free, fresh issues first, in one shared rule

Status: accepted, amended by [0004](0004-free-means-nobody-is-doing-the-work.md): `STALE-CLAIM`
and the `f` toggle are gone, and Find lists only `FREE` issues, so the ranking below reduces to
"newest opened first".

## Context

The point of `dibs find` and the TUI's Find tab is to hand you an issue nobody has taken yet.
Until v0.7 both sorted `FREE` before `STALE-CLAIM`, then by last activity. Last activity rewards
busy threads, not available ones: an old issue with a fresh comment ranked above an issue opened
this morning. Neither view showed when an issue was opened.

## Decision

- `find.Rank` is the only ranking rule: `FREE`, then `STALE-CLAIM`, then anything else; inside a
  verdict the most recently opened issue first; ties go to last activity, then repo and number.
  `find.Run` and `find.Retry` apply it before cutting to `--limit`, so the limit keeps the newest
  free issues.
- The TUI does not sort again. It shows the result of `find.Run` and `find.Retry` in order, so the
  CLI and the TUI cannot drift apart. The `f` toggle only filters.
- `find.NewFor` (7 days) and `find.IsNew` define "new". Both views show an `OPENED` age and the
  word `new`, so the marker reads without colour.

## Consequences

- `dibs find` prints a different order than before, and a new `OPENED` column. `--json` is
  unchanged apart from the order of `candidates` (`created` was already there).
- A week is a judgement call: long enough to see an issue before someone claims it, short enough
  that "new" still means "nobody has had time to take it". Changing it is one constant.
