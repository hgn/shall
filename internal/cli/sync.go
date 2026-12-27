package cli

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/hgn/shall/internal/merge"
	"github.com/hgn/shall/internal/repo"
)

// maxRounds limits how often sync starts over because the origin changed.
const maxRounds = 10

// deciding collects the decisions of one call of sync or merge.
type deciding struct {
	in      *invocation
	message string
	options map[string]bool // requirement named by --mine or --theirs -> theirs
	change  func(*repo.Config, *repo.Requirement) error
	asked   map[string]answer
	// The same for terms, by the folded term.
	termOptions map[string]termOption
	termChange  func(*repo.Term) error
	askedTerms  map[string]termAnswer
	dialog      *dialog // nil if nobody can be asked
}

// termOption is a term named by --mine-term or --theirs-term.
type termOption struct {
	name   string
	theirs bool
}

// decided holds the decisions of both kinds, see
// pjhyhrknwmmvgsvg:
// 4a9174f59176677589c77399a813c8eef3aa565fe99f407a355dcfb924d54d2d.
type decided struct {
	requirements map[string]merge.Decision
	terms        map[string]merge.TermDecision
}

func (d decided) count() int { return len(d.requirements) + len(d.terms) }

// complete reports whether every conflict of the result is decided.
func (d decided) complete(res *merge.Result) bool {
	return d.count() == len(res.Conflicts)+len(res.TermConflicts)
}

// termAnswer is answer for a term.
type termAnswer struct {
	merge.TermDecision
	mine, theirs string // fingerprints of the terms
}

// given reports whether an option names a conflict.
func (d *deciding) given() bool { return len(d.options)+len(d.termOptions) > 0 }

// asking reports whether decisions were made in the terminal.
func (d *deciding) asking() bool { return len(d.asked)+len(d.askedTerms) > 0 }

// answer is a decision made in the terminal, with the states it was made for.
type answer struct {
	merge.Decision
	mine, theirs string // heads of the logs
}

// decisions reads --mine, --theirs, the same for terms, the field options and
// -m.
func (in *invocation) decisions() (*deciding, error) {
	d := &deciding{in: in, options: map[string]bool{}, asked: map[string]answer{},
		termOptions: map[string]termOption{}, askedTerms: map[string]termAnswer{}}
	var err error
	if d.message, err = in.message(false); err != nil {
		return nil, err
	}
	for i, name := range []string{"--mine", "--theirs"} {
		list, ok := in.flag(name)
		if !ok {
			continue
		}
		for _, id := range strings.Split(list, ",") {
			id = strings.TrimSpace(id)
			if _, twice := d.options[id]; twice || id == "" {
				return nil, failf("%q is named twice or empty", id)
			}
			d.options[id] = i == 1
		}
	}
	// See qhktqymqmkpvkmmt:
	// c206f92bab3222568076ca7cb0c6d5639a99d78b0a60b6f125ef0e87ee2ceb51.
	for i, option := range []string{"--mine-term", "--theirs-term"} {
		for _, raw := range in.repeated[option] {
			name, err := in.normalized(option, raw)
			if err != nil {
				return nil, err
			}
			key := repo.Fold(name)
			if _, twice := d.termOptions[key]; twice || name == "" {
				return nil, failf("%q is named twice or empty", name)
			}
			d.termOptions[key] = termOption{name, i == 1}
		}
	}
	if d.given() && d.message == "" {
		return nil, failf("-m <message> is required to decide conflicts, it should say why")
	}
	if err := d.readTermFields(); err != nil {
		return nil, err
	}
	fields := in.givenFields()
	if len(fields) == 0 {
		return d, nil
	}
	if len(d.options) != 1 || len(d.termOptions) > 0 {
		return nil, failf("field options need exactly one requirement in --mine or --theirs")
	}
	// Read standard input now, the decision may be applied more than once.
	for _, f := range fields {
		if in.flags[f], err = in.value(in.flags[f]); err != nil {
			return nil, err
		}
	}
	d.change = func(cfg *repo.Config, req *repo.Requirement) error { return in.assign(cfg, req) }
	return d, nil
}

