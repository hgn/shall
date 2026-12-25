package cli

import (
	"context"
	"errors"
	"slices"
	"strings"

	"shall/internal/gitx"
	"shall/internal/repo"
)

// validAt reports whether the commit holds a repository without errors, not
// counting partners that have not been fetched.
func validAt(ctx context.Context, git gitx.Repo, commit string) (bool, error) {
	snap, err := git.Tree(ctx, commit, scope...)
	if err != nil {
		return false, err
	}
	_, errs, _, err := repo.Load(snap)
	if err != nil {
		return false, err
	}
	return !slices.ContainsFunc(errs, func(f repo.Finding) bool {
		return f.Code != "remote-missing"
	}), nil
}

// refuseUnknownVersion stops before anything is done to a repository that a
// newer implementation may have written.
func refuseUnknownVersion(ctx context.Context, git gitx.Repo) error {
	worktree, err := repo.ReadDir(git.Dir)
	if err != nil {
		return err
	}
	head, err := git.Tree(ctx, "HEAD", repo.ConfigFile)
	if err != nil {
		return err
	}
	for _, snap := range []repo.Snapshot{worktree, head} {
		if _, _, err := repo.Decode(snap); errors.Is(err, repo.ErrSpecVersion) {
			return err
		}
	}
	return nil
}

// runRecover does not ask for shall.toml in the working tree, since its loss is
// one of the things to recover from. A valid commit has to exist before anything
// is touched.
func runRecover(ctx context.Context, in *invocation) (*result, error) {
	if err := in.wantArgs(0, 0, "recover [--discard]"); err != nil {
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
	unlock, err := git.Lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err := git.CheckPending(ctx); err != nil {
		return nil, err
	}
	if err := refuseUnknownVersion(ctx, git); err != nil {
		return nil, err
	}
	discard := in.has("--discard")
	changes, err := git.Changes(ctx, scope...)
	if err != nil {
		return nil, err
	}
	if len(changes) > 0 && !discard {
		return nil, failf("there are uncommitted changes, --discard throws them away:\n  %s",
			strings.Join(changes, "\n  "))
	}

	commits, err := git.FirstParents(ctx)
	if err != nil {
		return nil, err
	}
	target := -1
	for i, c := range commits {
		ok, err := validAt(ctx, git, c)
		// An old commit of an unknown version is not one to return to.
		if err != nil && !errors.Is(err, repo.ErrSpecVersion) {
			return nil, err
		}
		if ok {
			target = i
			break
		}
	}
	if target < 0 {
		return nil, failf("no commit holds a valid Shall repository, nothing was changed")
	}

	commit, takenBack := "", []string{}
	if target > 0 {
		if takenBack, err = git.Touching(ctx, commits[target], scope...); err != nil {
			return nil, err
		}
		commit, err = git.CommitFrom(ctx, commits[target], in.commitMessage(message), scope...)
		if err != nil {
			return nil, err
		}
	}
	// The commit is made before anything in the working tree is given up.
	if commit != "" || len(changes) > 0 {
		if err := git.Restore(context.WithoutCancel(ctx), discard, scope...); err != nil {
			return nil, failf("restore the working tree (new commit: %q): %v", commit, err)
		}
		// Git does not remove everything, for example not a nested repository.
		left, err := git.Changes(context.WithoutCancel(ctx), scope...)
		if err != nil {
			return nil, err
		}
		if len(left) > 0 {
			return nil, failf("restored, but Git cannot remove these, remove them by hand "+
				"(new commit: %q):\n  %s", commit, strings.Join(left, "\n  "))
		}
	}

	res := newResult()
	res.json["commit"] = commitValue(commit)
	res.json["restored"] = commits[target]
	res.json["taken-back"] = takenBack
	res.json["discarded"] = append([]string{}, changes...)
	for _, c := range changes {
		res.printf("discarded: %s\n", c)
	}
	if commit == "" {
		res.printf("the last commit is valid, nothing to commit\n")
		return res, nil
	}
	for _, c := range takenBack {
		line, err := git.Describe(ctx, c)
		if err != nil {
			return nil, err
		}
		res.printf("taken back: %s\n", line)
	}
	restored, err := git.Describe(ctx, commits[target])
	if err != nil {
		return nil, err
	}
	res.printf("restored: %s\n", restored)
	return res, nil
}
