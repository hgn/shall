package repo

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// EncodeIndex renders shall.index from the head of the log of every requirement.
func EncodeIndex(heads map[string]string) []byte {
	b := []byte{}
	for _, id := range slices.Sorted(maps.Keys(heads)) {
		b = fmt.Appendf(b, "%s %s\n", id, heads[id])
	}
	return b
}

// Heads returns the ID of the last log entry of every requirement.
func (r *Repository) Heads() map[string]string {
	heads := map[string]string{}
	for id, req := range r.Requirements {
		if len(req.Log) > 0 {
			heads[id] = req.Log[len(req.Log)-1].ID
		}
	}
	return heads
}

// checkIndex compares shall.index with the requirements. A requirement whose
// files cannot be read still exists, so the snapshot decides that.
func (r *Repository) checkIndex(snap Snapshot) []Finding {
	var out []Finding
	add := func(id, format string, args ...any) {
		out = append(out, finding("index", fmt.Sprintf(format, args...), id))
	}
	data := snap[IndexFile]
	if data == nil {
		add("", "%s is missing or not a regular file", IndexFile)
		return out
	}
	listed := map[string]bool{}
	heads := r.Heads()
	last := ""
	lines := strings.SplitAfter(string(data), "\n")
	for i, line := range lines[:len(lines)-1] {
		id, entry, ok := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		if !ok || !uuidPattern.MatchString(id) || !hashPattern.MatchString(entry) {
			add("", "%s: line %d is not \"<uuid> <entry id>\"", IndexFile, i+1)
			continue
		}
		if id <= last {
			add(id, "%s: line %d is out of order or repeats a requirement", IndexFile, i+1)
		}
		last, listed[id] = id, true
		switch head := heads[id]; {
		case snap[RequirementPath(id)] == nil:
			add(id, "%s lists %s, which does not exist", IndexFile, r.ShortID(id))
		case head != "" && head != entry:
			var entries []string
			if req := r.Requirements[id]; req != nil {
				entries = req.entryIDs()
			}
			add(id, "%s names %s as the head of the log, it is %s", IndexFile,
				MarkHash(entry, entries), MarkHash(head, entries))
		}
	}
	if lines[len(lines)-1] != "" {
		add("", "%s: the last line does not end with LF", IndexFile)
	}
	for _, id := range r.IDs() {
		if !listed[id] {
			add(id, "%s lacks %s", IndexFile, r.ShortID(id))
		}
	}
	return out
}
