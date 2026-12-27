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
	names := map[string]bool{}
	for k := range mine {
		names[k] = true
	}
	for k := range theirs {
		names[k] = true
	}
	for _, key := range slices.Sorted(maps.Keys(names)) {
		m, t := mine[key], theirs[key]
		take := func(s Side, term *repo.Term) {
			p := repo.TermPath(term.Term)
			res.Files[p] = s.Files[p]
		}
		// See aa173218-0360-480c-9cdf-af7e5fa4ffb6:
		// d1f781534ddecd21dca9eaf5175887b40ad8e53c41a2bc1362df5a92abed2a21.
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
				i := len(merged.Log) - 1
				for merged.Log[i].Key() != end.Key() {
					i--
				}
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

func keys(log []repo.TermEntry) map[string]bool {
	out := map[string]bool{}
	for _, e := range log {
		out[e.Key()] = true
	}
	return out
}

// contains reports whether log has every entry of other.
func contains(log, other []repo.TermEntry) bool {
	have := keys(log)
	return !slices.ContainsFunc(other, func(e repo.TermEntry) bool { return !have[e.Key()] })
}

// mergedLog puts the common beginning first, then what remains of the own side,
// then what the other side has that is not there yet, see
// 6fc103c9-db48-4e55-b82d-9320b6b71a06:
// 5d2ce2f6d8a1461df7a0ba7a88c525e15b21067fe74d7fc38445992480d3577c.
func mergedLog(mine, theirs []repo.TermEntry) []repo.TermEntry {
	out := slices.Clone(mine)
	have := keys(mine)
	for _, e := range theirs {
		if !have[e.Key()] {
			have[e.Key()] = true
			out = append(out, e)
		}
	}
	return out
}
