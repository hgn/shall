package repo

import (
	"maps"
	"slices"
	"strings"
)

// state is what a log entry leads to.
type state struct {
	fields  map[string]any // status, group, labels, rationale and custom fields
	links   map[string]bool
	version string
}

// replay returns the state after every entry, keyed by entry ID. The log must
// satisfy the structure rules of 5.1.
func replay(log []Entry) map[string]state {
	states := make(map[string]state, len(log))
	for _, e := range log {
		s := state{fields: map[string]any{}, links: map[string]bool{}}
		// A merge entry is relative to its first predecessor only.
		if len(e.Prev) > 0 {
			prev := states[e.Prev[0]]
			s.fields, s.links = maps.Clone(prev.fields), maps.Clone(prev.links)
		}
		maps.Copy(s.fields, e.Set)
		for _, l := range e.LinkRemove {
			delete(s.links, l)
		}
		for _, l := range e.LinkAdd {
			s.links[l] = true
		}
		s.version = e.Version
		states[e.ID] = s
	}
	return states
}

// replayDiff returns the names of the parts in which the replayed log differs
// from the state in the file.
func replayDiff(req *Requirement) []string {
	s := replay(req.Log)[req.Log[len(req.Log)-1].ID]
	var diff []string
	want := stateFields(req)
	keys := map[string]any{}
	maps.Copy(keys, want)
	maps.Copy(keys, s.fields)
	for _, k := range slices.Sorted(maps.Keys(keys)) {
		a, aok := want[k]
		b, bok := s.fields[k]
		if aok != bok || !equalValue(a, b) {
			diff = append(diff, k)
		}
	}
	links := map[string]bool{}
	for _, l := range req.Links {
		links[l.String()] = true
	}
	if !maps.Equal(links, s.links) {
		diff = append(diff, "links")
	}
	if s.version != req.Version() {
		diff = append(diff, "version")
	}
	return diff
}

// stateFields returns the fields outside content in the form of a set table.
func stateFields(r *Requirement) map[string]any {
	m := map[string]any{
		"status":    r.Status,
		"group":     anyList(r.Group),
		"labels":    anyList(r.Labels),
		"rationale": r.Rationale,
	}
	maps.Copy(m, r.Fields)
	return m
}

func equalValue(a, b any) bool {
	al, aok := a.([]any)
	bl, bok := b.([]any)
	if aok || bok {
		return aok && bok && slices.Equal(al, bl)
	}
	return a == b
}

// ContentMessages returns the messages of the entries that changed the content
// after the given version was last current, oldest first.
func ContentMessages(req *Requirement, version string) []string {
	byID := map[string]*Entry{}
	for i := range req.Log {
		byID[req.Log[i].ID] = &req.Log[i]
	}
	// Everything that led to the last entry carrying the version is already known
	// to whoever recorded the anchor.
	known := map[string]bool{}
	var mark func(id string)
	mark = func(id string) {
		if e := byID[id]; e != nil && !known[id] {
			known[id] = true
			for _, p := range e.Prev {
				mark(p)
			}
		}
	}
	for _, e := range slices.Backward(req.Log) {
		if e.Version == version {
			mark(e.ID)
			break
		}
	}
	out := []string{}
	for _, e := range req.Log {
		if known[e.ID] {
			continue
		}
		if len(e.Prev) > 0 && byID[e.Prev[0]] != nil && byID[e.Prev[0]].Version == e.Version {
			continue
		}
		out = append(out, strings.TrimSpace(e.Message))
	}
	return out
}
