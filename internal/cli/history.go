package cli

import (
	"context"
	"fmt"
	"os"
	"runtime/debug"
	"slices"
	"strings"

	"shall/internal/gitx"
	"shall/internal/history"
	"shall/internal/partner"
	"shall/internal/repo"
)

func walkHistory(ctx context.Context, git gitx.Repo) (h *history.History, err error) {
	head, err := git.Resolve(ctx, "HEAD")
	if err != nil {
		return nil, err
	}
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
	return history.Walk(objects, head, store.Resolver(ctx))
}

// listed names at most a handful of items, the rest only by number.
func listed(items []string) string {
	const most = 5
	if len(items) > most {
		items = append(slices.Clone(items[:most]), fmt.Sprintf("%d more", len(items)-most))
	}
	return strings.Join(items, ", ")
}

func describeLost(l history.Lost) string {
	short := make([]string, len(l.Entries))
	for i, e := range l.Entries {
		short[i] = fmt.Sprintf("%.8s", e)
	}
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
				fmt.Sprintf("the current commit %.8s has errors", head.ID)))
		}
	} else {
		var commits, ids []string
		for _, c := range slices.Backward(h.Order) {
			if c.Sound || c.Ignored {
				continue
			}
			commits = append(commits, fmt.Sprintf("%.8s", c.ID))
			for _, l := range c.Lost {
				if !slices.Contains(ids, l.ID) {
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
