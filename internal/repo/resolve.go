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
	// A state from a snapshot lacks what did not exist yet, see At.
	req := r.Lookup(id)
	if req == nil {
		return nil, fmt.Errorf("%w requirement ID %q", ErrUnknown, prefix)
	}
	return req, nil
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
