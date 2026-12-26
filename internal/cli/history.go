package cli

import (
	"context"
	"fmt"
	"maps"
	"os"
	"runtime/debug"
	"slices"
	"strings"

	"shall/internal/gitx"
	"shall/internal/history"
	"shall/internal/partner"
	"shall/internal/repo"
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
	errs, notices = historyFindings(h)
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

// abbreviated shortens hashes to one length that keeps them apart from all
// others.
func abbreviated(hashes, among []string) []string {
	length := repo.ShortHash
	for _, h := range hashes {
		length = max(length, repo.UniqueLength(h, among, repo.ShortHash))
	}
	out := make([]string, len(hashes))
	for i, h := range hashes {
		out[i] = repo.Cut(h, length)
	}
	return out
}

func describeLost(l history.Lost) string {
	short := abbreviated(l.Entries, l.Entries)
	if l.Missing {
		return fmt.Sprintf("requirement %.8s is missing with %s (%s)", l.ID,
			plural(len(short), "log entry", "log entries"), listed(short))
	}
	return fmt.Sprintf("the log of %.8s lacks %s", l.ID, listed(short))
}

func newFinding(code, message string, ids ...string) repo.Finding {
	return repo.NewFinding(code, message, ids...)
}

// historyFindings turns the verdicts into the findings of 7.1.
func historyFindings(h *history.History) (errs, notices []repo.Finding) {
	if head := h.Head; head.Ignored {
		return nil, nil // nothing of Shall has been committed
	} else if !head.Sound {
		for _, l := range head.Lost {
			errs = append(errs, newFinding("history", describeLost(l), l.ID))
		}
		if !head.Valid {
			errs = append(errs, newFinding("history",
				fmt.Sprintf("the current commit %s has errors",
					abbreviated([]string{head.ID}, slices.Collect(maps.Keys(h.Commits)))[0])))
		}
	} else {
		var commits, ids []string
		for _, c := range slices.Backward(h.Order) {
			if c.Sound || c.Ignored {
				continue
			}
			commits = append(commits, c.ID)
			for _, l := range c.Lost {
				if !slices.Contains(ids, l.ID) {
					ids = append(ids, l.ID)
				}
			}
		}
		if len(commits) > 0 {
			commits = abbreviated(commits, slices.Collect(maps.Keys(h.Commits)))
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
