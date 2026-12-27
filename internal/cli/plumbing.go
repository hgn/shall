package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/hgn/shall/internal/repo"
)

const plumbingUsage = `usage: shall plumbing <command> [arguments] [--json]

  apply -m <message>            run operations from standard input
  branch                        list branches
  branch <name> [--worktree <directory>]
                                switch to a branch, creating it if necessary
  merge <branch> [--mine <ids>] [--theirs <ids>] [<field option>]...
        [--mine-term <term>]... [--theirs-term <term>]... [--description <text>]
        [--abbreviation <text>] [-m <message>]
  fetch                         the first step of shall sync, for all branches
  push                          the last step of shall sync
`

// batch collects what several operations change, so that each requirement gets
// one log entry at most.
type batch struct {
	order   []string
	before  map[string]*repo.Requirement
	created []*repo.Requirement
}

// put records a change without a log entry. Later operations see it in r, new
// requirements excepted, which they cannot name.
func (b *batch) put(r *repo.Repository, old, cur *repo.Requirement) {
	if old == nil {
		b.created = append(b.created, cur)
		return
	}
	if _, ok := b.before[cur.ID]; !ok {
		b.before[cur.ID] = old
		b.order = append(b.order, cur.ID)
	}
	r.Requirements[cur.ID] = cur
}

// flush writes the log entries for everything the batch changed.
func (m *mutation) flush() error {
	b := m.batch
	m.batch = nil
	for _, id := range b.order {
		if err := m.put(b.before[id], m.repo.Requirements[id]); err != nil {
			return err
		}
	}
	for _, req := range b.created {
		if err := m.put(nil, req); err != nil {
			return err
		}
	}
	// A file that a later operation replaced again is not needed.
	for p := range m.files {
		parts := strings.Split(p, "/")
		if len(parts) != 4 || parts[2] != "attachments" {
			continue
		}
		hash := []byte(path.Base(p))
		if !bytes.Contains(m.files[repo.RequirementPath(parts[1])], hash) &&
			!bytes.Contains(m.files[repo.LogPath(parts[1])], hash) {
			delete(m.files, p)
		}
	}
	return nil
}

// words splits the input of apply into lines of words.
func words(input string) ([][]string, []int, error) {
	var out [][]string
	var numbers []int
	var line []string
	var word strings.Builder
	inWord := false
	var quote rune
	number, start := 1, 0
	end := func() {
		if inWord {
			if len(line) == 0 {
				start = number
			}
			line = append(line, word.String())
			word.Reset()
			inWord = false
		}
	}
	runes := []rune(input)
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		if c == '\n' {
			number++
		}
		switch {
		case quote != 0 && c == quote:
			quote = 0
		case quote == '"' && c == '\\' && i+1 < len(runes) &&
			(runes[i+1] == '"' || runes[i+1] == '\\'):
			i++
			word.WriteRune(runes[i])
		case quote != 0:
			word.WriteRune(c)
		case c == '"' || c == '\'':
			quote, inWord = c, true
		case c == '#' && !inWord && len(line) == 0:
			for i+1 < len(runes) && runes[i+1] != '\n' {
				i++
			}
		case c == '\n':
			end()
			if len(line) > 0 {
				out, numbers, line = append(out, line), append(numbers, start), nil
			}
		case unicode.IsSpace(c):
			end()
		default:
			inWord = true
			word.WriteRune(c)
		}
	}
	if quote != 0 {
		return nil, nil, failf("a quoted word is not closed")
	}
	end()
	if len(line) > 0 {
		out, numbers = append(out, line), append(numbers, start)
	}
	return out, numbers, nil
}

func runApply(ctx context.Context, in *invocation) (*result, error) {
	if err := in.wantArgs(0, 0, "plumbing apply -m <message>"); err != nil {
		return nil, err
	}
	message, err := in.message(true)
	if err != nil {
		return nil, err
	}
	input, err := in.value("-")
	if err != nil {
		return nil, err
	}
	lines, numbers, err := words(input)
	if err != nil {
		return nil, err
	}
	at := func(i int, err error) error {
		var f *failure
		if errors.As(err, &f) {
			return &failure{message: fmt.Sprintf("line %d: %s", numbers[i], f.message),
				errors: f.errors}
		}
		return fmt.Errorf("line %d: %w", numbers[i], err)
	}
	var changes []func(*mutation) error
	for i, line := range lines {
		op, ok := operations[line[0]]
		if !ok {
			return nil, at(i, failf("%q is not new, modify, link, unlink, attach or detach",
				line[0]))
		}
		sub, err := parse(in.env, line)
		if err != nil {
			return nil, at(i, err)
		}
		if sub.has("-m") || sub.has("--json") || sub.has("--help") || sub.has("-h") {
			return nil, at(i, failf("an operation takes no -m, --json or --help"))
		}
		sub.stdin = true // standard input holds the operations
		change, err := op.prepare(sub)
		if err != nil {
			return nil, at(i, err)
		}
		changes = append(changes, change)
	}
	o, err := in.write(ctx, message, func(m *mutation) error {
		m.batch = &batch{before: map[string]*repo.Requirement{}}
		// The working copies are changed, the caller still needs the originals.
		original := m.repo
		working := *original
		working.Requirements = maps.Clone(original.Requirements)
		m.repo = &working
		defer func() { m.repo = original }()
		for i, change := range changes {
			if err := change(m); err != nil {
				return at(i, err)
			}
		}
		return m.flush()
	})
	if err != nil {
		return nil, err
	}
	in.nothingToDo(o)
	return writeResult(o, true), nil
}

