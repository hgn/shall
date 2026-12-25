package repo

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Finding is an error or a notice of section 7.
type Finding struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	ID      string `json:"id,omitempty"`

	// Target is the other end of the link a notice is about.
	Target string `json:"-"`
}

// Load decodes a snapshot and runs all checks.
func Load(snap Snapshot) (r *Repository, errs, notices []Finding, err error) {
	r, errs, err = Decode(snap)
	if err != nil {
		return nil, nil, nil, err
	}
	// Checking half parsed files would only produce follow-up noise.
	broken := map[string]bool{}
	for _, f := range errs {
		if f.Code == "format" {
			broken[f.ID] = true
		}
	}
	errs = append(errs, r.checkConfig()...)
	for _, id := range r.IDs() {
		if broken[id] {
			continue
		}
		req := r.Requirements[id]
		errs = append(errs, r.checkDeclared(req)...)
		errs = append(errs, checkLog(req)...)
		errs = append(errs, r.checkLinks(req)...)
		notices = append(notices, r.notices(req)...)
	}
	errs = append(errs, r.checkCycles()...)
	return r, errs, notices, nil
}

// RemoteFindings reports the partners, which this prototype cannot fetch.
func (r *Repository) RemoteFindings() []Finding {
	var out []Finding
	for _, rm := range r.Config.Remotes {
		out = append(out, Finding{Code: "remote-missing", Message: fmt.Sprintf(
			"partner %q has not been fetched at %s (partners are not implemented in this prototype)",
			rm.Name, rm.Commit)})
	}
	return out
}

func (r *Repository) checkConfig() []Finding {
	out := r.RemoteFindings()
	for _, g := range r.Config.Groups {
		if len(g) > 1 && !r.Config.HasGroup(g[:len(g)-1]) {
			out = append(out, Finding{Code: "undeclared", Message: fmt.Sprintf(
				"group %q is declared but its parent %q is not",
				JoinGroup(g), JoinGroup(g[:len(g)-1]))})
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
			out = append(out, Finding{Code: code, Message: msg, ID: req.ID})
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
		*dst = append(*dst, Finding{Code: code, ID: req.ID, Message: fmt.Sprintf(format, args...)})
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
			add(&hashes, "log-hash", "log entry %d (%.8s) does not match its ID", i+1, e.ID)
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
					"log entry %d names %.8s, which does not stand before it", i+1, p)
			}
			named[p] = true
		}
		if seen[e.ID] {
			add(&structure, "log-structure", "log entry %d repeats the ID %.8s", i+1, e.ID)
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
			add(&out, "version-missing", "version %.8s is named in the log but has no content", v)
		}
	}
	if len(structure) == 0 {
		if diff := replayDiff(req); len(diff) > 0 {
			add(&out, "log-replay", "the log does not lead to the current state: %s differs",
				strings.Join(diff, ", "))
		}
	}
	return out
}

func (r *Repository) checkLinks(req *Requirement) []Finding {
	var out []Finding
	seen := map[string]bool{}
	for _, l := range req.Links {
		target := r.Requirements[l.Target]
		switch {
		case target == nil:
			out = append(out, Finding{Code: "link-target", ID: req.ID, Message: fmt.Sprintf(
				"%s: the target %.8s does not exist", l.Type, l.Target)})
		case !slices.Contains(target.LogVersions(), l.Version):
			out = append(out, Finding{Code: "link-target", ID: req.ID, Message: fmt.Sprintf(
				"%s: %.8s has no version %.8s", l.Type, l.Target, l.Version)})
		}
		key := l.Type + " " + l.Target
		if seen[key] {
			out = append(out, Finding{Code: "link-duplicate", ID: req.ID, Message: fmt.Sprintf(
				"two %s links to %.8s", l.Type, l.Target)})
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
		for _, l := range r.Requirements[id].Links {
			if r.Requirements[l.Target] == nil {
				continue
			}
			switch state[l.Target] {
			case unseen:
				visit(l.Target)
			case active:
				cycle := append(slices.Clone(stack[slices.Index(stack, l.Target):]), l.Target)
				for i, c := range cycle {
					cycle[i] = r.ShortID(c)
				}
				out = append(out, Finding{Code: "link-cycle", ID: id,
					Message: "links form a cycle: " + strings.Join(cycle, " -> ")})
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
		target := r.Requirements[l.Target]
		if target == nil {
			continue
		}
		if cur := target.Version(); cur != l.Version {
			out = append(out, Finding{Code: "unresolved", ID: req.ID, Target: target.ID,
				Message: fmt.Sprintf("%s %s, now %s", l.Type,
					r.ShortAnchor(l.Target, l.Version), r.ShortAnchor(l.Target, cur))})
		}
		binding := req.Status == "draft" || req.Status == "active"
		ended := target.Status == "rejected" || target.Status == "retired"
		if binding && ended && l.Type != "replaces" {
			out = append(out, Finding{Code: "inactive-target", ID: req.ID, Target: target.ID,
				Message: fmt.Sprintf("%s %s, which is %s", l.Type,
					r.ShortAnchor(l.Target, l.Version), target.Status)})
		}
	}
	return out
}
