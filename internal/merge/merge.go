// Package merge combines two states of a Shall repository requirement by
// requirement (section 8.5 of the specification).
package merge

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/hgn/shall/internal/repo"
)

// Side is one of the three states of a merge.
type Side struct {
	Files repo.Tree
	Repo  *repo.Repository
}

// Input is what a merge works on.
type Input struct {
	Base, Mine, Theirs Side
	// Decisions holds the decisions on conflicting requirements, by ID.
	Decisions map[string]Decision
	// TermDecisions holds those on terms, by the folded term.
	TermDecisions map[string]TermDecision
	// The log entry of a decision.
	Author, Agent string
	Date          time.Time
	// Newer returns the later of two commits of a partner, "" if neither
	// descends from the other.
	Newer func(url, a, b string) string
	// Needs reports whether the partner holds one of the requirements.
	Needs func(remote repo.Remote, ids []string) bool
}

// Decision settles one conflict.
type Decision struct {
	Theirs  bool   // whose state is selected
	Message string // why, for the log entry
	// Change may alter the selected state before it is recorded. The
	// configuration holds the fields declared on either side.
	Change func(*repo.Config, *repo.Requirement) error
}

// Conflict is a requirement that both sides changed.
type Conflict struct {
	ID           string
	Mine, Theirs *repo.Requirement
}

// Result holds shall.toml, shall.index and everything below requirements/,
// snapshots/ and terms/. An
// undecided conflict is filled with the own state, so that the rest can be
// checked, but such a result must not be committed.
type Result struct {
	Files     map[string][]byte
	Conflicts []Conflict // all of them, decided or not
	Undecided []string
	Changed   []string // requirements decided by a log entry

	TermConflicts []TermConflict // all of them, decided or not
}

// Declaration is returned if both sides declare the same thing differently.
type Declaration struct{ What string }

func (d *Declaration) Error() string {
	return d.What + " is declared differently on both sides, change it on one of them"
}

func directory(files repo.Tree, id string) map[string][]byte {
	prefix := repo.RequirementsDir + "/" + id + "/"
	out := map[string][]byte{}
	for p, data := range files {
		if strings.HasPrefix(p, prefix) {
			out[p] = data
		}
	}
	return out
}

func head(req *repo.Requirement) string { return req.Log[len(req.Log)-1].ID }

func has(req *repo.Requirement, entry string) bool {
	return slices.ContainsFunc(req.Log, func(e repo.Entry) bool { return e.ID == entry })
}

// lacking returns the entries of other that req does not have, in their order.
func lacking(req, other *repo.Requirement) []repo.Entry {
	var out []repo.Entry
	for _, e := range other.Log {
		if !has(req, e.ID) {
			out = append(out, e)
		}
	}
	return out
}

// Merge combines the two sides. Both have to be valid.
func Merge(in Input) (*Result, error) {
	res := &Result{Files: map[string][]byte{}}
	merged := map[string]*repo.Requirement{}
	ids := map[string]bool{}
	for id := range in.Mine.Repo.Requirements {
		ids[id] = true
	}
	for id := range in.Theirs.Repo.Requirements {
		ids[id] = true
	}
	for _, id := range slices.Sorted(maps.Keys(ids)) {
		mine, theirs := in.Mine.Repo.Requirements[id], in.Theirs.Repo.Requirements[id]
		take := func(s Side, req *repo.Requirement) {
			maps.Copy(res.Files, directory(s.Files, id))
			merged[id] = req
		}
		switch {
		case theirs == nil:
			take(in.Mine, mine)
		case mine == nil:
			take(in.Theirs, theirs)
		case head(mine) == head(theirs):
			// The logs agree. Take over files that only one side rewrote.
			if maps.EqualFunc(directory(in.Mine.Files, id), directory(in.Base.Files, id),
				bytes.Equal) {
				take(in.Theirs, theirs)
			} else {
				take(in.Mine, mine)
			}
			// The same entries, which an earlier merge may have put in another order.
			res.Files[repo.LogPath(id)] = mine.LogData
		case has(theirs, head(mine)):
			take(in.Theirs, theirs)
			// The entries of the own side keep their bytes and place.
			if !bytes.HasPrefix(theirs.LogData, mine.LogData) {
				res.Files[repo.LogPath(id)] = repo.AppendLog(mine.LogData, lacking(mine, theirs)...)
			}
		case has(mine, head(theirs)):
			take(in.Mine, mine)
		default:
			res.Conflicts = append(res.Conflicts, Conflict{id, mine, theirs})
			decision, decided := in.Decisions[id]
			if !decided {
				res.Undecided = append(res.Undecided, id)
				take(in.Mine, mine)
				continue
			}
			req, err := decide(in, res.Files, id, decision)
			if err != nil {
				return nil, err
			}
			merged[id] = req
			res.Changed = append(res.Changed, id)
		}
	}
	if err := mergeTerms(in, res); err != nil {
		return nil, err
	}
	config, err := mergeConfig(in, merged)
	if err != nil {
		return nil, err
	}
	res.Files[repo.ConfigFile] = repo.EncodeConfig(config)
	// Keep the bytes of a side that has the same declarations.
	for _, s := range []Side{in.Mine, in.Theirs} {
		if bytes.Equal(res.Files[repo.ConfigFile], repo.EncodeConfig(&s.Repo.Config)) {
			res.Files[repo.ConfigFile] = s.Files[repo.ConfigFile]
			break
		}
	}
	// The snapshots of both sides are kept, they are never changed.
	for _, s := range []Side{in.Theirs, in.Mine} {
		for p, data := range s.Files {
			if strings.HasPrefix(p, repo.SnapshotsDir+"/") {
				res.Files[p] = data
			}
		}
	}
	heads := map[string]string{}
	for id, req := range merged {
		heads[id] = head(req)
	}
	res.Files[repo.IndexFile] = repo.EncodeIndex(heads)
	return res, nil
}

