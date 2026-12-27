package cli

import (
	"context"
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
	kind string // "snapshot", "commit" or "branch"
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
	default:
		if commit, err = git.Resolve(ctx, ref.arg); err != nil {
			err = failf("unknown or ambiguous commit %q", ref.arg)
		}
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

// branchCommit resolves the name of a local or remote-tracking branch, and
// nothing else.
func branchCommit(ctx context.Context, git gitx.Repo, name string) (string, error) {
	var found []string
	if git.ValidBranch(ctx, name) {
		for _, prefix := range []string{"refs/heads/", "refs/remotes/"} {
			id, err := git.Ref(ctx, prefix+name)
			if err != nil {
				return "", err
			}
			if id != "" {
				found = append(found, id)
			}
		}
	}
	switch len(found) {
	case 0:
		return "", failf("unknown branch %q", name)
	case 1:
		return found[0], nil
	}
	return "", failf("%q names a local and a remote-tracking branch", name)
}
