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
	// Terms is only set for findings about terms.
	Terms []string `json:"terms,omitempty"`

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
	// See 390be0ce-b420-4807-b6b8-dcbd7b8d0cd5:
	// e5c08b2f13ed1596041c1a38205bfb6bd98b060208b173bfcb52e69250627b3a.
	slices.Sort(list)
	return Finding{Code: code, Message: message, IDs: list}
}

// Load decodes a tree and runs all checks. Problems with the files are
// returned as findings; the repository then holds what could be read. The error
// is only set for a repository that must not be worked on at all.
func Load(snap Tree, partners Resolver) (r *Repository, errs, notices []Finding, err error) {
	r, errs, directories, external, err := check(snap, nil, nil, partners)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, id := range r.IDs() {
		if !broken(directories[id]) {
			notices = append(notices, r.notices(r.Requirements[id])...)
		}
	}
	notices = append(notices, r.snapshotNames()...)
	return r, errs, append(notices, external.Notices...), nil
}

// Validate is Load without the notices, for reading many snapshots: the
// requirement directories that keys names are taken from the cache.
func Validate(snap Tree, keys map[string]string, cache *Cache, partners Resolver) (
	*Repository, []Finding, error,
) {
	r, errs, _, _, err := check(snap, keys, cache, partners)
	return r, errs, err
}

func broken(d *directory) bool {
	return slices.ContainsFunc(d.decode, func(f Finding) bool { return f.Code == "format" })
}

func check(snap Tree, keys map[string]string, cache *Cache, partners Resolver) (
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
	// Without the configuration the partners are unknown too.
	r.Foreign, r.incomplete = external.Foreign, len(external.Errors) > 0 || r.Config.unread
	r.PartnerTerms = external.Terms
	errs = append(errs, external.Errors...)
	errs = append(errs, r.checkConfig()...)
	errs = append(errs, checkAttributes(snap)...)
	index := r.checkIndex(snap, directories)
	errs = append(errs, index...)
	gone := r.reportedMissing(index, directories)
	for _, id := range r.IDs() {
		if broken(directories[id]) {
			continue
		}
		req := r.Requirements[id]
		if !r.Config.unread {
			errs = append(errs, r.checkDeclared(req)...)
		}
		errs = append(errs, directories[id].local...)
		errs = append(errs, r.checkLinks(req, directories)...)
	}
	errs = append(errs, r.checkCycles()...)
	errs = append(errs, r.checkDuplicates()...)
	snapshots := decodeSnapshots(snap, keys, cache)
	r.Snapshots = snapshots.list
	errs = append(errs, snapshots.findings...)
	errs = append(errs, r.checkRefs(snapshots, directories, gone)...)
	return r, errs, directories, external, nil
}