// decide writes a requirement that keeps the logs of both sides and ends in the
// state of one of them.
func decide(in Input, files map[string][]byte, id string, d Decision) (
	*repo.Requirement, error,
) {
	mine, theirs := in.Mine.Repo.Requirements[id], in.Theirs.Repo.Requirements[id]
	chosen := mine
	if d.Theirs {
		chosen = theirs
	}
	// old is the state of the first predecessor with everything both sides know.
	old := mine.Clone()
	if old.Versions == nil {
		old.Versions = map[string]map[string]any{}
	}
	added := lacking(mine, theirs)
	old.Log = append(old.Log, added...)
	cur := old.Clone()
	cur.Status, cur.Group, cur.Labels = chosen.Status, chosen.Group, chosen.Labels
	cur.Rationale, cur.Attachments, cur.Links = chosen.Rationale, chosen.Attachments, chosen.Links
	cur.Content = maps.Clone(chosen.Content)
	cur.Group, cur.Labels = slices.Clone(cur.Group), slices.Clone(cur.Labels)
	cur.Attachments, cur.Links = slices.Clone(cur.Attachments), slices.Clone(cur.Links)
	cur.Fields = maps.Clone(chosen.Fields)
	// A field one side does not know yet counts as its default.
	for name := range mine.Fields {
		if _, ok := cur.Fields[name]; !ok {
			f, declared := in.Mine.Repo.Config.Fields[name]
			if !declared {
				return nil, &Declaration{"field " + name}
			}
			cur.Fields[name] = f.Default
		}
	}

	if d.Change != nil {
		fields := maps.Clone(in.Theirs.Repo.Config.Fields)
		maps.Copy(fields, in.Mine.Repo.Config.Fields)
		if err := d.Change(&repo.Config{Fields: fields}, cur); err != nil {
			return nil, err
		}
	}

	entry := repo.NewEntry(old, cur)
	entry.Prev = []string{head(mine), head(theirs)}
	entry.Author, entry.Agent, entry.Message, entry.Date = in.Author, in.Agent, d.Message, in.Date
	var err error
	if entry.ID, err = entry.Hash(); err != nil {
		return nil, fmt.Errorf("hash the log entry: %w", err)
	}
	cur.Log = append(cur.Log, entry)
	cur.LogData = repo.AppendLog(mine.LogData, append(added, entry)...)

	// Every file of both sides stays, and the two contents become old versions.
	for _, s := range []Side{in.Theirs, in.Mine} {
		for p, data := range directory(s.Files, id) {
			if p != repo.RequirementPath(id) && p != repo.LogPath(id) {
				files[p] = data
			}
		}
	}
	for _, side := range []*repo.Requirement{mine, theirs} {
		p := repo.VersionPath(id, side.Version())
		if side.Version() != cur.Version() && files[p] == nil {
			files[p] = repo.EncodeContent(side.Content)
		}
	}
	files[repo.RequirementPath(id)] = repo.EncodeRequirement(cur)
	files[repo.LogPath(id)] = cur.LogData
	return cur, nil
}

// pick is the three way rule for one declaration.
func pick[T any](base, mine, theirs T, equal func(a, b T) bool) (T, bool) {
	switch {
	case equal(mine, theirs), equal(theirs, base):
		return mine, true
	case equal(mine, base):
		return theirs, true
	}
	return mine, false
}

func set(base, mine, theirs []string) []string {
	out := []string{}
	all := slices.Concat(base, mine, theirs)
	slices.Sort(all)
	for _, v := range slices.Compact(all) {
		in, m, t := slices.Contains(base, v), slices.Contains(mine, v), slices.Contains(theirs, v)
		if keep, _ := pick(in, m, t, func(a, b bool) bool { return a == b }); keep {
			out = append(out, v)
		}
	}
	return out
}

