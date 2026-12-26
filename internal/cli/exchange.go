package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"shall/internal/gitx"
	"shall/internal/merge"
	"shall/internal/partner"
	"shall/internal/repo"
)

// Refs of the exchange. What has been fetched from the origin is recorded in
// refs of shall's own, so that a plain "git fetch" cannot hide that a history
// was rewritten. The usual tracking refs are kept up to date for Git.
const (
	incomingRefs  = "refs/shall/incoming/"
	originRefs    = "refs/shall/origin/"
	candidateRefs = "refs/shall/candidate/"
	trackingRefs  = "refs/remotes/origin/"
)

const (
	originKey    = "remote.origin.url"
	candidateKey = "shall.candidate" // another address, not yet taken over
)

// session is one command that exchanges states, while it holds the lock.
type session struct {
	in    *invocation
	git   gitx.Repo
	store *partner.Store
	// identity is taken once, so that the date of a decision in the log is that
	// of the merge commit.
	m mutation
}

func (in *invocation) session(ctx context.Context, git gitx.Repo) (*session, error) {
	s, err := in.sessionWithoutAuthor(ctx, git)
	if err != nil {
		return nil, err
	}
	return s, in.author(ctx, git, &s.m)
}

// sessionWithoutAuthor is for what makes no commit.
func (in *invocation) sessionWithoutAuthor(ctx context.Context, git gitx.Repo) (*session, error) {
	store, err := partner.Open(ctx, git)
	if err != nil {
		return nil, err
	}
	git.Unattended = !in.env.StdinTerminal || in.env.Getenv("SHALL_AGENT") != ""
	return &session{in: in, git: git, store: store}, nil
}

// tracked returns what was last fetched or sent for a branch of the origin.
func tracked(ctx context.Context, git gitx.Repo, branch string) (string, error) {
	id, err := git.Ref(ctx, originRefs+branch)
	if err != nil || id != "" {
		return id, err
	}
	return git.Ref(ctx, trackingRefs+branch)
}

func setTracked(ctx context.Context, git gitx.Repo, branch, commit string) error {
	if err := git.SetRef(ctx, originRefs+branch, commit); err != nil {
		return err
	}
	return git.SetRef(ctx, trackingRefs+branch, commit)
}

type unsent struct {
	Unsent   int `json:"unsent"`
	Unmerged int `json:"unmerged"`
}

// reminder counts what has not been exchanged, without using the network.
func reminder(ctx context.Context, git gitx.Repo) (*unsent, error) {
	url, err := git.Config(ctx, originKey)
	if err != nil || url == "" {
		return nil, err
	}
	branch, err := git.Branch(ctx)
	if err != nil || branch == "" {
		return nil, err
	}
	last, err := tracked(ctx, git, branch)
	if err != nil {
		return nil, err
	}
	var u unsent
	if last == "" {
		u.Unsent, err = git.Count(ctx, "HEAD", "--not", "--remotes=origin")
	} else if u.Unsent, err = git.Count(ctx, last+"..HEAD"); err == nil {
		u.Unmerged, err = git.Count(ctx, "HEAD.."+last)
	}
	if err != nil || u == (unsent{}) {
		return nil, err
	}
	return &u, nil
}

// fetched is what the first step brought from the origin.
type fetched struct {
	incoming  map[string]string // branch -> commit
	rewritten []string          // branches whose earlier state is kept
}

// fetchOrigin gets all branches of the origin. With accept, a rewritten history
// is taken over.
func (s *session) fetchOrigin(ctx context.Context, url string, accept bool) (*fetched, error) {
	if err := s.git.Fetch(ctx, url, "+refs/heads/*:"+incomingRefs+"*"); err != nil {
		return nil, failf("fetch from %s: %v", url, err)
	}
	incoming, err := s.git.Refs(ctx, incomingRefs)
	if err != nil {
		return nil, err
	}
	return &fetched{incoming: incoming}, nil
}

// track records the fetched branches.
func (s *session) track(ctx context.Context, f *fetched, accept bool) error {
	for _, branch := range slices.Sorted(maps.Keys(f.incoming)) {
		old, err := tracked(ctx, s.git, branch)
		if err != nil {
			return err
		}
		if old != "" && !accept {
			ok, err := s.git.IsAncestor(ctx, old, f.incoming[branch])
			if err != nil {
				return err
			}
			if !ok {
				f.rewritten = append(f.rewritten, branch)
				continue
			}
		}
		if err := setTracked(ctx, s.git, branch, f.incoming[branch]); err != nil {
			return err
		}
	}
	return nil
}

func rewrittenError(branches []string) error {
	return failf("the history of %s at the origin was rewritten, the earlier state is kept "+
		"(shall plumbing fetch --accept-rewritten takes over the new one)",
		strings.Join(branches, ", "))
}

// state is one commit, read and checked.
type state struct {
	side merge.Side
	errs []repo.Finding // not counting partners that are missing
	all  []repo.Finding
	ntcs []repo.Finding
}

func (s *session) read(ctx context.Context, commit string) (*state, error) {
	snap, err := s.git.Tree(ctx, commit, repo.Files...)
	if err != nil {
		return nil, err
	}
	r, errs, notices, err := repo.Load(snap, s.store.Resolver(ctx))
	if err != nil {
		return nil, err
	}
	st := &state{side: merge.Side{Files: snap, Repo: r}, all: errs, ntcs: notices}
	for _, f := range errs {
		if f.Code != "remote-missing" {
			st.errs = append(st.errs, f)
		}
	}
	return st, nil
}

// plan is how the current branch and another commit are to be combined.
type plan struct {
	s            *session
	head, theirs string
	mine, other  *state // other is nil if there is nothing to take over
	base         *state // set if both sides have commits of their own
}