func runBranch(ctx context.Context, in *invocation) (*result, error) {
	if err := in.wantArgs(0, 1, "plumbing branch [<name> [--worktree <directory>]]"); err != nil {
		return nil, err
	}
	git, err := root(ctx, in.env)
	if err != nil {
		return nil, err
	}
	dir, worktree := in.flag("--worktree")
	res := newResult()
	if len(in.args) == 1 {
		name := in.args[0]
		if !git.ValidBranch(ctx, name) {
			return nil, failf("%q is not a valid branch name", name)
		}
		// See xptskngzxmppmhyy:
		// a76a85baa061016a4aff9ff2b6d0e9ac1cebdf123f184fbc6efe32132c00395b.
		if strings.HasPrefix(name, "origin/") {
			return nil, failf("a branch cannot be named %q, origin/ in front means the branch "+
				"of the origin", name)
		}
		git, unlock, err := in.open(ctx)
		if err != nil {
			return nil, err
		}
		defer unlock()
		branches, err := git.Refs(ctx, "refs/heads/")
		if err != nil {
			return nil, err
		}
		_, exists := branches[name]
		current, err := git.Branch(ctx)
		if err != nil {
			return nil, err
		}
		switch {
		case worktree:
			if !filepath.IsAbs(dir) {
				dir = filepath.Join(in.env.Dir, dir)
			}
			err = git.AddWorktree(ctx, dir, name, !exists)
		case current != name:
			err = git.Switch(ctx, name, !exists)
		}
		if err != nil {
			return nil, err
		}
		res.remind = true
	} else if worktree {
		return nil, failf("--worktree needs the name of a branch")
	}
	branches, err := git.Refs(ctx, "refs/heads/")
	if err != nil {
		return nil, err
	}
	current, err := git.Branch(ctx)
	if err != nil {
		return nil, err
	}
	names := slices.Sorted(maps.Keys(branches))
	res.json["current"] = current
	res.json["branches"] = append([]string{}, names...)
	for _, n := range names {
		mark := " "
		if n == current {
			mark = "*"
		}
		res.printf("%s %s\n", mark, n)
	}
	return res, nil
}

