package cli

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"shall/internal/repo"
)

// shape says which parts of a requirement object are asked for (section 8.7).
type shape struct {
	list     bool // as in list, which is shorter than show
	full     bool // --full
	log      bool // --log
	versions bool // --versions
	conflict bool // full, without backlinks
}

// modified is the date of the head of the log, the last change of any kind.
func modified(req *repo.Requirement, layout string) string {
	if len(req.Log) == 0 {
		return ""
	}
	return req.Log[len(req.Log)-1].Date.UTC().Format(layout)
}

// requirementObject renders one version of a requirement. What is left out is
// named in "omitted", but only if it would say something.
func requirementObject(r *repo.Repository, req *repo.Requirement, version string,
	content map[string]any, want shape) map[string]any {

	o := map[string]any{
		"id":      req.ID,
		"version": version,
		"status":  req.Status,
		"content": contentView(req, content),
	}
	if len(req.Log) > 0 {
		o["modified"] = modified(req, repo.DateFormat)
	}
	if r.Requirements[req.ID] == nil {
		o["partner"] = r.Foreign[req.ID].Partner
	}
	omitted := []string{}
	part := func(key string, value any, show, says bool) {
		switch {
		case show:
			o[key] = value
		case says:
			omitted = append(omitted, key)
		}
	}
	full := want.full || want.conflict
	// Both are lists in every object, to find the way in an overview.
	o["group"] = append([]string{}, req.Group...)
	o["labels"] = append([]string{}, req.Labels...)
	part("rationale", req.Rationale, full, req.Rationale != "")
	fields := r.ConfigOf(req.ID).Fields
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		f := fields[name]
		if f.Content || f.Retired {
			continue
		}
		value, ok := req.Fields[name]
		if !ok {
			value = f.Default
		}
		part(name, value, full, value != f.Default)
	}
	part("attachment", views(req, req.Attachments), full || !want.list, len(req.Attachments) > 0)
	out := links(r, req)
	part("links", out, full || !want.list, len(out) > 0)
	back := backlinks(r, req.ID)
	part("backlinks", back, want.full, len(back) > 0)

	entries := []map[string]any{}
	for _, e := range req.Log {
		entries = append(entries, logObject(e))
	}
	part("log", entries, want.log, len(entries) > 0)
	versions := map[string]any{}
	for _, v := range req.LogVersions() {
		if c, ok := req.ContentOf(v); ok {
			versions[v] = contentView(req, c)
		}
	}
	part("versions", versions, want.versions, len(versions) > 1)
	o["omitted"] = omitted
	return o
}

// extensions is Appendix B read backwards, with the common form of each type.
var extensions = func() map[string]string {
	out := map[string]string{}
	for _, ext := range slices.Sorted(maps.Keys(mediaTypes)) {
		if _, ok := out[mediaTypes[ext]]; !ok || ext == ".jpg" {
			out[mediaTypes[ext]] = ext
		}
	}
	return out
}()

var plainWord = regexp.MustCompile(`^[A-Za-z0-9_./:][A-Za-z0-9_./:-]*$`)

// shellWord quotes a word for a POSIX shell. Names of a valid repository never
// need it, but show also works on an invalid one.
func shellWord(s string) string {
	// The marks of short forms become plain hex digits, see short.
	if plainWord.MatchString(marked.ReplaceAllString(s, "0")) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// attachmentFile is where the named command writes an attachment. The start of
// the ID keeps it apart from files of other requirements and of the user.
func attachmentFile(id string, a repo.Attachment) string {
	ext, ok := extensions[a.Type]
	if !ok {
		ext = ".bin"
	}
	return fmt.Sprintf("%.8s-%s%s", id, strings.ReplaceAll(a.Name, "/", "-"), ext)
}

// viewAttachments asks to look at the attachments of the shown version, nil if
// there are none. anchor is how the commands name the requirement.
func viewAttachments(req *repo.Requirement, content map[string]any, anchor string) *repo.Finding {
	// show --attachment takes the first of a name, so list each name once.
	var lines []string
	seen := map[string]bool{}
	for _, a := range slices.Concat(repo.ContentAttachments(content), req.Attachments) {
		if seen[a.Name] {
			continue
		}
		seen[a.Name] = true
		lines = append(lines, fmt.Sprintf("%s (%s): shall show %s --attachment %s > %s",
			a.Name, a.Type, shellWord(anchor), shellWord(a.Name),
			shellWord(attachmentFile(req.ID, a))))
	}
	if len(lines) == 0 {
		return nil
	}
	n := repo.NewFinding("view-attachments", "Look at the attachments before working with this "+
		"requirement. Write each one to a file and open it:\n"+strings.Join(lines, "\n"), req.ID)
	return &n
}