// readTermFields reads --description and --abbreviation.
func (d *deciding) readTermFields() error {
	in := d.in
	description, hasDescription := in.flag("--description")
	abbreviation, hasAbbreviation := in.flag("--abbreviation")
	if !hasDescription && !hasAbbreviation {
		return nil
	}
	if len(d.termOptions) != 1 || len(d.options) > 0 {
		return failf("--description and --abbreviation need exactly one term in --mine-term " +
			"or --theirs-term and no other decision")
	}
	var err error
	if hasDescription {
		if description, err = in.termValue("description", description, false,
			repo.CheckDescription); err != nil {
			return err
		}
	}
	if hasAbbreviation {
		if abbreviation, err = in.termValue("abbreviation", abbreviation, true,
			repo.CheckAbbreviation); err != nil {
			return err
		}
	}
	d.termChange = func(t *repo.Term) error {
		if hasDescription {
			t.Description = description
		}
		if hasAbbreviation {
			t.Abbreviation = abbreviation
		}
		return nil
	}
	return nil
}

// fingerprint changes with every change to a term, "" if there is none.
func fingerprint(r *repo.Repository, key string) string {
	if t := r.Terms[key]; t != nil {
		return string(repo.EncodeTerm(t))
	}
	return ""
}

func headOf(r *repo.Repository, id string) string {
	if req := r.Requirements[id]; req != nil {
		return req.Log[len(req.Log)-1].ID
	}
	return ""
}

// named resolves the IDs of --mine and --theirs against the conflicts.
func (d *deciding) named(res *merge.Result, p *plan) (map[string]bool, error) {
	var conflicts []string
	for _, c := range res.Conflicts {
		conflicts = append(conflicts, c.ID)
	}
	out := map[string]bool{}
	for prefix, theirs := range d.options {
		id, err := repo.MatchID(prefix, conflicts)
		if err != nil {
			if req, e := p.mine.side.Repo.ResolveID(prefix); e == nil {
				return nil, failf("there is no conflict for %s, nothing was changed",
					p.mine.side.Repo.ShortID(req.ID))
			}
			return nil, failf("there is no conflict for %q: %v", prefix, err)
		}
		if _, twice := out[id]; twice {
			return nil, failf("%s is named twice", repo.MarkID(id, nil))
		}
		out[id] = theirs
	}
	return out, nil
}

// decide returns what is decided so far. stale is set if something named by an
// option has changed since before, nil if it does not matter, so that no
// decision counts.
func (d *deciding) decide(res *merge.Result, p *plan,
	before func() (*repo.Repository, error)) (out decided, stale bool, err error) {

	named, err := d.named(res, p)
	if err != nil {
		return out, false, err
	}
	namedTerms, err := d.namedTerms(res, p)
	if err != nil {
		return out, false, err
	}
	conflicts := len(res.Conflicts) + len(res.TermConflicts)
	if d.change != nil && conflicts != 1 {
		return out, false, failf("field options are only possible if there is exactly one "+
			"conflict, there are %d", conflicts)
	}
	if d.termChange != nil && conflicts != 1 {
		return out, false, failf("--description and --abbreviation are only possible if there "+
			"is exactly one conflict, there are %d", conflicts)
	}
	out = decided{map[string]merge.Decision{}, map[string]merge.TermDecision{}}
	if before != nil && d.given() {
		old, err := before()
		if err != nil {
			return out, false, err
		}
		for id := range named {
			if headOf(old, id) != headOf(p.other.side.Repo, id) {
				return decided{}, true, nil
			}
		}
		for key := range namedTerms {
			if fingerprint(old, key) != fingerprint(p.other.side.Repo, key) {
				return decided{}, true, nil
			}
		}
	}
	for id, theirs := range named {
		out.requirements[id] = merge.Decision{Theirs: theirs, Message: d.message,
			Change: d.change}
	}
	for key, theirs := range namedTerms {
		out.terms[key] = merge.TermDecision{Theirs: theirs, Message: d.message,
			Change: d.termChange}
	}
	changed := func(what string) error {
		return failf("%s was changed while you were deciding, the decisions do not count "+
			"and nothing was changed", what)
	}
	for id, a := range d.asked {
		if a.mine != headOf(p.mine.side.Repo, id) || a.theirs != headOf(p.other.side.Repo, id) {
			return out, false, changed(id)
		}
		out.requirements[id] = a.Decision
	}
	for key, a := range d.askedTerms {
		if a.mine != fingerprint(p.mine.side.Repo, key) ||
			a.theirs != fingerprint(p.other.side.Repo, key) {
			return out, false, changed("the term " + strconv.Quote(key))
		}
		out.terms[key] = a.TermDecision
	}
	return out, false, nil
}

