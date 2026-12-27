package cli

import (
	"context"
	"fmt"
	"os"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/hgn/shall/internal/gitx"
	"github.com/hgn/shall/internal/history"
	"github.com/hgn/shall/internal/partner"
	"github.com/hgn/shall/internal/repo"
)

// walkHistory judges the commits that lead to head, see history.Walk.
func walkHistory(ctx context.Context, git gitx.Repo, head string, within func(string) bool) (
	h *history.History, err error,
) {
	objects, err := git.Objects(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		if e := objects.Close(); e != nil && err == nil {
			err = fmt.Errorf("git cat-file: %w", e)
		}
	}()
	// The walk allocates much and keeps little, so that the default target would
	// let the garbage collector run all the time. This saves most of the run
	// time for a few tens of megabytes.
	if os.Getenv("GOGC") == "" {
		defer debug.SetGCPercent(debug.SetGCPercent(800))
	}
	store, err := partner.Open(ctx, git)
	if err != nil {
		return nil, err
	}
	return history.Walk(objects, head, store.Resolver(ctx), within)
}

// incoming compares a commit with the history from the common commits on, as an
// exchange has to. errs is set if it is not sound.
func incoming(ctx context.Context, git gitx.Repo, commit string, common []string) (
	errs, notices []repo.Finding, err error,
) {
	if len(common) > 0 {
		list, err := git.RevList(ctx, append([]string{commit, "--not"}, common...)...)
		if err != nil || len(list) == 0 {
			return nil, nil, err
		}
		news := make(map[string]bool, len(list))
		for _, id := range list {
			news[id] = true
		}
		h, err := walkHistory(ctx, git, commit, func(id string) bool { return news[id] })
		if err != nil {
			return nil, nil, err
		}
		clean := true
		for _, c := range h.Order {
			if c.Boundary {
				clean = clean && (c.Ignored || c.Valid)
			} else {
				clean = clean && (c.Ignored || c.Sound)
			}
		}
		if clean {
			return nil, nil, nil
		}
	}
	// Something is wrong between here and there. Whether the commit is sound
	// nevertheless, after a repair, only the whole history can tell: a common
	// commit may be the manipulated one.
	h, err := walkHistory(ctx, git, commit, nil)
	if err != nil {
		return nil, nil, err
	}
	errs, notices = historyFindings(ctx, git, h)
	if len(errs) == 0 && !h.Head.Ignored && !h.Head.Sound {
		errs, err = commitErrors(ctx, git, commit)
	}
	return errs, notices, err
}

// listed names at most a handful of items, the rest only by number.
func listed(items []string) string {
	const most = 5
	if len(items) > most {
		items = append(slices.Clone(items[:most]), fmt.Sprintf("%d more", len(items)-most))
	}
	return strings.Join(items, ", ")
}

// describeLost names what a state lacks compared with another one.
func describeLost(h *history.History, l history.Lost) string {
	if l.Term != "" {
		entries := plural(l.TermEntries, "log entry", "log entries")
		if l.Missing {
			return fmt.Sprintf("the term %q is missing with %s", l.Term, entries)
		}
		return fmt.Sprintf("the log of the term %q lacks %s", l.Term, entries)
	}
	if len(l.Snapshots) > 0 {
		what := "snapshot " + l.Snapshots[0] + " is"
		if len(l.Snapshots) > 1 {
			what = "snapshots " + listed(l.Snapshots) + " are"
		}
		return what + " missing or changed"
	}
	among := slices.Concat(l.Entries, h.Entries(l.ID))
	short := make([]string, len(l.Entries))
	for i, e := range l.Entries {
		short[i] = repo.MarkHash(e, among)
	}
	ids := append(h.IDs(), l.ID)
	slices.Sort(ids)
	id := repo.MarkID(l.ID, slices.Compact(ids))
	if l.Missing {
		return fmt.Sprintf("requirement %s is missing with %s (%s)", id,
			plural(len(short), "log entry", "log entries"), listed(short))
	}
	return fmt.Sprintf("the log of %s lacks %s", id, listed(short))
}

// markCommit marks a commit with the length that Git finds unique.
func markCommit(ctx context.Context, git gitx.Repo, commit string) string {
	return repo.MarkCommit(commit, len(git.Short(ctx, commit)))
}

func newFinding(code, message string, ids ...string) repo.Finding {
	return repo.NewFinding(code, message, ids...)
}

// commitErrors returns what makes a commit invalid by itself. The history does
// not report that a second time, see nyvjwhxxthrrrvhg:
// 7c6251d7db4ef55b2f1e2009c7ecf80baccc8f9ba8344dd82dd561ad0ae2837b.
func commitErrors(ctx context.Context, git gitx.Repo, commit string) ([]repo.Finding, error) {
	snap, err := git.Tree(ctx, commit, repo.Files...)
	if err != nil {
		return nil, err
	}
	store, err := partner.Open(ctx, git)
	if err != nil {
		return nil, err
	}
	_, errs, _, err := repo.Load(snap, store.Resolver(ctx))
	errs, _ = blocking(errs)
	return errs, err
}

// lostFinding is the error history about one thing that is missing.
func lostFinding(h *history.History, l history.Lost) repo.Finding {
	if l.Term != "" {
		return repo.TermFinding("history", describeLost(h, l), l.Term)
	}
	return newFinding("history", describeLost(h, l), l.ID)
}

// historyFindings turns the verdicts into the findings of 7.1. A current commit
// that only has errors of its own yields none, see commitErrors.
func historyFindings(ctx context.Context, git gitx.Repo, h *history.History) (
	errs, notices []repo.Finding,
) {
	if head := h.Head; head.Ignored {
		return nil, nil // nothing of Shall has been committed
	} else if !head.Sound {
		for _, l := range head.Lost {
			errs = append(errs, lostFinding(h, l))
		}
	} else {
		var commits, ids, terms []string
		for _, c := range slices.Backward(h.Order) {
			if c.Sound || c.Ignored {
				continue
			}
			commits = append(commits, markCommit(ctx, git, c.ID))
			// What an earlier commit lacks and what its errors name, see
			// sjhzhjyxtqsvsspk:
			// a6c391b95c08a7b59e9841c34168d68fe5ff56e1b3b4846960113e736eba8377.
			ids = append(ids, c.ErrorIDs...)
			terms = append(terms, c.ErrorTerms...)
			for _, l := range c.Lost {
				if l.ID != "" {
					ids = append(ids, l.ID)
				}
				if l.Term != "" {
					terms = append(terms, l.Term)
				}
			}
		}
		slices.Sort(ids)
		ids = slices.Compact(ids)
		slices.Sort(terms)
		terms = slices.Compact(terms)
		if len(commits) > 0 {
			verb := "are"
			if len(commits) == 1 {
				verb = "is"
			}
			n := newFinding("history-repaired",
				fmt.Sprintf("%s %s not sound: %s", plural(len(commits), "earlier commit",
					"earlier commits"), verb, listed(commits)), ids...)
			if len(terms) > 0 {
				n.Terms = terms
			}
			notices = append(notices, n)
		}
	}
	if h.Incomplete {
		notices = append(notices, newFinding("history-incomplete",
			"the history is cut off, it was only checked up to that point"))
	}
	return errs, notices
}