func mergeConfig(in Input, merged map[string]*repo.Requirement) (*repo.Config, error) {
	base, mine, theirs := &in.Base.Repo.Config, &in.Mine.Repo.Config, &in.Theirs.Repo.Config
	out := &repo.Config{SpecVersion: mine.SpecVersion, Groups: [][]string{},
		Fields: map[string]repo.Field{}}

	joined := func(c *repo.Config) []string {
		var l []string
		for _, g := range c.Groups {
			l = append(l, repo.JoinGroup(g))
		}
		return l
	}
	groups := set(joined(base), joined(mine), joined(theirs))
	out.Labels = set(base.Labels, mine.Labels, theirs.Labels)
	// What was removed on one side stays if it is still needed.
	ids := slices.Sorted(maps.Keys(merged))
	for _, id := range ids {
		req := merged[id]
		for _, l := range req.Labels {
			if !slices.Contains(out.Labels, l) &&
				(slices.Contains(mine.Labels, l) || slices.Contains(theirs.Labels, l)) {
				out.Labels = append(out.Labels, l)
			}
		}
		if len(req.Group) > 0 {
			groups = append(groups, repo.JoinGroup(req.Group))
		}
	}
	slices.Sort(out.Labels)
	for _, g := range groups {
		path := strings.Split(g, ":")
		for n := range path {
			p := path[:n+1]
			if !out.HasGroup(p) && (mine.HasGroup(p) || theirs.HasGroup(p)) {
				out.Groups = append(out.Groups, p)
			}
		}
	}
	slices.SortFunc(out.Groups, slices.Compare)

	names := map[string]bool{}
	for _, c := range []*repo.Config{base, mine, theirs} {
		for n := range c.Fields {
			names[n] = true
		}
	}
	type field struct {
		f  repo.Field
		ok bool
	}
	get := func(c *repo.Config, n string) field {
		f, ok := c.Fields[n]
		return field{f, ok}
	}
	for _, n := range slices.Sorted(maps.Keys(names)) {
		m, t := get(mine, n), get(theirs, n)
		f, ok := pick(get(base, n), m, t, func(a, b field) bool { return a == b })
		if !ok {
			return nil, &Declaration{"field " + n}
		}
		if !f.ok && fieldUsed(merged, n) {
			if f = m; !f.ok {
				f = t
			}
		}
		if f.ok {
			out.Fields[n] = f.f
		}
	}
	return out, mergeRemotes(in, out, merged)
}

func fieldUsed(merged map[string]*repo.Requirement, name string) bool {
	in := func(m map[string]any) bool { _, ok := m[name]; return ok }
	for _, req := range merged {
		if in(req.Fields) || in(req.Content) ||
			slices.ContainsFunc(req.Log, func(e repo.Entry) bool { return in(e.Set) }) {
			return true
		}
		for _, c := range req.Versions {
			if in(c) {
				return true
			}
		}
	}
	return false
}

func mergeRemotes(in Input, out *repo.Config, merged map[string]*repo.Requirement) error {
	base, mine, theirs := in.Base.Repo.Config.Remotes, in.Mine.Repo.Config.Remotes,
		in.Theirs.Repo.Config.Remotes
	get := func(l []repo.Remote, name string) repo.Remote {
		if i := slices.IndexFunc(l, func(r repo.Remote) bool { return r.Name == name }); i >= 0 {
			return l[i]
		}
		return repo.Remote{}
	}
	// The order decides which partner counts: mine first, then new ones.
	var names []string
	for _, r := range slices.Concat(mine, theirs, base) {
		if !slices.Contains(names, r.Name) {
			names = append(names, r.Name)
		}
	}
	var removed []repo.Remote
	for _, n := range names {
		b, m, t := get(base, n), get(mine, n), get(theirs, n)
		r, ok := pick(b, m, t, func(a, b repo.Remote) bool { return a == b })
		if !ok {
			newer := ""
			if m.URL == t.URL && m.Name != "" && t.Name != "" {
				newer = in.Newer(m.URL, m.Commit, t.Commit)
			}
			if newer == "" {
				return &Declaration{"partner " + n}
			}
			r = repo.Remote{Name: n, URL: m.URL, Commit: newer}
		}
		switch {
		case r.Name != "":
			out.Remotes = append(out.Remotes, r)
		case m.Name != "":
			removed = append(removed, m)
		case t.Name != "":
			removed = append(removed, t)
		}
	}
	// A removed partner stays if links need it.
	var foreign []string
	for _, req := range merged {
		for _, l := range req.Links {
			if merged[l.Target] == nil {
				foreign = append(foreign, l.Target)
			}
		}
	}
	for _, r := range removed {
		if len(foreign) > 0 && in.Needs(r, foreign) {
			out.Remotes = append(out.Remotes, r)
		}
	}
	return nil
}
