package merge

import (
	"maps"
	"slices"

	"github.com/hgn/shall/internal/repo"
)

// TermDecision settles one conflict about a term.
type TermDecision struct {
	Theirs  bool
	Message string
	// Change may alter the selected state before it is recorded.
	Change func(*repo.Term) error
}

// TermConflict is a term whose state differs after both sides changed it.
type TermConflict struct {
	Key          string // the folded term
	Mine, Theirs *repo.Term
}

// mergeTerms fills in the files of the terms. An undecided conflict is filled
// with the own state.
func mergeTerms(in Input, res *Result) error {
	mine, theirs := in.Mine.Repo.Terms, in.Theirs.Repo.Terms
	keys := map[string]bool{}
	for k := range mine {
		keys[k] = true
	}
	for k := range theirs {
		keys[k] = true
	}
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		m, t := mine[key], theirs[key]
		take := func(s Side, term *repo.Term) {
			p := repo.TermPath(term.Term)
			res.Files[p] = s.Files[p]
		}
		// See aa173218-0360-480c-9cdf-af7e5fa4ffb6:
		// 733e1a73a3e55df7ea8c8f79f5d2f2374b9659f14b8593aa2d4cc48087c8f59d.
		switch {
		case t == nil || m != nil && contains(m.Log, t.Log):
			take(in.Mine, m)
		case m == nil || contains(t.Log, m.Log):
			take(in.Theirs, t)
		case m.TermState == t.TermState:
			merged := m.Clone()
			merged.Log = mergedLog(m.Log, t.Log)
			// The last entry has to agree with the state.
			if last := merged.Log[len(merged.Log)-1]; last.TermState != m.TermState {
				end := m.Log[len(m.Log)-1]
				i := slices.IndexFunc(merged.Log, func(e repo.TermEntry) bool {
					return e.Key() == end.Key()
				})
				merged.Log = append(slices.Delete(merged.Log, i, i+1), end)
			}
			res.Files[repo.TermPath(merged.Term)] = repo.EncodeTerm(merged)
		default:
			// See ae0710d7-54f1-4922-abc8-860dad16f59e:
			// 4454b580db056245807ad23281ac4fdc057cccce7d3555ab4a8f46ea85a81e72.
			res.TermConflicts = append(res.TermConflicts, TermConflict{key, m, t})
			d, decided := in.TermDecisions[key]
			if !decided {
				take(in.Mine, m)
				continue
			}
			chosen := m
			if d.Theirs {
				chosen = t
			}
			cur := chosen.Clone()
			cur.Log = mergedLog(m.Log, t.Log)
			if d.Change != nil {
				if err := d.Change(cur); err != nil {
					return err
				}
			}
			cur.Record(in.Date, in.Author, in.Agent, d.Message)
			res.Files[repo.TermPath(cur.Term)] = repo.EncodeTerm(cur)
		}
	}
	return nil
}

func counted(log []repo.TermEntry) map[string]int {
	out := map[string]int{}
	for _, e := range log {
		out[e.Key()]++
	}
	return out
}

// contains reports whether log has every entry of other.
func contains(log, other []repo.TermEntry) bool {
	have := counted(log)
	for key, n := range counted(other) {
		if have[key] < n {
			return false
		}
	}
	return true
}

// mergedLog puts the common beginning first, then what remains of the own side,
// then what remains of the other one, see
// 6fc103c9-db48-4e55-b82d-9320b6b71a06:
// ab992b31fab6d1569a39a29104fc36b22632e36a1498947997a289f1da348f33.
func mergedLog(mine, theirs []repo.TermEntry) []repo.TermEntry {
	common := 0
	for common < min(len(mine), len(theirs)) && mine[common].Key() == theirs[common].Key() {
		common++
	}
	out := slices.Clone(mine)
	have := counted(mine[common:])
	for _, e := range theirs[common:] {
		if have[e.Key()] > 0 {
			have[e.Key()]--
			continue
		}
		out = append(out, e)
	}
	return out
}
