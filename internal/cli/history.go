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
	return errs, notices, nil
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

// historyFindings turns the verdicts into the findings of 7.1.
func historyFindings(ctx context.Context, git gitx.Repo, h *history.History) (
	errs, notices []repo.Finding,
) {
	if head := h.Head; head.Ignored {
		return nil, nil // nothing of Shall has been committed
	} else if !head.Sound {
		for _, l := range head.Lost {
			errs = append(errs, newFinding("history", describeLost(h, l), l.ID))
		}
		// With something missing, errors of the files are what comes with it.
		if !head.Valid && len(head.Lost) == 0 {
			errs = append(errs, newFinding("history",
				fmt.Sprintf("the current commit %s has errors", markCommit(ctx, git, head.ID))))
		}
	} else {
		var commits, ids []string
		for _, c := range slices.Backward(h.Order) {
			if c.Sound || c.Ignored {
				continue
			}
			commits = append(commits, markCommit(ctx, git, c.ID))
			for _, l := range c.Lost {
				if l.ID != "" && !slices.Contains(ids, l.ID) {
					ids = append(ids, l.ID)
				}
			}
		}
		if len(commits) > 0 {
			verb := "are"
			if len(commits) == 1 {
				verb = "is"
			}
			notices = append(notices, newFinding("history-repaired",
				fmt.Sprintf("%s %s not sound: %s", plural(len(commits), "earlier commit",
					"earlier commits"), verb, listed(commits)), ids...))
		}
	}
	if h.Incomplete {
		notices = append(notices, newFinding("history-incomplete",
			"the history is cut off, it was only checked up to that point"))
	}
	return errs, notices
}
