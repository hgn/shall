package cli

import (
	"regexp"

	"shall/internal/repo"
)

// short collects the IDs and hashes of one text output. Their short forms are
// only known once all of them are: if one is ambiguous, all of its kind get
// longer. Until then the text holds the full forms between NUL bytes.
type short struct {
	uuidLength, hashLength int
	all                    map[*repo.Repository][]string // IDs, which are costly to list
}

var marked = regexp.MustCompile("\x00([uh])([0-9a-f-]*)\x00")

func (s *short) id(r *repo.Repository, id string) string {
	if s.all == nil {
		s.all = map[*repo.Repository][]string{}
	}
	ids, ok := s.all[r]
	if !ok {
		ids = r.AllIDs()
		s.all[r] = ids
	}
	s.uuidLength = max(s.uuidLength, repo.UniqueLength(id, ids, repo.ShortUUID))
	return "\x00u" + id + "\x00"
}

// hash marks a hash that has to be unique among the given ones.
func (s *short) hash(h string, among []string) string {
	s.hashLength = max(s.hashLength, repo.UniqueLength(h, among, repo.ShortHash))
	return "\x00h" + h + "\x00"
}

func (s *short) version(r *repo.Repository, id, version string) string {
	var among []string
	if req := r.Lookup(id); req != nil {
		among = req.LogVersions()
	}
	return s.hash(version, among)
}

func (s *short) anchor(r *repo.Repository, id, version string) string {
	return s.id(r, id) + ":" + s.version(r, id, version)
}

// commit marks a commit, abbrev is what Git finds unique for it.
func (s *short) commit(full, abbrev string) string {
	s.hashLength = max(s.hashLength, len(abbrev))
	return "\x00h" + full + "\x00"
}

// expand puts the short forms in place.
func (s *short) expand(text string) string {
	return marked.ReplaceAllStringFunc(text, func(m string) string {
		n := s.uuidLength
		if m[1] == 'h' {
			n = s.hashLength
		}
		return repo.Cut(m[2:len(m)-1], n)
	})
}