// reportedMissing returns the requirements that are not there and that the
// index or a link says so about. What else follows from that is not reported,
// see 450e9791-e64a-4fb6-a0eb-a1f92e332a52:
// afb256d8806d5321c4dec8d69393e169402fbb7841810c6d33047a2764677761.
func (r *Repository) reportedMissing(index []Finding,
	directories map[string]*directory) map[string]bool {

	out := map[string]bool{}
	for _, f := range index {
		for _, id := range f.IDs {
			if directories[id] == nil {
				out[id] = true
			}
		}
	}
	for _, req := range r.Requirements {
		for _, l := range req.Links {
			// The same condition as in checkLinks.
			if r.Lookup(l.Target) == nil && !r.incomplete && directories[l.Target] == nil {
				out[l.Target] = true
			}
		}
	}
	return out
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

// A declared group without its parent is a matter of the format, see
// 00813cea-b293-46dd-ace9-b7649469d310:
// bea6eff5c705483bc34343853e2ad5c34afd412e61b4e5d67aad82fc0bba561d.
func (r *Repository) checkConfig() []Finding {
	var out []Finding
	for _, g := range r.Config.Groups {
		if len(g) > 1 && !r.Config.HasGroup(g[:len(g)-1]) {
			out = append(out, finding("format", fmt.Sprintf(
				ConfigFile+": group %q is declared but its parent %q is not",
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
	// A missing parent of a declared group is reported for the configuration.
	missingParent := slices.ContainsFunc(r.Config.Groups, func(g []string) bool {
		return len(g) > 1 && slices.Equal(g[:len(g)-1], req.Group)
	})
	if len(req.Group) > 0 && !r.Config.HasGroup(req.Group) && !missingParent {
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
		case slices.Contains(r.Config.unreadFields, name) || ok && !knownType(f.Type):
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

// logDamaged reports whether the entries themselves are wrong.
func logDamaged(found []Finding) bool {
	return slices.ContainsFunc(found, func(f Finding) bool {
		return f.Code == "log-hash" || f.Code == "log-structure"
	})
}

// checkRequirement checks what the files of one requirement say about each
// other. A cause is reported once, without what follows from it, see
// 450e9791-e64a-4fb6-a0eb-a1f92e332a52:
// afb256d8806d5321c4dec8d69393e169402fbb7841810c6d33047a2764677761.
func checkRequirement(req *Requirement, bad damage) []Finding {
	log, diff := checkLog(req, bad)
	if logDamaged(log) {
		return log
	}
	missed := slices.ContainsFunc(log, func(f Finding) bool { return f.Code == "version-missing" })
	return append(log, checkFiles(req, bad, diff, missed || len(bad.versions) > 0)...)
}

// checkLog also returns the parts in which the log and the current state
// differ.
func checkLog(req *Requirement, bad damage) (out []Finding, diff []string) {
	add := func(code, format string, args ...any) {
		out = append(out, finding(code, fmt.Sprintf(format, args...), req.ID))
	}
	if len(req.Log) == 0 {
		add("log-structure", "the log is empty")
		return out, nil
	}
	seen := map[string]bool{}
	named := map[string]bool{}
	for i := range req.Log {
		e := &req.Log[i]
		if h, err := e.Hash(); err != nil || h != e.ID {
			add("log-hash", "log entry %d (%s) does not match its ID", i+1,
				MarkHash(e.ID, req.entryIDs()))
		}
	}
	// What a changed entry says cannot be relied on.
	if len(out) > 0 {
		return out, nil
	}
	// One fault shows in several entries, the first says where it is.
	structure := func(format string, args ...any) {
		if len(out) == 0 {
			add("log-structure", format, args...)
		}
	}
	for i, e := range req.Log {
		switch {
		case i == 0 && len(e.Prev) != 0:
			structure("the first log entry must have an empty prev")
		case i > 0 && len(e.Prev) == 0:
			structure("log entry %d is a second first entry", i+1)
		case len(e.Prev) > 2:
			structure("log entry %d has more than two predecessors", i+1)
		case len(e.Prev) == 2 && e.Prev[0] == e.Prev[1]:
			structure("log entry %d names a predecessor twice", i+1)
		}
		for _, p := range e.Prev {
			if !seen[p] {
				structure("log entry %d names %s, which does not stand before it", i+1,
					MarkHash(p, req.entryIDs()))
			}
			named[p] = true
		}
		if seen[e.ID] {
			structure("log entry %d repeats the ID %s", i+1, MarkHash(e.ID, req.entryIDs()))
		}
		seen[e.ID] = true
	}
	for i, e := range req.Log[:len(req.Log)-1] {
		if !named[e.ID] {
			structure("log entry %d is a second head, only the last entry may be unnamed", i+1)
		}
	}
	if len(out) > 0 {
		return out, nil
	}

	diff, problems := replayDiff(req)
	current := req.Version()
	head := req.Log[len(req.Log)-1].Version
	for _, v := range req.LogVersions() {
		// The content of the head is the one in requirement.toml. If that was
		// changed, the replay says so.
		if _, ok := req.Versions[v]; !ok && v != current && v != head && !bad.versions[v] {
			add("version-missing", "version %s is named in the log but has no content",
				MarkHash(v, req.LogVersions()))
		}
	}
	for _, v := range slices.Sorted(maps.Keys(req.Versions)) {
		if !slices.Contains(req.LogVersions(), v) {
			add("format", "unneeded file: the log does not name version %s",
				MarkHash(v, req.LogVersions()))
		}
	}
	for _, p := range problems {
		add("log-replay", "%s", p)
	}
	if len(diff) > 0 {
		add("log-replay", "the log does not lead to the current state: %s differs",
			strings.Join(diff, ", "))
	}
	return out, diff
}

// checkFiles compares the files in attachments/ with the attachments that the
// current state, the old versions and the log name. partly is set if not all
// old versions are known, which may name further files.
func checkFiles(req *Requirement, bad damage, diff []string, partly bool) []Finding {
	needed := map[string]string{} // hash -> name of one attachment
	need := func(list []Attachment) {
		for _, a := range list {
			needed[a.Hash] = a.Name
		}
	}
	for _, c := range req.Versions {
		need(ContentAttachments(c))
	}
	for _, e := range req.Log {
		need(toAttachments(e.Set[attachmentKey]))
	}
	// A state that the log does not lead to is reported as that.
	if !slices.Contains(diff, attachmentKey) && !slices.Contains(diff, "version") {
		need(req.Attachments)
		need(ContentAttachments(req.Content))
	}
	var out []Finding
	for _, h := range slices.Sorted(maps.Keys(needed)) {
		if _, ok := req.Files[h]; !ok && !bad.attachments[h] {
			out = append(out, finding("attachment-missing", fmt.Sprintf(
				"the file %s of attachment %q does not exist", MarkOther(h), needed[h]), req.ID))
		}
	}
	for _, a := range slices.Concat(req.Attachments, ContentAttachments(req.Content)) {
		needed[a.Hash] = a.Name
	}
	for _, h := range slices.Sorted(maps.Keys(req.Files)) {
		if _, ok := needed[h]; !ok && !partly && !bad.stray[h] {
			out = append(out, finding("format",
				fmt.Sprintf("unneeded file %s", AttachmentPath(req.ID, h)), req.ID))
		}
	}
	return out
}

func (r *Repository) checkLinks(req *Requirement, directories map[string]*directory) []Finding {

	var out []Finding
	seen := map[string]int{}
	for _, l := range req.Links {
		// An unknown target may well exist at a partner that is missing.
		// A target that is there but cannot be read is reported for itself.
		if r.Lookup(l.Target) == nil && !r.incomplete && directories[l.Target] == nil {
			out = append(out, finding("link-target", fmt.Sprintf(
				"%s: the target %s does not exist", l.Type, r.ShortID(l.Target)), req.ID))
		}
		key := l.Type + " " + l.Target
		if seen[key] == 1 {
			out = append(out, finding("link-duplicate", fmt.Sprintf(
				"two %s links to %s", l.Type, r.ShortID(l.Target)), req.ID))
		}
		seen[key]++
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
		if req.Binding() && target.Ended() && l.Type != "replaces" {
			f := finding("inactive-target", fmt.Sprintf("%s %s, which is %s", l.Type,
				r.ShortID(l.Target), target.Status), req.ID)
			f.Target = target.ID
			out = append(out, f)
		}
	}
	return out
}
