package repo

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Finding is an error or a notice of section 7.
type Finding struct {
	Code    string   `json:"code"`
	Message string   `json:"message"`
	IDs     []string `json:"ids"`

	// Target is the other end of the link a notice is about.
	Target string `json:"-"`
}

// finding builds a Finding, leaving out empty IDs.
func finding(code, message string, ids ...string) Finding {
	list := []string{}
	for _, id := range ids {
		if id != "" {
			list = append(list, id)
		}
	}
	return Finding{Code: code, Message: message, IDs: list}
}

// Load decodes a snapshot and runs all checks. Problems with the files are
// returned as findings; the repository then holds what could be read. The error
// is only set for a repository that must not be worked on at all.
func Load(snap Snapshot, partners Resolver) (r *Repository, errs, notices []Finding, err error) {
	r, errs, directories, external, err := check(snap, nil, nil, partners)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, id := range r.IDs() {
		if !broken(directories[id]) {
			notices = append(notices, r.notices(r.Requirements[id])...)
		}
	}
	return r, errs, append(notices, external.Notices...), nil
}

// Validate is Load without the notices, for reading many snapshots: the
// requirement directories that keys names are taken from the cache.
func Validate(snap Snapshot, keys map[string]string, cache *Cache, partners Resolver) (
	*Repository, []Finding, error,
) {
	r, errs, _, _, err := check(snap, keys, cache, partners)
	return r, errs, err
}

func broken(d *directory) bool {
	return slices.ContainsFunc(d.decode, func(f Finding) bool { return f.Code == "format" })
}

func check(snap Snapshot, keys map[string]string, cache *Cache, partners Resolver) (
	*Repository, []Finding, map[string]*directory, External, error,
) {
	var external External
	r, errs, directories, err := decode(snap, keys, cache)
	if err != nil {
		return nil, nil, nil, external, err
	}
	switch {
	case len(r.Config.Remotes) == 0:
	case partners == nil:
		for _, rm := range r.Config.Remotes {
			external.Errors = append(external.Errors, MissingPartner(rm.Name, rm.Commit))
		}
	default:
		external = partners(&r.Config)
	}
	r.Foreign, r.incomplete = external.Foreign, len(external.Errors) > 0
	errs = append(errs, external.Errors...)
	errs = append(errs, r.checkConfig()...)
	errs = append(errs, checkAttributes(snap)...)
	errs = append(errs, r.checkIndex(snap)...)
	for _, id := range r.IDs() {
		if broken(directories[id]) {
			continue
		}
		req := r.Requirements[id]
		errs = append(errs, r.checkDeclared(req)...)
		errs = append(errs, directories[id].local...)
		errs = append(errs, r.checkLinks(req)...)
	}
	errs = append(errs, r.checkCycles()...)
	return r, errs, directories, external, nil
}

// MissingPartner is the finding for a partner that has not been fetched.
func MissingPartner(name, commit string) Finding {
	return finding("remote-missing", fmt.Sprintf(
		"partner %q has not been fetched at %s (shall sync fetches it)", name,
		MarkCommit(commit, ShortHash)))
}

// NewFinding builds a finding for callers outside of this package.
func NewFinding(code, message string, ids ...string) Finding {
	return finding(code, message, ids...)
}

func (r *Repository) checkConfig() []Finding {
	var out []Finding
	for _, g := range r.Config.Groups {
		if len(g) > 1 && !r.Config.HasGroup(g[:len(g)-1]) {
			out = append(out, finding("undeclared", fmt.Sprintf(
				"group %q is declared but its parent %q is not",
				JoinGroup(g), JoinGroup(g[:len(g)-1]))))
		}
	}
	return out
}

