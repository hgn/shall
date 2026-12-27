package merge

import (
	"slices"
	"testing"

	"github.com/hgn/shall/internal/repo"
)

// 6fc103c9-db48-4e55-b82d-9320b6b71a06:5d2ce2f6d8a1461df7a0ba7a88c525e15b21067fe74d7fc38445992480d3577c
func TestMergedLog(t *testing.T) {
	log := func(messages ...string) (out []repo.TermEntry) {
		for _, m := range messages {
			out = append(out, repo.TermEntry{Message: m})
		}
		return out
	}
	for name, c := range map[string]struct{ mine, theirs, want []repo.TermEntry }{
		"apart":             {log("a", "b"), log("a", "c"), log("a", "b", "c")},
		"shared later":      {log("a", "x", "y"), log("a", "y", "z"), log("a", "x", "y", "z")},
		"twice on one side": {log("a", "b"), log("a", "c", "d", "c"), log("a", "b", "c", "d")},
	} {
		t.Run(name, func(t *testing.T) {
			if got := mergedLog(c.mine, c.theirs); !slices.Equal(got, c.want) {
				t.Errorf("%v, want %v", got, c.want)
			}
		})
	}
}
