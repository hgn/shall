package repo

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

const minPrefix = 4

// ErrUnknown is returned if nothing matches an ID or version.
var ErrUnknown = errors.New("unknown")

// match returns the only candidate that starts with prefix.
func match(kind, prefix string, candidates []string) (string, error) {
	if slices.Contains(candidates, prefix) {
		return prefix, nil
	}
	if len(prefix) < minPrefix {
		return "", fmt.Errorf("%s %q is too short, at least %d characters are needed",
			kind, prefix, minPrefix)
	}
	var found []string
	for _, c := range candidates {
		if strings.HasPrefix(c, prefix) {
			found = append(found, c)
		}
	}
	switch len(found) {
	case 0:
		return "", fmt.Errorf("%w %s %q", ErrUnknown, kind, prefix)
	case 1:
		return found[0], nil
	}
	return "", fmt.Errorf("ambiguous %s %q, it matches:\n  %s",
		kind, prefix, strings.Join(found, "\n  "))
}

// ResolveID expands a short requirement ID, of a partner's requirement too.
func (r *Repository) ResolveID(prefix string) (*Requirement, error) {
	id, err := MatchID(prefix, r.AllIDs())
	if err != nil {
		return nil, err
	}
	return r.Lookup(id), nil
}

// MatchID returns the only ID of the candidates that starts with prefix.
func MatchID(prefix string, candidates []string) (string, error) {
	return match("requirement ID", prefix, candidates)
}

// Resolve expands an ID or anchor. The version is empty for a bare ID.
func (r *Repository) Resolve(s string) (req *Requirement, version string, err error) {
	id, short, isAnchor := strings.Cut(s, ":")
	if req, err = r.ResolveID(id); err != nil {
		return nil, "", err
	}
	if !isAnchor {
		return req, "", nil
	}
	version, err = match("version of "+r.ShortID(req.ID), short, req.LogVersions())
	return req, version, err
}

// The lengths to which IDs and hashes are shortened in text (section 8.7).
const (
	ShortUUID = 8
	ShortHash = 4
)

// UniqueLength returns the length of the shortest prefix of s, at least minimum,
// that no other candidate shares. A prefix of a UUID never ends with a hyphen.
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
	return len(Cut(s, n))
}

// Cut returns the first n characters of an ID or hash, one more if they would
// end with a hyphen.
func Cut(s string, n int) string {
	if n >= len(s) {
		return s
	}
	if n > 0 && s[n-1] == '-' {
		n++
	}
	return s[:n]
}

// ShortID abbreviates a requirement ID for a message. Output that names several
// makes them equally long instead.
func (r *Repository) ShortID(id string) string {
	return id[:UniqueLength(id, r.AllIDs(), ShortUUID)]
}

// ShortVersion abbreviates a version of the given requirement.
func (r *Repository) ShortVersion(id, version string) string {
	var candidates []string
	if req := r.Lookup(id); req != nil {
		candidates = req.LogVersions()
	}
	return version[:UniqueLength(version, candidates, ShortHash)]
}

// ShortAnchor abbreviates an anchor for a message.
func (r *Repository) ShortAnchor(id, version string) string {
	return r.ShortID(id) + ":" + r.ShortVersion(id, version)
}
