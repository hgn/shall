package cli

import (
	"context"
	"slices"
	"strings"

	"github.com/hgn/shall/internal/gitx"
	"github.com/hgn/shall/internal/partner"
	"github.com/hgn/shall/internal/repo"
)

// stateRef names a state of the repository. The option that gives it says what
// kind it is, so that nothing is guessed, see
// e684e845-bb90-45a7-bc66-35cf8232c90d:
// de3141aba02857035e9c0343c88ddb24a5907a8eac2744d52b7b180fd2607164.
type stateRef struct {
	kind string // "snapshot", "commit", "branch" or "head"
	arg  string
}

// oneState returns the state that at most one of the options gives, nil if
// none does.
func (in *invocation) oneState(options ...string) (*stateRef, error) {
	var found *stateRef
	var names []string
	for _, o := range options {
		if v, ok := in.flag(o); ok {
			names = append(names, o)
			found = &stateRef{o[strings.LastIndexByte(o, '-')+1:], v}
		}
	}
	if len(names) > 1 {
		return nil, failf("%s cannot be combined", strings.Join(names, " and "))
	}
	return found, nil
}

// readState reads a state. now is only needed for a snapshot. The last result
// is how JSON names the state, a branch by its commit.
func (in *invocation) readState(ctx context.Context, git gitx.Repo, now repository,
	ref stateRef) (repository, map[string]string, error) {

	var none repository
	var commit string
	var err error
	switch ref.kind {
	case "snapshot":
		s, err := findSnapshot(now.r, ref.arg)
		if err != nil {
			return none, nil, err
		}
		then, err := in.at(ctx, now, s)
		return then, map[string]string{"snapshot": s.ID}, err
	case "branch":
		commit, err = branchCommit(ctx, git, ref.arg)
	case "commit":
		commit, err = givenCommit(ctx, git, ref.arg)
	default: // the one that is checked out
		commit, err = git.Resolve(ctx, "HEAD")
	}
	if err != nil {
		return none, nil, err
	}
	// See 12b0dbc7-7931-4308-800c-a749e91fdf5c:
	// 8149ea0a94ef5f4feb21ddf0370ad7982e27e91d4be79b56730d473be42ba1eb.
	snap, err := git.Tree(ctx, commit, repo.Files...)
	if err != nil {
		return none, nil, err
	}
	if snap[repo.ConfigFile] == nil {
		return none, nil, failf("commit %s contains no Shall repository, there is no %s",
			markCommit(ctx, git, commit), repo.ConfigFile)
	}
	store, err := partner.Open(ctx, git)
	if err != nil {
		return none, nil, err
	}
	r, errs, _, err := repo.Load(snap, store.Resolver(ctx))
	return repository{r, errs}, map[string]string{"commit": commit}, err
}

// givenCommit resolves what names a commit on the command line: its ID, which
// may be shortened.
func givenCommit(ctx context.Context, git gitx.Repo, id string) (string, error) {
	commits, err := git.CommitsByID(ctx, id)
	switch {
	case err != nil:
		return "", err
	case len(commits) == 1:
		return commits[0], nil
	case len(commits) > 1:
		return "", failf("ambiguous commit ID %q, it matches:\n  %s", id,
			strings.Join(commits, "\n  "))
	}
	return "", failf("unknown commit %q, a commit is given by its ID, a branch with the "+
		"option or argument for branches", id)
}

// branchCommit resolves the name of a branch: a local one, or one of the origin
// as fetched last, which may also be written origin/<name>. See
// 6ab403c0-2b7e-4257-b6d0-82e08889323a:
// 32a35a8a9d3052d01c2cf42a3ef5a732dbdbd1c1ef4e8acb82b8f4cbcdef70d9.
func branchCommit(ctx context.Context, git gitx.Repo, name string) (string, error) {
	var commits, lines []string
	add := func(what, commit string) {
		if commit != "" {
			commits = append(commits, commit)
			lines = append(lines, what+"  "+markCommit(ctx, git, commit))
		}
	}
	// HEAD and expressions such as main@{1} are no names of branches.
	valid := func(n string) bool {
		return n != "HEAD" && !strings.Contains(n, "@{") && git.ValidBranch(ctx, n)
	}
	if valid(name) {
		local, err := git.Ref(ctx, "refs/heads/"+name)
		if err != nil {
			return "", err
		}
		add("local "+name, local)
		short, _ := strings.CutPrefix(name, "origin/")
		for _, n := range slices.Compact([]string{name, short}) {
			if !valid(n) {
				continue
			}
			origin, err := tracked(ctx, git, n)
			if err != nil {
				return "", err
			}
			add(n+" of the origin", origin)
		}
	}
	switch {
	case len(commits) == 0:
		return "", failf("unknown branch %q", name)
	case len(slices.Compact(slices.Sorted(slices.Values(commits)))) > 1:
		return "", failf("ambiguous branch %q, it matches:\n  %s", name,
			strings.Join(lines, "\n  "))
	}
	return commits[0], nil
}
