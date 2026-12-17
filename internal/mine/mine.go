// SPDX-License-Identifier: Apache-2.0

// Package mine tells you where your open pull requests are stuck and who
// each one is waiting on.
package mine

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Aliexe-code/dibs/internal/github"
)

// NudgeAfter is how long a PR may wait on others before a ping is due.
const NudgeAfter = 7 * 24 * time.Hour

// Facts is everything Classify looks at for one PR. Run gathers it; Classify is pure.
type Facts struct {
	Author             string
	Draft              bool
	MergeableState     string   // GitHub mergeable_state: "clean","dirty","blocked","behind","unstable","unknown",...
	RequestedReviewers []string // "@login" for users, "@org/team" for teams
	Checks             []github.CheckState
	Reviews            []github.Review
	Activity           []Activity // comments, inline review comments, commits
	CreatedAt          time.Time
}

// Activity is one comment, inline review comment or commit on the PR.
type Activity struct {
	Login string
	Bot   bool
	At    time.Time
	Kind  string // "comment" | "review-comment" | "commit"
}

// Side is whose turn it is.
type Side string

// The possible values of Status.On.
const (
	OnYou         Side = "you"
	OnReviewers   Side = "reviewers"
	OnMaintainers Side = "maintainers"
	OnUnknown     Side = "unknown"
)

// Status says whose turn it is.
type Status struct {
	On     Side      `json:"on"`
	Reason string    `json:"reason"`
	Since  time.Time `json:"since"` // when the ball moved to the current side
	Nudge  bool      `json:"nudge"` // On is reviewers or maintainers and now-Since >= NudgeAfter
}

// Review states Classify cares about.
const (
	stateApproved  = "APPROVED"
	stateChanges   = "CHANGES_REQUESTED"
	stateDismissed = "DISMISSED"
	statePending   = "PENDING"
	stateCommented = "COMMENTED"
)

const maxCINames = 3

// Classify decides whose turn it is. It is pure: the first matching rule wins.
func Classify(f Facts, now time.Time) Status {
	authorAt := authorActivity(f)
	decisive := decisiveReviews(f)
	reviewerSide := func(on Side, reason string, since time.Time) Status {
		return Status{On: on, Reason: reason, Since: since, Nudge: now.Sub(since) >= NudgeAfter}
	}
	you := func(reason string, since time.Time) Status {
		return Status{On: OnYou, Reason: reason, Since: since}
	}

	// rule 1
	if f.Draft {
		return you("draft — mark it ready for review when done", authorAt)
	}
	// rule 2
	if failed := checkNames(f.Checks, github.CheckFail); len(failed) > 0 {
		return you("CI failing: "+listWithMore(failed), authorAt)
	}
	// rule 3
	if f.MergeableState == "dirty" {
		return you("merge conflict — rebase on the base branch", authorAt)
	}
	// rule 4
	var changers []string
	var changedAt time.Time
	for _, r := range decisive {
		if r.State == stateChanges && r.SubmittedAt.After(authorAt) {
			changers = append(changers, "@"+r.User.Login)
			if r.SubmittedAt.After(changedAt) {
				changedAt = r.SubmittedAt
			}
		}
	}
	if len(changers) > 0 {
		sort.Strings(changers)
		return you("changes requested by "+strings.Join(changers, ", "), changedAt)
	}
	// rule 5
	if login, at, ok := newestHuman(f); ok && at.After(authorAt) {
		return you("reply to @"+login, at)
	}
	// rule 6
	var approvedAt time.Time
	approvals := 0
	for _, r := range decisive {
		if r.State == stateApproved {
			approvals++
			if r.SubmittedAt.After(approvedAt) {
				approvedAt = r.SubmittedAt
			}
		}
	}
	if approvals > 0 {
		reason := "approved — waiting to merge"
		if len(checkNames(f.Checks, github.CheckPending)) > 0 {
			reason += "; CI pending"
		}
		return reviewerSide(OnMaintainers, reason, approvedAt)
	}
	// rule 7
	if len(f.RequestedReviewers) > 0 {
		names := append([]string(nil), f.RequestedReviewers...)
		sort.Strings(names)
		return reviewerSide(OnReviewers, "review requested from "+strings.Join(names, ", "), authorAt)
	}
	// rule 8
	reason := "waiting for a first review"
	for _, r := range f.Reviews {
		if humanReview(f, r) {
			reason = "waiting for review"
			break
		}
	}
	return reviewerSide(OnMaintainers, reason, authorAt)
}

// authorActivity is the latest turn the author took: their own activity and
// reviews, and every commit pushed to the PR. CreatedAt if there is none.
func authorActivity(f Facts) time.Time {
	var latest time.Time
	bump := func(t time.Time) {
		if t.After(latest) {
			latest = t
		}
	}
	for _, a := range f.Activity {
		if a.Kind == "commit" || strings.EqualFold(a.Login, f.Author) {
			bump(a.At)
		}
	}
	for _, r := range f.Reviews {
		if strings.EqualFold(r.User.Login, f.Author) {
			bump(r.SubmittedAt)
		}
	}
	if latest.IsZero() {
		return f.CreatedAt
	}
	return latest
}

// humanReview reports whether r is a submitted review by a human other than the author.
func humanReview(f Facts, r github.Review) bool {
	return r.State != statePending && !r.User.IsBot() && !strings.EqualFold(r.User.Login, f.Author)
}

// newestHuman finds the newest activity or COMMENTED review by a human who is
// not the author. Approvals and change requests are not something to reply
// to: rules 4 and 6 handle them.
func newestHuman(f Facts) (login string, at time.Time, ok bool) {
	for _, a := range f.Activity {
		if !a.Bot && !strings.EqualFold(a.Login, f.Author) && a.At.After(at) {
			login, at, ok = a.Login, a.At, true
		}
	}
	for _, r := range f.Reviews {
		if humanReview(f, r) && r.State == stateCommented && r.SubmittedAt.After(at) {
			login, at, ok = r.User.Login, r.SubmittedAt, true
		}
	}
	return login, at, ok
}

// decisiveReviews returns each non-author reviewer's latest APPROVED or
// CHANGES_REQUESTED review. A DISMISSED review cancels that reviewer's
// earlier decisive reviews.
func decisiveReviews(f Facts) []github.Review {
	sorted := append([]github.Review(nil), f.Reviews...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].SubmittedAt.Before(sorted[j].SubmittedAt) })
	latest := map[string]github.Review{}
	for _, r := range sorted {
		key := strings.ToLower(r.User.Login)
		if key == strings.ToLower(f.Author) {
			continue
		}
		switch r.State {
		case stateApproved, stateChanges:
			latest[key] = r
		case stateDismissed:
			delete(latest, key)
		}
	}
	out := make([]github.Review, 0, len(latest))
	for _, r := range latest {
		out = append(out, r)
	}
	return out
}

// checkNames returns the sorted names of the checks in the given state.
func checkNames(checks []github.CheckState, state string) []string {
	var names []string
	for _, c := range checks {
		if c.State == state {
			names = append(names, c.Name)
		}
	}
	sort.Strings(names)
	return names
}

// listWithMore joins at most maxCINames names, then "+N more".
func listWithMore(names []string) string {
	if len(names) <= maxCINames {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s +%d more", strings.Join(names[:maxCINames], ", "), len(names)-maxCINames)
}