// namedTerms resolves --mine-term and --theirs-term against the conflicts.
func (d *deciding) namedTerms(res *merge.Result, p *plan) (map[string]bool, error) {
	out := map[string]bool{}
	for key, option := range d.termOptions {
		if !slices.ContainsFunc(res.TermConflicts, func(c merge.TermConflict) bool {
			return c.Key == key
		}) {
			return nil, failf("there is no conflict for the term %q, nothing was changed",
				option.name)
		}
		out[key] = option.theirs
	}
	return out, nil
}

// mergeMessage is the message of the merge commit, see
// ptjrhvztzjxtrynx:
// 7497891a1dc848b5b8df2b7165d0555239592b7292d8b90b26ccacc80a31a67e.
func (d *deciding) mergeMessage(decisions decided, otherwise string) string {
	if d.message != "" {
		return d.message
	}
	var messages []string
	add := func(m string) {
		if !slices.Contains(messages, m) {
			messages = append(messages, m)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(decisions.requirements)) {
		add(decisions.requirements[id].Message)
	}
	for _, key := range slices.Sorted(maps.Keys(decisions.terms)) {
		add(decisions.terms[key].Message)
	}
	if len(messages) == 0 {
		return otherwise
	}
	return strings.Join(messages, "\n")
}

// conflictObject is a requirement in a conflict.
func conflictObject(r *repo.Repository, req *repo.Requirement) map[string]any {
	return requirementObject(r, req, req.Version(), req.Content, shape{conflict: true})
}

// reportConflicts is the result of a call that leaves conflicts undecided.
func reportConflicts(res *result, p *plan, trial *merge.Result, command, note string) {
	list, terms := []map[string]any{}, []map[string]any{}
	var ids, names []string
	for _, c := range trial.Conflicts {
		list = append(list, map[string]any{"id": c.ID,
			"mine":   conflictObject(p.mine.side.Repo, c.Mine),
			"theirs": conflictObject(p.other.side.Repo, c.Theirs)})
		short := p.mine.side.Repo.ShortID(c.ID)
		ids = append(ids, short)
		res.printf("conflict: %s\n%s", short, differences(p, c))
	}
	// See nmrqtjkxhtmvwswm:
	// ffe566ee1ac20ad892c779fd77fe325d1ee10c99070ad0529266447583bea98a.
	for _, c := range trial.TermConflicts {
		terms = append(terms, map[string]any{"mine": termObject(c.Mine, "", false),
			"theirs": termObject(c.Theirs, "", false)})
		names = append(names, c.Mine.Term)
		res.printf("conflict: term %s\n%s", oneLine(c.Mine.Term), termDifferences(c))
	}
	res.json["conflicts"] = list
	res.json["term-conflicts"] = terms
	res.json["commit"] = nil
	res.code = ExitFindings
	if note != "" {
		res.printf("%s\n", note)
	}
	options := func(side string) string {
		var b strings.Builder
		if len(ids) > 0 {
			fmt.Fprintf(&b, " --%s %s", side, strings.Join(ids, ","))
		}
		for _, n := range names {
			fmt.Fprintf(&b, " --%s-term %s", side, shellWord(n))
		}
		return b.String()
	}
	res.printf("nothing changed, decide with: %s%s -m <why>\n", command, options("mine"))
	res.printf("%*s %s%s -m <why>\n", len("nothing changed, decide with:")-1, "or:",
		command, options("theirs"))
}

func runSync(ctx context.Context, in *invocation) (*result, error) {
	const form = "sync [<url>] [--mine <ids>] [--theirs <ids>] [<field option>]... " +
		"[--mine-term <term>]... [--theirs-term <term>]... [-m <message>]"
	if err := in.wantArgs(0, 1, form); err != nil {
		return nil, err
	}
	d, err := in.decisions()
	if err != nil {
		return nil, err
	}
	address := ""
	if len(in.args) == 1 {
		address = in.args[0]
		if strings.HasPrefix(address, "-") || address == "" {
			return nil, failf("%q is not an address", address)
		}
		// A relative path means one from here, not from the top of the tree.
		if !strings.Contains(address, ":") && !filepath.IsAbs(address) {
			address = filepath.Join(in.env.Dir, address)
		}
	}
	if in.env.StdinTerminal && in.env.Terminal && !in.has("--json") &&
		in.env.Getenv("SHALL_AGENT") == "" {
		d.dialog = &dialog{in: in, message: d.message, files: map[string]string{}}
	}
	res, err := d.sync(ctx, address)
	if d.dialog != nil {
		d.dialog.finish(err == nil && res.code == ExitOK)
	}
	return res, err
}

// sync repeats rounds until one is complete. The lock is only held within a
// round, never while somebody is asked.
func (d *deciding) sync(ctx context.Context, address string) (*result, error) {
	// before is what had been fetched before this call.
	var before *string
	for round := 1; ; {
		next, err := d.round(ctx, address, &before, round == maxRounds)
		switch {
		case err != nil:
			return nil, err
		case next.result != nil:
			return next.result, nil
		case next.ask != nil:
			quit, err := d.ask(ctx, next.plan, next.ask)
			if err != nil {
				return nil, err
			}
			if quit {
				res := newResult()
				res.printf("nothing changed\n")
				res.code, res.remind = ExitFindings, true
				return res, nil
			}
		default:
			round++ // the origin changed before the push
		}
	}
}

// next says how sync goes on after a round: with a result, with questions, or
// with another round.
type next struct {
	result *result
	plan   *plan
	ask    *merge.Result // the conflicts that are open
}

func (d *deciding) round(ctx context.Context, address string, before **string, last bool) (
	next, error,
) {
	var none next
	in := d.in
	git, unlock, err := in.open(ctx)
	if err != nil {
		return none, err
	}
	defer unlock()
	s, err := in.session(ctx, git)
	if err != nil {
		return none, err
	}
	git = s.git
	branch, err := git.Branch(ctx)
	if err != nil {
		return none, err
	}
	if branch == "" {
		return none, failf("no branch is checked out")
	}
	head, err := git.Resolve(ctx, "HEAD")
	if err != nil {
		return none, err
	}
	origin, err := git.Config(ctx, originKey)
	if err != nil {
		return none, err
	}
	url := address
	if url == "" {
		url = origin
	}
	if url == "" {
		return none, failf("there is no origin yet, run shall sync <url>")
	}
	moved := url != origin

	if *before == nil {
		seen := ""
		if !moved {
			seen, err = tracked(ctx, git, branch)
		} else if candidate, e := git.Config(ctx, candidateKey); e != nil {
			err = e
		} else if candidate == url {
			seen, err = git.Ref(ctx, candidateRefs+branch)
		}
		if err != nil {
			return none, err
		}
		*before = &seen
	}

	f, err := s.fetchOrigin(ctx, url)
	if err != nil {
		return none, err
	}
	theirs := f.incoming[branch]
	switch {
	case !moved:
		if err := s.track(ctx, f); err != nil {
			return none, err
		}
		if slices.Contains(f.rewritten, branch) {
			return none, rewrittenError([]string{branch})
		}
	default:
		if err := git.SetConfig(ctx, candidateKey, url); err != nil {
			return none, err
		}
		if err := git.SetRef(ctx, candidateRefs+branch, theirs); err != nil {
			return none, err
		}
	}
	if theirs == "" && len(f.incoming) > 0 {
		related := false
		for _, commit := range f.incoming {
			base, err := git.MergeBase(ctx, head, commit)
			if err != nil {
				return none, err
			}
			related = related || base != ""
		}
		if !related {
			return none, failf("%s has no commit in common with this repository", url)
		}
	}

	remotes, err := s.remotesOf(ctx, head)
	if err != nil {
		return none, err
	}
	if theirs != "" {
		more, err := s.remotesOf(ctx, theirs)
		if err != nil {
			return none, err
		}
		remotes = append(slices.Clone(remotes), more...)
	}
	notices := s.fetchPartners(ctx, remotes)
	s.keepSnapshotPartners(ctx, head, theirs)

	p, err := s.prepare(ctx, head, theirs, "at the origin")
	if err != nil {
		return none, err
	}
	res := newResult()
	res.remind = true
	res.json["conflicts"] = []any{}
	res.json["term-conflicts"] = []any{}
	res.json["commit"] = nil
	res.json["received"], res.json["sent"] = 0, 0

	// What comes in is compared before anything is made of it: merging a
	// rewritten log would only lead to strange conflicts.
	var common []string
	if theirs != "" {
		common, err = s.common(ctx, head, theirs)
	} else {
		common, err = s.common(ctx, head, slices.Collect(maps.Values(f.incoming))...)
	}
	if err != nil {
		return none, err
	}
	if p.other != nil {
		found, err := s.verify(ctx, "the state at the origin", theirs, common)
		if err != nil {
			return none, err
		}
		notices = append(notices, found...)
	}

	target, merged := head, p.mine
	switch {
	case p.base != nil:
		trial, err := s.combine(ctx, p, decided{})
		if err != nil {
			return none, err
		}
		decisions, stale, err := d.decide(trial, p, func() (*repo.Repository, error) {
			if **before == "" {
				return &repo.Repository{}, nil
			}
			old, err := s.read(ctx, **before)
			if err != nil {
				return nil, err
			}
			return old.side.Repo, nil
		})
		if err != nil {
			return none, err
		}
		if !decisions.complete(trial) || stale {
			if d.dialog != nil && !stale {
				open := &merge.Result{Conflicts: slices.DeleteFunc(slices.Clone(trial.Conflicts),
					func(c merge.Conflict) bool {
						_, ok := decisions.requirements[c.ID]
						return ok
					}), TermConflicts: slices.DeleteFunc(slices.Clone(trial.TermConflicts),
					func(c merge.TermConflict) bool {
						_, ok := decisions.terms[c.Key]
						return ok
					})}
				return next{plan: p, ask: open}, nil
			}
			note := ""
			switch {
			case stale:
				note = "what was fetched has changed something you named, nothing is decided"
			case decisions.count() > 0:
				note = "all conflicts have to be decided in one call"
			}
			reportConflicts(res, p, trial, "shall sync", note)
			addNotices(res, p.mine.side.Repo, notices)
			return next{result: res}, nil
		}
		final, err := s.combine(ctx, p, decisions)
		if err != nil {
			return none, err
		}
		target, merged, err = s.commitMerge(ctx, p, final, d.mergeMessage(decisions, "sync"))
		if err != nil {
			return none, err
		}
		res.json["commit"] = target
	case d.asking():
		return none, failf("the states were changed while you were deciding, the decisions " +
			"do not count and nothing was changed")
	case d.given():
		return none, failf("there is no conflict, nothing was changed")
	case p.other != nil:
		target, merged = theirs, p.other
	}

	// The result is compared too, what is only to be sent included.
	if target != theirs {
		found, err := s.verify(ctx, "the result", target, common)
		if err != nil {
			return none, err
		}
		notices = append(notices, found...)
	}
	res.report(missing(merged))
	if target != head {
		if err := git.CanMoveTo(ctx, target); err != nil {
			return none, failf("local files are in the way of the merge: %v", err)
		}
	}
	move := func() error {
		if target == head {
			return nil
		}
		// The commit is checked and may be sent already, finish the move.
		return git.FastForward(context.WithoutCancel(ctx), target)
	}
	received, sent := 0, 0
	if theirs != "" {
		if received, err = git.Count(ctx, head+".."+theirs); err != nil {
			return none, err
		}
	}
	if target != theirs {
		// What no fetched branch has is what gets sent.
		args := []string{target, "--not"}
		args = append(args, slices.Collect(maps.Values(f.incoming))...)
		if sent, err = git.Count(ctx, args...); err != nil {
			return none, err
		}
		if pushErr := git.Push(ctx, url, target, branch); pushErr != nil {
			now, err := git.LsRemote(ctx, url, "refs/heads/"+branch)
			if err == nil && now != theirs && now != target && !last {
				return none, nil // somebody else was faster, start over
			}
			if err := move(); err != nil {
				return none, err
			}
			return none, failf("merged, but not sent (the next shall sync sends it): %v", pushErr)
		}
	}
	if err := move(); err != nil {
		return none, failf("sent, but the working tree could not follow: %v", err)
	}
	ctx = context.WithoutCancel(ctx)
	if moved {
		if err := git.SetOrigin(ctx, url); err != nil {
			return none, err
		}
		old, err := git.Refs(ctx, originRefs)
		if err != nil {
			return none, err
		}
		for name := range old {
			if err := setTracked(ctx, git, name, ""); err != nil {
				return none, err
			}
		}
		for name, commit := range f.incoming {
			if err := setTracked(ctx, git, name, commit); err != nil {
				return none, err
			}
		}
		if err := git.SetRef(ctx, candidateRefs+branch, ""); err != nil {
			return none, err
		}
	}
	if err := setTracked(ctx, git, branch, target); err != nil {
		return none, err
	}

	res.json["received"], res.json["sent"] = received, sent
	res.printf("received %d, sent %d\n", received, sent)
	if target != head {
		notices = append(notices, changeNotices(p.mine, merged)...)
	}
	addNotices(res, merged.side.Repo, unique(notices))
	return next{result: res}, nil
}

func quoted(s string) string { return fmt.Sprintf("%q", s) }
