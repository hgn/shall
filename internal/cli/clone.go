package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hgn/shall/internal/gitx"
	"github.com/hgn/shall/internal/repo"
)

func runClone(ctx context.Context, in *invocation) (res *result, err error) {
	if err := in.wantArgs(1, 2, "clone <url> [<directory>]"); err != nil {
		return nil, err
	}
	url := in.args[0]
	if url == "" || strings.HasPrefix(url, "-") {
		return nil, failf("%q is not an address", url)
	}
	name := strings.TrimSuffix(strings.TrimSuffix(strings.TrimRight(url, "/"), "/.git"), ".git")
	name = path.Base(name[strings.LastIndexByte(name, ':')+1:])
	if len(in.args) == 2 {
		name = in.args[1]
	}
	if name == "" || name == "." || name == "/" || name == ".." {
		return nil, failf("cannot tell the directory from %q, give one", url)
	}
	dir := name
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(in.env.Dir, dir)
	}
	_, statErr := os.Lstat(dir)
	existed := !errors.Is(statErr, fs.ErrNotExist)
	if existed {
		if entries, err := os.ReadDir(dir); err != nil || len(entries) > 0 {
			return nil, failf("%s exists and is not an empty directory", dir)
		}
	}
	if err := (gitx.Repo{Dir: in.env.Dir}).Clone(ctx, url, dir); err != nil {
		return nil, err
	}
	// Only what was made here may be removed again.
	defer func() {
		if err != nil && !existed {
			err = errors.Join(err, os.RemoveAll(dir))
		}
	}()
	git, err := gitx.TopLevel(ctx, dir)
	if err != nil {
		return nil, err
	}
	branches, err := git.Refs(ctx, trackingRefs)
	if err != nil {
		return nil, err
	}
	// The origin may name a default branch it does not have.
	if !git.HasCommits(ctx) {
		if len(branches) != 1 {
			return nil, failf("the default branch of %s has no commit, and it is not clear "+
				"which other one is meant", url)
		}
		for branch := range branches {
			if err := git.Switch(ctx, branch, false); err != nil {
				return nil, err
			}
		}
	}
	if _, err := os.Stat(filepath.Join(git.Dir, repo.ConfigFile)); err != nil {
		return nil, failf("%s is not a Shall repository, there is no %s", url, repo.ConfigFile)
	}
	for _, branch := range slices.Sorted(maps.Keys(branches)) {
		if err := setTracked(ctx, git, branch, branches[branch]); err != nil {
			return nil, err
		}
	}
	s, err := in.sessionWithoutAuthor(ctx, git)
	if err != nil {
		return nil, err
	}
	head, err := git.Resolve(ctx, "HEAD")
	if err != nil {
		return nil, err
	}
	remotes, err := s.remotesOf(ctx, head)
	if err != nil {
		return nil, err
	}
	notices := s.fetchPartners(ctx, remotes)
	s.keepSnapshotPartners(ctx, head)
	r, errs, _, err := loadWorktree(ctx, git, true, false)
	if err != nil {
		return nil, err
	}
	in.installHooks(ctx, git)
	in.concern(errs, r.IDs()...)
	// The copy is kept even if something is wrong, it can be used for the repair.
	h, err := walkHistory(ctx, git, head, nil)
	if err != nil {
		return nil, fmt.Errorf("compare with the history: %w", err)
	}
	historyErrs, historyNotices := historyFindings(ctx, git, h)
	in.warnings = append(in.warnings, historyErrs...)
	notices = append(notices, historyNotices...)

	res = newResult()
	res.json["commit"] = head
	res.printf("cloned into %s, %s\n", dir,
		plural(len(r.Requirements), "requirement", "requirements"))
	addNotices(res, r, notices)
	return res, nil
}
