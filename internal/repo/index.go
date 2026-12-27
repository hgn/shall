package repo

import (
	"bytes"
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

// checkIndex compares shall.index with the requirements. A requirement whose files cannot be read still exists, so the
// snapshot decides that. A fault of the form of the file is reported once.
func (r *Repository) checkIndex(snap Tree, directories map[string]*directory) []Finding {
	var out []Finding
	named := map[string]bool{}
	add := func(id, format string, args ...any) {
		out = append(out, finding("index", fmt.Sprintf(format, args...), id))
	}
	data := snap[IndexFile]
	if data == nil {
		add("", "%s is missing or not a regular file", IndexFile)
		return out
	}
	heads := r.Heads()
	last := ""
	malformed, unsorted := false, false
	lines := strings.SplitAfter(string(data), "\n")
	for i, line := range lines[:len(lines)-1] {
		id, entry, ok := strings.Cut(strings.TrimSuffix(line, "\n"), " ")
		// A line for a directory whose name is no ID follows from that name.
		if r.badDirs[id] != nil {
			continue
		}
		if !ok || !idPattern.MatchString(id) || !hashPattern.MatchString(entry) {
			if !malformed {
				add("", "%s: line %d is not \"<id> <entry id>\"", IndexFile, i+1)
			}
			malformed = true
			continue
		}
		if id <= last && !unsorted {
			unsorted = true
			add(id, "%s: line %d is out of order or repeats a requirement", IndexFile, i+1)
		}
		last, named[id] = id, true
		d := directories[id]
		switch head := heads[id]; {
		case snap[RequirementPath(id)] == nil:
			// With the directory there, the missing file is reported.
			switch {
			case d != nil:
			case r.inBadDir(snap, entry):
				if r.renamed == nil {
					r.renamed = map[string]bool{}
				}
				r.renamed[id] = true
			default:
				add(id, "%s lists %s, which does not exist", IndexFile, r.ShortID(id))
			}
		case head != "" && head != entry && !broken(d) && !logDamaged(d.local):
			var entries []string
			if req := r.Requirements[id]; req != nil {
				entries = req.entryIDs()
			}
			add(id, "%s names %s as the head of the log, it is %s", IndexFile,
				MarkHash(entry, entries), MarkHash(head, entries))
		}
	}
	if lines[len(lines)-1] != "" && !malformed {
		add("", "%s: the last line does not end with LF", IndexFile)
		malformed = true
	}
	// A line that cannot be read may well be the one that seems to be missing.
	for _, id := range r.IDs() {
		if !named[id] && !malformed {
			add(id, "%s lacks %s", IndexFile, r.ShortID(id))
		}
	}
	return out
}

// inBadDir reports whether the log of a directory whose name is no ID holds the
// entry, so that the requirement was not lost but its directory renamed.
func (r *Repository) inBadDir(snap Tree, entry string) bool {
	for _, files := range r.badDirs {
		for _, p := range files {
			if strings.HasSuffix(p, "/"+logFile) && bytes.Contains(snap[p], []byte(entry)) {
				return true
			}
		}
	}
	return false
}
