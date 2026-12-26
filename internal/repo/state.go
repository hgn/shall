package repo

import (
	"cmp"
	"maps"
	"slices"
	"strings"
)

// At returns the repository as the snapshot froze it: every requirement it names
// after replaying its log up to the named entry, the configuration it holds and
// the partners at the commits named there. The findings are the partners that
// are missing.
func (r *Repository) At(s *Snapshot, partners Resolver) (*Repository, []Finding) {
	out := &Repository{Config: *s.Frozen, Requirements: map[string]*Requirement{}}
	for _, l := range s.Lines {
		if req := r.Requirements[l.ID]; req != nil {
			if then := req.after(l.Entry); then != nil {
				out.Requirements[l.ID] = then
			}
		}
	}
	var external External
	switch {
	case len(out.Config.Remotes) == 0:
	case partners == nil:
		for _, rm := range out.Config.Remotes {
			external.Errors = append(external.Errors, MissingPartner(rm.Name, rm.Commit))
		}
	default:
		external = partners(&out.Config)
	}
	out.Foreign, out.incomplete = external.Foreign, len(external.Errors) > 0
	// Short forms have to be unique among what a command can be given today.
	ids := slices.Concat(r.AllIDs(), slices.Collect(maps.Keys(out.Foreign)))
	slices.Sort(ids)
	out.allIDs = slices.Compact(ids)
	return out, external.Errors
}

// after returns the requirement as it was after the log entry, nil if the files
// do not tell.
func (req *Requirement) after(entry string) *Requirement {
	// The log then held the entry and everything that leads to it.
	known := map[string]bool{entry: true}
	var log []Entry
	for _, e := range slices.Backward(req.Log) {
		if known[e.ID] {
			log = append(log, e)
			for _, p := range e.Prev {
				known[p] = true
			}
		}
	}
	slices.Reverse(log)
	if len(log) == 0 || log[len(log)-1].ID != entry {
		return nil
	}
	states, _ := replay(log)
	st := states[entry]
	content, ok := req.ContentOf(st.version)
	if !ok {
		return nil
	}
	then := &Requirement{
		ID: req.ID, Group: []string{}, Labels: []string{}, Fields: map[string]any{},
		Content: content, Log: log, Versions: req.Versions, Files: req.Files,
	}
	for k, v := range st.fields {
		switch k {
		case "status":
			then.Status, _ = v.(string)
		case "rationale":
			then.Rationale, _ = v.(string)
		case "group":
			then.Group = stringList(v)
		case "labels":
			then.Labels = stringList(v)
		case attachmentKey:
			then.Attachments = toAttachments(v)
		default:
			then.Fields[k] = v
		}
	}
	// The current content is not a file in versions/ of its own.
	if st.version != req.Version() {
		then.Versions = maps.Clone(req.Versions)
		then.Versions[req.Version()] = req.Content
	}
	for _, s := range slices.Sorted(maps.Keys(st.links)) {
		if l, ok := ParseLink(s); ok {
			then.Links = append(then.Links, l)
		}
	}
	return then
}

func stringList(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, e := range list {
		s, _ := e.(string)
		out = append(out, s)
	}
	return out
}

// Affected returns, for every requirement of after that needs a second look, the
// links that lead to the cause: it is draft or active there, refines or depends
// on a requirement whose
// content differs from before, or that became rejected or retired, while its own
// content is the same. Write commands and the comparison of snapshots share
// this.
func Affected(before, after *Repository) map[string][]Link {
	causes := map[string]bool{}
	cause := func(id string) bool {
		c, ok := causes[id]
		if !ok {
			a, b := before.Lookup(id), after.Lookup(id)
			c = a != nil && b != nil &&
				(a.Version() != b.Version() || (b.Ended() && a.Status != b.Status))
			causes[id] = c
		}
		return c
	}
	out := map[string][]Link{}
	for id, req := range after.Requirements {
		if !req.Binding() {
			continue
		}
		var links []Link
		for _, l := range req.Links {
			if l.Type != "replaces" && cause(l.Target) {
				links = append(links, l)
			}
		}
		if len(links) == 0 {
			continue
		}
		if old := before.Requirements[id]; old != nil && old.Version() == req.Version() {
			out[id] = SortLinks(links)
		}
	}
	return out
}

// compareLinks orders links by type and target, as they are stored.
func compareLinks(a, b Link) int {
	return cmp.Or(strings.Compare(a.Type, b.Type), strings.Compare(a.Target, b.Target))
}

// SortLinks returns the links in the order they are stored in.
func SortLinks(links []Link) []Link {
	links = slices.Clone(links)
	slices.SortFunc(links, compareLinks)
	return links
}

// Differences names everything outside content in which two states of a
// requirement differ, links included. Each state comes with the configuration
// it belongs to, which gives a field that it lacks its default.
func Differences(ca *Config, a *Requirement, cb *Config, b *Requirement) []string {
	out := []string{}
	add := func(name string, differs bool) {
		if differs {
			out = append(out, name)
		}
	}
	add("status", a.Status != b.Status)
	add("group", !slices.Equal(a.Group, b.Group))
	add("labels", !slices.Equal(a.Labels, b.Labels))
	add("rationale", a.Rationale != b.Rationale)
	add("attachment", !slices.Equal(a.Attachments, b.Attachments))
	names := map[string]bool{}
	for _, m := range []map[string]any{a.Fields, b.Fields} {
		for k := range m {
			names[k] = true
		}
	}
	// A field that no state holds differs only if its default does. One that
	// only one side declares has no value on the other, and is no change.
	for name, f := range ca.Fields {
		if _, both := cb.Fields[name]; both && !f.Content {
			names[name] = true
		}
	}
	value := func(c *Config, req *Requirement, name string) any {
		if v, ok := req.Fields[name]; ok {
			return v
		}
		return c.Fields[name].Default
	}
	for _, name := range slices.Sorted(maps.Keys(names)) {
		add(name, value(ca, a, name) != value(cb, b, name))
	}
	add("links", !slices.Equal(SortLinks(a.Links), SortLinks(b.Links)))
	return out
}

// LostTargets refuses a result in which a link target can no longer be found,
// which was found before. The checks cannot: they pass over unknown targets
// while a partner is missing.
func LostTargets(result *Repository, before ...*Repository) []Finding {
	var out []Finding
	for _, id := range result.IDs() {
		for _, l := range result.Requirements[id].Links {
			if result.Lookup(l.Target) == nil && result.incomplete &&
				slices.ContainsFunc(before, func(r *Repository) bool {
					return r.Lookup(l.Target) != nil
				}) {
				out = append(out, finding("link-target", result.ShortID(id)+" "+l.Type+" "+
					result.ShortID(l.Target)+": the target would be lost, and a missing partner "+
					"does not allow to tell whether it exists", id))
			}
		}
	}
	return out
}