func runMerge(ctx context.Context, in *invocation) (*result, error) {
	const form = "plumbing merge <branch> [--mine <ids>] [--theirs <ids>] " +
		"[--mine-term <term>]... [--theirs-term <term>]... [<field option>]... [-m <message>]"
	if err := in.wantArgs(1, 1, form); err != nil {
		return nil, err
	}
	d, err := in.decisions()
	if err != nil {
		return nil, err
	}
	git, unlock, err := in.open(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	s, err := in.session(ctx, git)
	if err != nil {
		return nil, err
	}
	head, err := git.Resolve(ctx, "HEAD")
	if err != nil {
		return nil, err
	}
	theirs, err := branchCommit(ctx, git, in.args[0])
	if err != nil {
		return nil, err
	}
	p, err := s.prepare(ctx, head, theirs, "of "+in.args[0])
	if err != nil {
		return nil, err
	}
	res := newResult()
	res.remind = true
	res.json["conflicts"] = []any{}
	res.json["term-conflicts"] = []any{}
	res.json["commit"] = nil
	common, err := s.common(ctx, head, theirs)
	if err != nil {
		return nil, err
	}
	var notices []repo.Finding
	if p.other != nil {
		if notices, err = s.verify(ctx, "the state of "+in.args[0], theirs, common); err != nil {
			return nil, err
		}
	}
	target, merged := head, p.mine
	switch {
	case p.base != nil:
		trial, err := s.combine(ctx, p, decided{})
		if err != nil {
			return nil, err
		}
		decisions, _, err := d.decide(trial, p, nil)
		if err != nil {
			return nil, err
		}
		if !decisions.complete(trial) {
			note := ""
			if decisions.count() > 0 {
				note = "all conflicts have to be decided in one call"
			}
			reportConflicts(res, p, trial, "shall plumbing merge "+word(in.args[0]), note)
			return res, nil
		}
		final, err := s.combine(ctx, p, decisions)
		if err != nil {
			return nil, err
		}
		target, merged, err = s.commitMerge(ctx, p, final,
			d.mergeMessage(decisions, strings.Join(in.line, " ")))
		if err != nil {
			return nil, err
		}
		res.json["commit"] = target
	case d.given():
		return nil, failf("there is no conflict, nothing was changed")
	case p.other != nil:
		target, merged = theirs, p.other
	}
	if target != head && target != theirs {
		found, err := s.verify(ctx, "the result", target, common)
		if err != nil {
			return nil, err
		}
		notices = append(notices, found...)
	}
	res.report(missing(merged))
	if target == head {
		res.printf("already up to date\n")
		return res, nil
	}
	if err := git.CanMoveTo(ctx, target); err != nil {
		return nil, failf("local files are in the way of the merge: %v", err)
	}
	if err := git.FastForward(context.WithoutCancel(ctx), target); err != nil {
		return nil, err
	}
	res.printf("merged %s\n", in.args[0])
	addNotices(res, merged.side.Repo, unique(append(notices, changeNotices(p.mine, merged)...)))
	return res, nil
}

func runFetch(ctx context.Context, in *invocation) (*result, error) {
	if err := in.wantArgs(0, 0, "plumbing fetch"); err != nil {
		return nil, err
	}
	git, err := root(ctx, in.env)
	if err != nil {
		return nil, err
	}
	unlock, err := in.lock(ctx, git)
	if err != nil {
		return nil, err
	}
	defer unlock()
	url, err := git.Config(ctx, originKey)
	if err != nil {
		return nil, err
	}
	if url == "" {
		return nil, failf("there is no origin yet, run shall sync <url>")
	}
	s, err := in.sessionWithoutAuthor(ctx, git)
	if err != nil {
		return nil, err
	}
	f, err := s.fetchOrigin(ctx, url)
	if err != nil {
		return nil, err
	}
	if err := s.track(ctx, f); err != nil {
		return nil, err
	}
	var remotes []repo.Remote
	for _, commit := range append([]string{"HEAD"}, slices.Sorted(maps.Values(f.incoming))...) {
		more, err := s.remotesOf(ctx, commit)
		if err != nil {
			// A branch of an unknown version or without shall says nothing.
			continue
		}
		remotes = append(remotes, more...)
	}
	notices := s.fetchPartners(ctx, remotes)
	s.keepSnapshotPartners(ctx,
		append([]string{"HEAD"}, slices.Sorted(maps.Values(f.incoming))...)...)
	if len(f.rewritten) > 0 {
		return nil, rewrittenError(f.rewritten)
	}
	res := newResult()
	// No reminder, see mvrqrknvrykvzmzh:
	// 0493e2a34ca245e237bed3312fb25fdb0a74540967afbf36444ac453aa989174.
	res.json["commit"] = nil
	res.printf("fetched %s\n", plural(len(f.incoming), "branch", "branches"))
	addNotices(res, &repo.Repository{}, notices)
	return res, nil
}

func runPush(ctx context.Context, in *invocation) (*result, error) {
	if err := in.wantArgs(0, 0, "plumbing push"); err != nil {
		return nil, err
	}
	git, unlock, err := in.open(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	url, err := git.Config(ctx, originKey)
	if err != nil {
		return nil, err
	}
	if url == "" {
		return nil, failf("there is no origin yet, run shall sync <url>")
	}
	branch, err := git.Branch(ctx)
	if err != nil {
		return nil, err
	}
	if branch == "" {
		return nil, failf("no branch is checked out")
	}
	head, err := git.Resolve(ctx, "HEAD")
	if err != nil {
		return nil, err
	}
	s, err := in.sessionWithoutAuthor(ctx, git)
	if err != nil {
		return nil, err
	}
	git = s.git
	if _, err := s.prepare(ctx, head, "", ""); err != nil {
		return nil, err
	}
	if err := git.Push(ctx, url, head, branch); err != nil {
		now, e := git.LsRemote(ctx, url, "refs/heads/"+branch)
		if e == nil && now != "" && now != head {
			return nil, failf("the origin has news, run shall sync")
		}
		return nil, err
	}
	if err := setTracked(context.WithoutCancel(ctx), git, branch, head); err != nil {
		return nil, err
	}
	res := newResult()
	res.remind = true
	res.json["commit"] = nil
	res.printf("sent %s\n", branch)
	return res, nil
}
