package repo

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The lengths to which IDs and hashes are shortened in text.
const (
	ShortIDLength = 8
	ShortHash     = 4
)

// How long a short form is, is only known once all of an output are: if one is
// ambiguous, all IDs or all hashes get longer. Until then a text holds a mark
// between NUL bytes: the kind, the length that this one needs, and the full
// form. Expander puts the short forms in place.
const (
	idMark    = 'u'
	hashMark  = 'h'
	otherMark = 'x' // a hash that has to be unique within the output
)

var marks = regexp.MustCompile("\x00([uhx])([0-9]+):([0-9a-z]*)\x00")

func mark(kind byte, length int, full string) string {
	return "\x00" + string(kind) + strconv.Itoa(length) + ":" + full + "\x00"
}

// UniqueLength returns the length of the shortest prefix of s, at least minimum,
// that no other candidate shares.
func UniqueLength(s string, candidates []string, minimum int) int {
	n := min(minimum, len(s))
	for _, c := range candidates {
		if c == s {
			continue
		}
		for n < len(s) && strings.HasPrefix(c, s[:n]) {
			n++
		}
	}
	return n
}

// cut returns the first n characters of an ID or hash.
func cut(s string, n int) string { return s[:min(n, len(s))] }

// MarkID marks a requirement ID that has to be unique among all, the IDs of the repository
// in sorted order.
func MarkID(id string, all []string) string {
	// Only the neighbors in the order can share the longest prefix.
	i, found := slices.BinarySearch(all, id)
	near := slices.Clone(all[max(i-1, 0):i])
	if found {
		i++
	}
	near = append(near, all[i:min(i+1, len(all))]...)
	return mark(idMark, UniqueLength(id, near, ShortIDLength), id)
}

// MarkHash marks a hash that has to be unique among the given ones: a version or
// log entry within its requirement.
func MarkHash(h string, among []string) string {
	return mark(hashMark, UniqueLength(h, among, ShortHash), h)
}

// MarkCommit marks a commit of which Git needs length characters.
func MarkCommit(commit string, length int) string {
	return mark(hashMark, max(length, ShortHash), commit)
}

// MarkOther marks a hash that has to be unique within the output.
func MarkOther(h string) string { return mark(otherMark, ShortHash, h) }

// Expander returns a function that puts the short forms into texts, equally long
// for all marks that the given texts hold.
func Expander(texts ...string) func(string) string {
	ids, hashes := ShortIDLength, ShortHash
	var others []string
	for _, text := range texts {
		for _, m := range marks.FindAllStringSubmatch(text, -1) {
			n, _ := strconv.Atoi(m[2])
			switch m[1][0] {
			case idMark:
				ids = max(ids, n)
			case otherMark:
				others = append(others, m[3])
				fallthrough
			default:
				hashes = max(hashes, n)
			}
		}
	}
	for _, h := range others {
		hashes = max(hashes, UniqueLength(h, others, ShortHash))
	}
	return func(text string) string {
		return marks.ReplaceAllStringFunc(text, func(m string) string {
			sub := marks.FindStringSubmatch(m)
			if sub[1][0] == idMark {
				return cut(sub[3], ids)
			}
			return cut(sub[3], hashes)
		})
	}
}

// Unmarked returns text with every mark replaced by a plain word.
func Unmarked(text string) string { return marks.ReplaceAllString(text, "0") }

// ShortID marks a requirement ID for output.
func (r *Repository) ShortID(id string) string { return MarkID(id, r.AllIDs()) }

// ShortVersion marks a version of the given requirement for output.
func (r *Repository) ShortVersion(id, version string) string {
	var among []string
	if req := r.Lookup(id); req != nil {
		among = req.LogVersions()
	}
	return MarkHash(version, among)
}

// ShortAnchor marks an anchor for output.
func (r *Repository) ShortAnchor(id, version string) string {
	return r.ShortID(id) + ":" + r.ShortVersion(id, version)
}

// entryIDs returns the IDs of the log entries.
func (req *Requirement) entryIDs() []string {
	out := make([]string, len(req.Log))
	for i, e := range req.Log {
		out[i] = e.ID
	}
	return out
}