func (r *Repository) checkDeclared(req *Requirement) []Finding {
	var out []Finding
	seen := map[string]bool{}
	add := func(code, msg string) {
		if !seen[msg] {
			seen[msg] = true
			out = append(out, finding(code, msg, req.ID))
		}
	}
	if len(req.Group) > 0 && !r.Config.HasGroup(req.Group) {
		add("undeclared", fmt.Sprintf("group %q is not declared", JoinGroup(req.Group)))
	}
	for _, l := range req.Labels {
		if !slices.Contains(r.Config.Labels, l) {
			add("undeclared", fmt.Sprintf("label %q is not declared", l))
		}
	}
	// Custom fields are checked in the history too: the log and the old versions
	// cannot be interpreted without the declaration.
	field := func(name string, v any, inContent bool) {
		f, ok := r.Config.Fields[name]
		switch {
		case !ok:
			add("undeclared", fmt.Sprintf("field %q is not declared", name))
		case TypeOf(v) != f.Type:
			add("format", fmt.Sprintf("field %q must be of type %s", name, f.Type))
		case f.Content != inContent:
			add("format", fmt.Sprintf("field %q is in the wrong section", name))
		}
	}
	content := func(c map[string]any) {
		for _, k := range slices.Sorted(maps.Keys(c)) {
			if strings.HasPrefix(k, "x-") {
				field(k, c[k], true)
			}
		}
	}
	for _, k := range slices.Sorted(maps.Keys(req.Fields)) {
		field(k, req.Fields[k], false)
	}
	content(req.Content)
	for _, v := range slices.Sorted(maps.Keys(req.Versions)) {
		content(req.Versions[v])
	}
	for _, e := range req.Log {
		for _, k := range slices.Sorted(maps.Keys(e.Set)) {
			if strings.HasPrefix(k, "x-") {
				field(k, e.Set[k], false)
			}
		}
	}
	return out
}

func checkLog(req *Requirement) []Finding {
	var hashes, structure []Finding
	add := func(dst *[]Finding, code, format string, args ...any) {
		*dst = append(*dst, finding(code, fmt.Sprintf(format, args...), req.ID))
	}
	if len(req.Log) == 0 {
		add(&structure, "log-structure", "the log is empty")
		return structure
	}
	seen := map[string]bool{}
	named := map[string]bool{}
	for i := range req.Log {
		e := &req.Log[i]
		if h, err := e.Hash(); err != nil || h != e.ID {
			add(&hashes, "log-hash", "log entry %d (%s) does not match its ID", i+1,
				MarkHash(e.ID, req.entryIDs()))
		}
		switch {
		case i == 0 && len(e.Prev) != 0:
			add(&structure, "log-structure", "the first log entry must have an empty prev")
		case i > 0 && len(e.Prev) == 0:
			add(&structure, "log-structure", "log entry %d is a second first entry", i+1)
		case len(e.Prev) > 2:
			add(&structure, "log-structure", "log entry %d has more than two predecessors", i+1)
		case len(e.Prev) == 2 && e.Prev[0] == e.Prev[1]:
			add(&structure, "log-structure", "log entry %d names a predecessor twice", i+1)
		}
		for _, p := range e.Prev {
			if !seen[p] {
				add(&structure, "log-structure",
					"log entry %d names %s, which does not stand before it", i+1,
					MarkHash(p, req.entryIDs()))
			}
			named[p] = true
		}
		if seen[e.ID] {
			add(&structure, "log-structure", "log entry %d repeats the ID %s", i+1,
				MarkHash(e.ID, req.entryIDs()))
		}
		seen[e.ID] = true
	}
	for i, e := range req.Log[:len(req.Log)-1] {
		if !named[e.ID] {
			add(&structure, "log-structure",
				"log entry %d is a second head, only the last entry may be unnamed", i+1)
		}
	}

	out := append(hashes, structure...)
	current := req.Version()
	for _, v := range req.LogVersions() {
		if _, ok := req.Versions[v]; !ok && v != current {
			add(&out, "version-missing", "version %s is named in the log but has no content",
				MarkHash(v, req.LogVersions()))
		}
	}
	for _, v := range slices.Sorted(maps.Keys(req.Versions)) {
		if !slices.Contains(req.LogVersions(), v) {
			add(&out, "format", "unneeded file: the log does not name version %s",
				MarkHash(v, req.LogVersions()))
		}
	}
	if len(structure) == 0 {
		diff, problems := replayDiff(req)
		for _, p := range problems {
			add(&out, "log-replay", "%s", p)
		}
		if len(diff) > 0 {
			add(&out, "log-replay", "the log does not lead to the current state: %s differs",
				strings.Join(diff, ", "))
		}
	}
	return out
}