// prepare reads both sides and decides whether a merge is needed. theirs is
// empty if there is nothing on the other side.
func (s *session) prepare(ctx context.Context, head, theirs, where string) (*plan, error) {
	p := &plan{s: s, head: head, theirs: theirs}
	var err error
	if p.mine, err = s.read(ctx, head); err != nil {
		return nil, err
	}
	if len(p.mine.errs) > 0 {
		return nil, &failure{message: "the repository is invalid, nothing was changed " +
			"(shall recover returns to the last valid state)", errors: p.mine.errs}
	}
	if theirs == "" {
		return p, nil
	}
	if ahead, err := s.git.IsAncestor(ctx, theirs, head); err != nil || ahead {
		return p, err
	}
	if p.other, err = s.read(ctx, theirs); err != nil {
		return nil, fmt.Errorf("%s: %w", where, err)
	}
	if len(p.other.errs) > 0 {
		return nil, &failure{message: "the state " + where + " is invalid, nothing was changed",
			errors: p.other.errs}
	}
	if behind, err := s.git.IsAncestor(ctx, head, theirs); err != nil || behind {
		return p, err
	}
	base, err := s.git.MergeBase(ctx, head, theirs)
	if err != nil {
		return nil, err
	}
	if base == "" {
		return nil, failf("there is no commit in common with the state %s", where)
	}
	p.base, err = s.read(ctx, base)
	return p, err
}

// combine merges the two sides with the decisions. Nothing is written.
func (s *session) combine(ctx context.Context, p *plan, decisions map[string]merge.Decision) (
	*merge.Result, error,
) {
	res, err := merge.Merge(merge.Input{
		Base: p.base.side, Mine: p.mine.side, Theirs: p.other.side, Decisions: decisions,
		Author: s.m.author, Agent: s.m.agent, Date: s.m.date,
		Newer: func(url, a, b string) string {
			copy := s.store.Repo(url)
			if ok, err := copy.IsAncestor(ctx, a, b); err == nil && ok {
				return b
			}
			if ok, err := copy.IsAncestor(ctx, b, a); err == nil && ok {
				return a
			}
			return ""
		},
		Needs: func(r repo.Remote, ids []string) bool { return s.store.Holds(ctx, r, ids) },
	})
	var declared *merge.Declaration
	if errors.As(err, &declared) {
		return nil, failf("the merge is not possible: %v", err)
	}
	return res, err
}

// commitMerge builds the merge commit and checks it. No branch is moved.
func (s *session) commitMerge(ctx context.Context, p *plan, res *merge.Result, message string) (
	string, *state, error,
) {
	tree, conflicted, err := s.git.MergeTree(ctx, p.head, p.theirs)
	if err != nil {
		return "", nil, err
	}
	// Requirements, configuration and index are merged by their meaning. Every
	// other file is up to Git.
	var other []string
	for _, f := range conflicted {
		if f != repo.ConfigFile && f != repo.IndexFile &&
			!strings.HasPrefix(f, repo.RequirementsDir+"/") {
			other = append(other, f)
		}
	}
	if len(other) > 0 {
		return "", nil, failf("both sides changed these files and Git cannot merge them, "+
			"change them on one side: %s", strings.Join(other, ", "))
	}
	tree, err = s.git.BuildTree(ctx, tree, res.Files,
		repo.ConfigFile, repo.IndexFile, repo.RequirementsDir)
	if err != nil {
		return "", nil, err
	}
	result, err := s.read(ctx, tree)
	if err != nil {
		return "", nil, err
	}
	if len(result.all) > 0 {
		return "", nil, &failure{message: "the result of the merge would be invalid, " +
			"nothing was changed", errors: result.all}
	}
	commit, err := s.git.CommitTree(ctx, tree, message+"\n", s.m.identity.Env(), p.head, p.theirs)
	return commit, result, err
}

// linkNotices returns the notices about links that start or end at a requirement
// that differs between the two states.
func linkNotices(before, after *state) []repo.Finding {
	changed := func(id string) bool {
		a, b := before.side.Repo.Requirements[id], after.side.Repo.Requirements[id]
		return b != nil && (a == nil || a.Log[len(a.Log)-1].ID != b.Log[len(b.Log)-1].ID)
	}
	var out []repo.Finding
	for _, n := range after.ntcs {
		if slices.ContainsFunc(n.IDs, changed) || changed(n.Target) {
			out = append(out, n)
		}
	}
	return out
}

// fetchPartners is the rest of the first step.
func (s *session) fetchPartners(ctx context.Context, remotes []repo.Remote) []repo.Finding {
	var out []repo.Finding
	seen := map[string]bool{}
	for _, st := range s.store.FetchAll(ctx, remotes) {
		n := repo.NewFinding("remote-rewritten", fmt.Sprintf(
			"the history of partner %q was rewritten, the earlier state is kept", st.Name))
		if st.Err != nil {
			n = repo.NewFinding("remote-unreachable",
				fmt.Sprintf("partner %q could not be fetched: %v", st.Name, st.Err))
		}
		if !seen[n.Message] {
			seen[n.Message] = true
			out = append(out, n)
		}
	}
	return out
}

// remotesOf reads the partners a commit declares, ignoring everything else.
func (s *session) remotesOf(ctx context.Context, commit string) ([]repo.Remote, error) {
	snap, err := s.git.Tree(ctx, commit, repo.ConfigFile)
	if err != nil {
		return nil, err
	}
	r, _, _, err := repo.Load(snap, nil)
	if err != nil {
		return nil, err
	}
	return r.Config.Remotes, nil
}
