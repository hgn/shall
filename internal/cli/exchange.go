package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hgn/shall/internal/gitx"
	"github.com/hgn/shall/internal/merge"
	"github.com/hgn/shall/internal/partner"
	"github.com/hgn/shall/internal/repo"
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

// latest returns the commit of a branch of the origin, whether shall or Git
// fetched it: the one that descends from the other, else that of shall. See
// ptvmgkwgjvqyjnqp:
// f4de2c77bc68ccd80356e4c42366974259a62a2110966a09f092db4194b2d584.
func latest(ctx context.Context, git gitx.Repo, branch string) (string, error) {
	ours, err := git.Ref(ctx, originRefs+branch)
	if err != nil {
		return "", err
	}
	theirs, err := git.Ref(ctx, trackingRefs+branch)
	switch {
	case err != nil:
		return "", err
	case ours == "":
		return theirs, nil
	case theirs == "" || theirs == ours:
		return ours, nil
	}
	newer, err := git.IsAncestor(ctx, ours, theirs)
	if newer {
		return theirs, err
	}
	return ours, err
}

// tracked returns what shall last fetched or sent for a branch of the origin,
// and what Git fetched if shall never did.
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
	last, err := latest(ctx, git, branch)
	if err != nil {
		return nil, err
	}
	// What is in any branch of the origin has been sent, see
	// qqqtnwttmyntxnvq:
	// 156123d2e8a7227363d02780e0a71fb9c3f02ef0b3ee40d5d78bd99c9402a0e4.
	var u unsent
	u.Unsent, err = git.Count(ctx, "HEAD", "--not", "--glob="+originRefs+"*", "--remotes=origin")
	if err == nil && last != "" {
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

// fetchOrigin gets all branches of the origin.
func (s *session) fetchOrigin(ctx context.Context, url string) (*fetched, error) {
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
func (s *session) track(ctx context.Context, f *fetched) error {
	for _, branch := range slices.Sorted(maps.Keys(f.incoming)) {
		old, err := tracked(ctx, s.git, branch)
		if err != nil {
			return err
		}
		if old != "" {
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
	return failf("the history of %s at the origin was rewritten, which is not supported, "+
		"the earlier state is kept",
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
func (s *session) combine(ctx context.Context, p *plan, decisions decided) (
	*merge.Result, error,
) {
	res, err := merge.Merge(merge.Input{
		Base: p.base.side, Mine: p.mine.side, Theirs: p.other.side,
		Decisions: decisions.requirements, TermDecisions: decisions.terms,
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
			!strings.HasPrefix(f, repo.RequirementsDir+"/") &&
			!strings.HasPrefix(f, repo.SnapshotsDir+"/") &&
			!strings.HasPrefix(f, repo.TermsDir+"/") {
			other = append(other, f)
		}
	}
	if len(other) > 0 {
		return "", nil, failf("both sides changed these files and Git cannot merge them, "+
			"change them on one side: %s", strings.Join(other, ", "))
	}
	tree, err = s.git.BuildTree(ctx, tree, res.Files,
		repo.ConfigFile, repo.IndexFile, repo.RequirementsDir, repo.SnapshotsDir, repo.TermsDir)
	if err != nil {
		return "", nil, err
	}
	result, err := s.read(ctx, tree)
	if err != nil {
		return "", nil, err
	}
	// A partner that is missing is reported, it does not prevent the exchange.
	result.errs = append(result.errs,
		repo.LostTargets(result.side.Repo, p.mine.side.Repo, p.other.side.Repo)...)
	if len(result.errs) > 0 {
		return "", nil, &failure{message: "the result of the merge would be invalid, " +
			"nothing was changed", errors: result.errs}
	}
	commit, err := s.git.CommitTree(ctx, tree, message+"\n", s.m.identity.Env(), p.head, p.theirs)
	return commit, result, err
}

// changeNotices returns what there is to say about the changes from one state
// to the other: the notices about links that start or end at a requirement that
// differs, the requirements that are affected, and names that two snapshots now
// share.
func changeNotices(before, after *state) []repo.Finding {
	changed := func(id string) bool {
		a, b := before.side.Repo.Requirements[id], after.side.Repo.Requirements[id]
		return b != nil && (a == nil || a.Log[len(a.Log)-1].ID != b.Log[len(b.Log)-1].ID)
	}
	var out []repo.Finding
	for _, n := range after.ntcs {
		shared := n.Code == "snapshot-name" && !slices.ContainsFunc(before.ntcs,
			func(b repo.Finding) bool { return b.Message == n.Message })
		if shared || slices.ContainsFunc(n.IDs, changed) || changed(n.Target) {
			out = append(out, n)
		}
	}
	return append(out, affected(before.side.Repo, after.side.Repo)...)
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

// keepSnapshotPartners gets the partner commits that the snapshots of the given
// commits name. They may be of partners that are gone, or whose history has
// been rewritten. What cannot be had is reported when a snapshot is read.
func (s *session) keepSnapshotPartners(ctx context.Context, commits ...string) {
	var remotes []repo.Remote
	for _, commit := range commits {
		snap, err := s.git.Tree(ctx, commit, repo.ConfigFile, repo.SnapshotsDir)
		if err != nil {
			continue
		}
		r, _, _, err := repo.Load(snap, nil)
		if err != nil {
			continue
		}
		for _, sn := range r.Snapshots {
			remotes = append(remotes, sn.Frozen.Remotes...)
		}
	}
	s.store.Keep(ctx, remotes)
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

const repairHint = "(run shall recover --history and then shall sync in a copy that has the " +
	"manipulated state)"

// verify refuses a commit that the history shows to be unsound. It returns what
// is worth telling about one that passes.
func (s *session) verify(ctx context.Context, what, commit string, common []string) (
	[]repo.Finding, error,
) {
	errs, notices, err := incoming(ctx, s.git, commit, common)
	if err != nil {
		return nil, fmt.Errorf("compare with the history: %w", err)
	}
	if len(errs) > 0 {
		return nil, &failure{message: what + " is not sound, nothing was taken over or sent " +
			repairHint, errors: errs}
	}
	return notices, nil
}

// common returns the last commits that commit shares with the others.
func (s *session) common(ctx context.Context, commit string, others ...string) ([]string, error) {
	var out []string
	for _, o := range others {
		bases, err := s.git.MergeBases(ctx, commit, o)
		if err != nil {
			return nil, err
		}
		out = append(out, bases...)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// missing returns the findings about partners that have not been fetched.
func missing(st *state) []repo.Finding {
	var out []repo.Finding
	for _, f := range st.all {
		if f.Code == "remote-missing" {
			out = append(out, f)
		}
	}
	return out
}