// checkFiles compares the files in attachments/ with the attachments that the
// current state, the old versions and the log name.
func checkFiles(req *Requirement) []Finding {
	needed := map[string]string{} // hash -> name of one attachment
	need := func(list []Attachment) {
		for _, a := range list {
			needed[a.Hash] = a.Name
		}
	}
	need(req.Attachments)
	need(ContentAttachments(req.Content))
	for _, c := range req.Versions {
		need(ContentAttachments(c))
	}
	for _, e := range req.Log {
		need(toAttachments(e.Set[attachmentKey]))
	}
	var out []Finding
	for _, h := range slices.Sorted(maps.Keys(needed)) {
		if _, ok := req.Files[h]; !ok {
			out = append(out, finding("attachment-missing", fmt.Sprintf(
				"the file %s of attachment %q does not exist", MarkOther(h), needed[h]), req.ID))
		}
	}
	for _, h := range slices.Sorted(maps.Keys(req.Files)) {
		if _, ok := needed[h]; !ok {
			out = append(out, finding("format",
				fmt.Sprintf("unneeded file %s", AttachmentPath(req.ID, h)), req.ID))
		}
	}
	return out
}

func (r *Repository) checkLinks(req *Requirement) []Finding {
	var out []Finding
	seen := map[string]bool{}
	for _, l := range req.Links {
		target := r.Lookup(l.Target)
		switch {
		case target == nil && r.incomplete:
		case target == nil:
			out = append(out, finding("link-target", fmt.Sprintf(
				"%s: the target %s does not exist", l.Type, r.ShortID(l.Target)), req.ID))
		case !slices.Contains(target.LogVersions(), l.Version):
			out = append(out, finding("link-target", fmt.Sprintf(
				"%s: %s has no version %s", l.Type, r.ShortID(l.Target),
				MarkHash(l.Version, target.LogVersions())), req.ID))
		}
		key := l.Type + " " + l.Target
		if seen[key] {
			out = append(out, finding("link-duplicate", fmt.Sprintf(
				"two %s links to %s", l.Type, r.ShortID(l.Target)), req.ID))
		}
		seen[key] = true
	}
	return out
}

// checkCycles reports one finding for every back edge of a depth first search.
func (r *Repository) checkCycles() []Finding {
	const (
		unseen = iota
		active
		done
	)
	var out []Finding
	state := map[string]int{}
	var stack []string
	var visit func(id string)
	visit = func(id string) {
		state[id] = active
		stack = append(stack, id)
		for _, l := range r.Lookup(id).Links {
			if r.Lookup(l.Target) == nil {
				continue
			}
			switch state[l.Target] {
			case unseen:
				visit(l.Target)
			case active:
				members := slices.Clone(stack[slices.Index(stack, l.Target):])
				// A cycle among partners is not ours to report.
				if !slices.ContainsFunc(members, func(m string) bool {
					return r.Requirements[m] != nil
				}) {
					continue
				}
				var names []string
				for _, m := range append(members, l.Target) {
					names = append(names, r.ShortID(m))
				}
				out = append(out, finding("link-cycle",
					"links form a cycle: "+strings.Join(names, " -> "), members...))
			}
		}
		stack = stack[:len(stack)-1]
		state[id] = done
	}
	for _, id := range r.IDs() {
		if state[id] == unseen {
			visit(id)
		}
	}
	return out
}

func (r *Repository) notices(req *Requirement) []Finding {
	var out []Finding
	for _, l := range req.Links {
		target := r.Lookup(l.Target)
		if target == nil {
			continue
		}
		if cur := target.Version(); cur != l.Version {
			f := finding("unresolved", fmt.Sprintf("%s %s, now %s", l.Type,
				r.ShortAnchor(l.Target, l.Version), r.ShortAnchor(l.Target, cur)), req.ID)
			f.Target = target.ID
			out = append(out, f)
		}
		binding := req.Status == "draft" || req.Status == "active"
		ended := target.Status == "rejected" || target.Status == "retired"
		if binding && ended && l.Type != "replaces" {
			f := finding("inactive-target", fmt.Sprintf("%s %s, which is %s", l.Type,
				r.ShortAnchor(l.Target, l.Version), target.Status), req.ID)
			f.Target = target.ID
			out = append(out, f)
		}
	}
	return out
}
