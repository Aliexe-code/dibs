// SPDX-License-Identifier: Apache-2.0

// Package preflight checks a local Git repository before a pull request is opened.
package preflight

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
)

type Status string

const (
	OK   Status = "ok"
	Fail Status = "fail"
)

type Check struct {
	Name   string `json:"name"`
	Status Status `json:"status"`
	Detail string `json:"detail"`
}

type Report struct {
	Checks []Check `json:"checks"`
}

func (r Report) Failed() bool {
	for _, c := range r.Checks {
		if c.Status == Fail {
			return true
		}
	}
	return false
}

type Runner func(context.Context, string, ...string) (string, error)

func Run(ctx context.Context, dir string) Report {
	return run(ctx, dir, func(ctx context.Context, name string, args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Dir = dir
		out, err := cmd.Output()
		return strings.TrimSpace(string(out)), err
	})
}

func run(ctx context.Context, dir string, git Runner) Report {
	r := Report{}
	if out, err := git(ctx, "git", "rev-parse", "--show-toplevel"); err != nil {
		r.Checks = append(r.Checks, Check{"repository", Fail, fmt.Sprintf("%s is not a Git repository", dir)})
		return r
	} else {
		r.Checks = append(r.Checks, Check{"repository", OK, out})
	}
	if out, err := git(ctx, "git", "status", "--porcelain"); err != nil {
		r.Checks = append(r.Checks, Check{"worktree", Fail, "could not read Git status"})
	} else if out != "" {
		r.Checks = append(r.Checks, Check{"worktree", Fail, "uncommitted or untracked changes present"})
	} else {
		r.Checks = append(r.Checks, Check{"worktree", OK, "clean"})
	}
	if out, err := git(ctx, "git", "branch", "--show-current"); err != nil || out == "" {
		r.Checks = append(r.Checks, Check{"branch", Fail, "detached HEAD"})
	} else {
		r.Checks = append(r.Checks, Check{"branch", OK, out})
	}
	if out, err := git(ctx, "git", "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}"); err != nil || out == "" {
		r.Checks = append(r.Checks, Check{"upstream", Fail, "current branch has no upstream"})
	} else {
		r.Checks = append(r.Checks, Check{"upstream", OK, out})
	}
	return r
}
