package repo

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
)

// state is what a log entry leads to.
type state struct {
	fields  map[string]any // status, group, labels, rationale, attachments and custom fields
	links   map[string]bool
	version string
}

// replay returns the state after every entry, keyed by entry ID, and the link
// changes that do not fit their predecessor. The log must satisfy the structure
// rules of 5.1.
func replay(log []Entry) (map[string]state, []string) {
	states := make(map[string]state, len(log))
	var problems []string
	for i, e := range log {
		s := state{fields: map[string]any{}, links: map[string]bool{}}
		// A merge entry is relative to its first predecessor only.
		if len(e.Prev) > 0 {
			prev := states[e.Prev[0]]
			s.fields, s.links = maps.Clone(prev.fields), maps.Clone(prev.links)
		}
		maps.Copy(s.fields, e.Set)
		// A missing attachment list is equal to an empty one.
		if l, ok := s.fields[attachmentKey].([]any); ok && len(l) == 0 {
			delete(s.fields, attachmentKey)
		}
		for _, l := range e.LinkRemove {
			if !s.links[l] {
				problems = append(problems,
					fmt.Sprintf("log entry %d removes a link that does not exist", i+1))
			}
			delete(s.links, l)
		}
		for _, l := range e.LinkAdd {
			if s.links[l] {
				problems = append(problems,
					fmt.Sprintf("log entry %d adds a link that exists already", i+1))
			}
			s.links[l] = true
		}
		s.version = e.Version
		states[e.ID] = s
	}
	return states, problems
}

// replayDiff returns the names of the parts in which the replayed log differs
// from the state in the file, and the problems found on the way.
func replayDiff(req *Requirement) (diff, problems []string) {
	states, problems := replay(req.Log)
	s := states[req.Log[len(req.Log)-1].ID]
	want := stateFields(req)
	keys := map[string]any{}
	maps.Copy(keys, want)
	maps.Copy(keys, s.fields)
	for _, k := range slices.Sorted(maps.Keys(keys)) {
		a, aok := want[k]
		b, bok := s.fields[k]
		if aok != bok || !reflect.DeepEqual(a, b) {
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
	return diff, problems
}

// stateFields returns the fields outside content in the form of a set table.
func stateFields(r *Requirement) map[string]any {
	m := map[string]any{
		"status":    r.Status,
		"group":     anyList(r.Group),
		"labels":    anyList(r.Labels),
		"rationale": r.Rationale,
	}
	if len(r.Attachments) > 0 {
		m[attachmentKey] = AttachmentList(r.Attachments)
	}
	maps.Copy(m, r.Fields)
	return m
}

// ContentMessages returns the messages of the entries that changed the content
// and are not part of what led to the given version, in the order of the log.
func ContentMessages(req *Requirement, version string) []string {
	byID := map[string]*Entry{}
	for i := range req.Log {
		byID[req.Log[i].ID] = &req.Log[i]
	}
	// Everything that led to an entry carrying the version counts as known to
	// whoever recorded the anchor. All such entries: they may be on branches, and
	// copies differ in which of them stands last.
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
	for _, e := range req.Log {
		if e.Version == version {
			mark(e.ID)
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

// NewEntry returns a log entry that leads from the state of old to the one of
// cur, without prev and ID. old is nil for a new requirement.
func NewEntry(old, cur *Requirement) Entry {
	entry := Entry{Prev: []string{}, Version: cur.Version(), Set: map[string]any{}}
	set := func(key string, v any, changed bool) {
		if old == nil || changed {
			entry.Set[key] = v
		}
	}
	var prev Requirement
	if old != nil {
		prev = *old
	}
	set("status", cur.Status, cur.Status != prev.Status)
	set("group", anyList(cur.Group), !slices.Equal(cur.Group, prev.Group))
	set("labels", anyList(cur.Labels), !slices.Equal(cur.Labels, prev.Labels))
	set("rationale", cur.Rationale, cur.Rationale != prev.Rationale)
	// A new requirement has no attachments, and a missing list equals an empty one.
	if !slices.Equal(cur.Attachments, prev.Attachments) {
		entry.Set[attachmentKey] = AttachmentList(cur.Attachments)
	}
	for k, v := range cur.Fields {
		p, had := prev.Fields[k]
		set(k, v, !had || p != v)
	}
	for _, l := range cur.Links {
		if !slices.Contains(prev.Links, l) {
			entry.LinkAdd = append(entry.LinkAdd, l.String())
		}
	}
	for _, l := range prev.Links {
		if !slices.Contains(cur.Links, l) {
			entry.LinkRemove = append(entry.LinkRemove, l.String())
		}
	}
	slices.Sort(entry.LinkAdd)
	slices.Sort(entry.LinkRemove)
	return entry
}
