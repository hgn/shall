package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/hgn/shall/internal/gitx"
	"github.com/hgn/shall/internal/partner"
	"github.com/hgn/shall/internal/repo"
)

// validAt reports whether the commit holds a repository without errors, not
// counting partners that have not been fetched.
func validAt(ctx context.Context, git gitx.Repo, commit string,
	partners repo.Resolver) (bool, error) {
	snap, err := git.Tree(ctx, commit, scope...)
	if err != nil {
		return false, err
	}
	_, errs, _, err := repo.Load(snap, partners)
	// A version this implementation does not know is not one to return to.
	if errors.Is(err, repo.ErrSpecVersion) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !slices.ContainsFunc(errs, func(f repo.Finding) bool {
		return f.Code != "remote-missing"
	}), nil
}

// validTarget returns the position of the newest commit without errors.
func validTarget(ctx context.Context, git gitx.Repo, commits []string) (int, error) {
	store, err := partner.Open(ctx, git)
	if err != nil {
		return 0, err
	}
	partners := store.Resolver(ctx)
	for i, c := range commits {
		ok, err := validAt(ctx, git, c, partners)
		if err != nil {
			return 0, err
		}
		if ok {
			return i, nil
		}
	}
	return 0, failf("no commit holds a valid Shall repository, nothing was changed")
}

// describe names a commit by its short hash and subject.
func describe(ctx context.Context, git gitx.Repo, commit string) (string, error) {
	subject, err := git.Subject(ctx, commit)
	if err != nil {
		return "", err
	}
	return markCommit(ctx, git, commit) + " " + subject, nil
}

// soundTarget returns the position of the newest sound commit of 7.1.
func soundTarget(ctx context.Context, git gitx.Repo, commits []string) (int, bool, error) {
	h, err := walkHistory(ctx, git, commits[0], nil)
	if err != nil {
		return 0, false, err
	}
	for i, id := range commits {
		c := h.Commits[id]
		if c == nil {
			break // the history is cut off here
		}
		if !c.Sound {
			continue
		}
		// Entries of a merged line that the first parents do not have would be
		// gone, and the new commit would not be sound either.
		if lost := h.LostBy(c); i > 0 && len(lost) > 0 {
			var lines []string
			for _, l := range lost {
				lines = append(lines, describeLost(h, l))
			}
			return 0, false, failf("returning to %s would not make the history sound, "+
				"nothing was changed, the lines have to be merged:\n  %s",
				markCommit(ctx, git, id), strings.Join(lines, "\n  "))
		}
		return i, h.Incomplete, nil
	}
	return 0, false, failf("no sound commit was found, nothing was changed")
}

// runRecover does not ask for shall.toml in the working tree, since its loss is
// one of the things to recover from. A valid commit has to exist before anything
// is touched.
func runRecover(ctx context.Context, in *invocation) (*result, error) {
	if err := in.wantArgs(0, 0, "recover [--history] [--discard] [--dry-run]"); err != nil {
		return nil, err
	}
	message, err := in.message(false)
	if err != nil {
		return nil, err
	}
	git, err := gitx.TopLevel(ctx, in.env.Dir)
	if err != nil {
		return nil, failf("not a Shall repository: %v", err)
	}
	if !git.HasCommits(ctx) {
		return nil, failf("not a Shall repository, there are no commits")
	}
	unlock, err := in.lock(ctx, git)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err := git.CheckPending(ctx); err != nil {
		return nil, err
	}
	// An old tool must not take back the work of a newer one.
	head, err := git.Tree(ctx, "HEAD", repo.ConfigFile)
	if err != nil {
		return nil, err
	}
	if _, _, _, err := repo.Load(head, nil); errors.Is(err, repo.ErrSpecVersion) {
		return nil, fmt.Errorf("the current commit: %w", err)
	}
	discard, dryRun := in.has("--discard"), in.has("--dry-run")
	changes, err := git.Changes(ctx, scope...)
	if err != nil {
		return nil, err
	}
	if len(changes) > 0 && !discard {
		return nil, failf("there are uncommitted changes, --discard throws them away:\n  %s",
			changeList(changes))
	}

	commits, err := git.FirstParents(ctx)
	if err != nil {
		return nil, err
	}
	var target int
	incomplete := false
	if in.has("--history") {
		target, incomplete, err = soundTarget(ctx, git, commits)
	} else {
		target, err = validTarget(ctx, git, commits)
	}
	if err != nil {
		return nil, err
	}

	// Without the older states the verdict can be wrong, and a commit made on it
	// could bring back exactly what --history is meant to take out.
	if incomplete && target > 0 && !dryRun {
		return nil, failf("the history is cut off, so a forged state may look sound, nothing " +
			"was changed; fetch the whole history first (git fetch --unshallow)")
	}

	takenBack := []string{}
	if target > 0 {
		if takenBack, err = git.Touching(ctx, commits[target], scope...); err != nil {
			return nil, err
		}
	}
	commit := ""
	if !dryRun {
		// The commit is made before anything in the working tree is given up.
		if target > 0 {
			commit, err = git.CommitFrom(ctx, commits[target], in.commitMessage(message), scope...)
			if err != nil {
				return nil, err
			}
		}
		if target > 0 || len(changes) > 0 {
			if err := restore(context.WithoutCancel(ctx), git, discard, commit); err != nil {
				return nil, err
			}
		}
	}

	res := newResult()
	res.remind = true
	if incomplete {
		n := newFinding("history-incomplete",
			"the history is cut off, only what is there was compared")
		res.json["notices"] = []repo.Finding{n}
		res.printf("notice: %s  %s\n", n.Code, n.Message)
	}
	res.json["commit"] = commitValue(commit)
	res.json["restored"] = commits[target]
	res.json["taken-back"] = takenBack
	// Only the files, see f4ed3f16-0855-4c2e-8044-86b1be1e0d0c:
	// 5226118a454728e8feca16efbfb00ebb3bfaa0eff1cf568ca0cb87cf6a40e0d7.
	discarded := []string{}
	for _, c := range changes {
		discarded = append(discarded, c.Path)
	}
	slices.Sort(discarded)
	discarded = slices.Compact(discarded)
	res.json["discarded"] = discarded
	would := ""
	if dryRun {
		would = "would be "
	}
	for _, c := range discarded {
		res.printf("%sdiscarded: %s\n", would, c)
	}
	if target == 0 {
		res.printf("the last commit is valid, nothing to commit\n")
		return res, nil
	}
	for _, c := range takenBack {
		line, err := describe(ctx, git, c)
		if err != nil {
			return nil, err
		}
		res.printf("%staken back: %s\n", would, line)
	}
	restored, err := describe(ctx, git, commits[target])
	if err != nil {
		return nil, err
	}
	res.printf("%srestored: %s\n", would, restored)
	return res, nil
}

// restore brings the working tree to the new HEAD and names what Git left.
func restore(ctx context.Context, git gitx.Repo, discard bool, commit string) error {
	if err := git.Restore(ctx, discard, scope...); err != nil {
		return failf("restore the working tree (new commit: %q): %v", commit, err)
	}
	// Git does not remove everything, for example not a nested repository.
	left, err := git.Changes(ctx, scope...)
	if err != nil {
		return err
	}
	if len(left) > 0 {
		return failf("restored, but Git cannot remove these, remove them by hand "+
			"(new commit: %q):\n  %s", commit, changeList(left))
	}
	return nil
}
