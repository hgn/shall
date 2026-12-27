// Package partner keeps copies of partner repositories and reads them at the
// recorded commits.
//
// Each partner has a bare repository of its own below the Git directory. So the
// object format of a partner does not matter, and its objects stay out of the
// history of this repository.
package partner

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hgn/shall/internal/gitx"
	"github.com/hgn/shall/internal/repo"
)

const (
	incomingRef = "refs/shall/incoming"
	newestRef   = "refs/shall/newest"
	pinPrefix   = "refs/shall/pins/"
)

// Store holds the copies of all partners of one repository.
type Store struct {
	dir  string // where the copies are
	base string // what relative URLs of the own configuration are relative to
	read map[string]*repo.Repository
	// termErrs are the errors of the terms of what was read.
	termErrs map[string][]repo.Finding
	// SkipTerms leaves the terms of the partners out. It has to be set before
	// the first read.
	SkipTerms bool
}

// Open returns the store of the repository.
func Open(ctx context.Context, git gitx.Repo) (*Store, error) {
	common, err := git.CommonDir(ctx)
	if err != nil {
		return nil, err
	}
	// A relative address is relative to the repository, not to one of its
	// worktrees.
	base := git.Dir
	if filepath.Base(common) == ".git" {
		base = filepath.Dir(common)
	}
	return &Store{dir: filepath.Join(common, "shall", "partners"), base: base,
		read:     map[string]*repo.Repository{},
		termErrs: map[string][]repo.Finding{}}, nil
}

// location resolves a relative path against the repository that names it, never
// against the directory shall happens to run in.
func location(base, url string) string {
	switch {
	case strings.Contains(url, ":") || filepath.IsAbs(url):
		return url
	case strings.Contains(base, ":"):
		return strings.TrimRight(base, "/") + "/" + url
	}
	return filepath.Join(base, url)
}

func (s *Store) cache(url string) gitx.Repo {
	// A partner is none of the person's business to type a password for.
	return gitx.Repo{Dir: filepath.Join(s.dir,
		fmt.Sprintf("%x", sha256.Sum256([]byte(url)))[:20]), Unattended: true}
}

func (s *Store) exists(c gitx.Repo) bool {
	_, err := os.Stat(filepath.Join(c.Dir, "HEAD"))
	return !errors.Is(err, fs.ErrNotExist)
}

// Fetch gets the newest commit of the default branch of a partner. rewritten is
// set if it does not descend from the one known before, which is then kept.
func (s *Store) Fetch(ctx context.Context, url string) (incoming string, rewritten bool, err error) {
	at := location(s.base, url)
	return s.fetch(ctx, at)
}

func (s *Store) fetch(ctx context.Context, at string) (string, bool, error) {
	c := s.cache(at)
	if !s.exists(c) {
		// The object format shows in the length of an ID.
		head, err := gitx.Repo{Dir: ".", Unattended: true}.LsRemote(ctx, at, "HEAD")
		if err != nil {
			return "", false, err
		}
		format := map[int]string{40: "sha1", 64: "sha256"}[len(head)]
		if format == "" {
			return "", false, fmt.Errorf("%s has no commit on its default branch", at)
		}
		if _, err := gitx.MkdirAll(c.Dir); err != nil {
			return "", false, err
		}
		if err := c.InitBare(ctx, format); err != nil {
			return "", false, err
		}
	}
	if err := c.Fetch(ctx, at, "+HEAD:"+incomingRef); err != nil {
		return "", false, err
	}
	incoming, err := c.Ref(ctx, incomingRef)
	if err != nil {
		return "", false, err
	}
	old, err := c.Ref(ctx, newestRef)
	if err != nil {
		return "", false, err
	}
	if old != "" {
		ok, err := c.IsAncestor(ctx, old, incoming)
		if err != nil || !ok {
			return incoming, err == nil, err
		}
	}
	return incoming, false, c.SetRef(ctx, newestRef, incoming)
}

// Accept takes over a rewritten history.
func (s *Store) Accept(ctx context.Context, url, commit string) error {
	return s.cache(location(s.base, url)).SetRef(ctx, newestRef, commit)
}

// Newest returns the newest commit fetched from a partner, "" if none.
func (s *Store) Newest(ctx context.Context, url string) string {
	c := s.cache(location(s.base, url))
	if !s.exists(c) {
		return ""
	}
	id, err := c.Ref(ctx, newestRef)
	if err != nil {
		return ""
	}
	return id
}

// Repo returns the copy of a partner.
func (s *Store) Repo(url string) gitx.Repo { return s.cache(location(s.base, url)) }

// Status is what fetching found out about one partner.
type Status struct {
	Name      string
	Rewritten bool
	Err       error // why it could not be fetched
}

// FetchAll fetches the partners, their partners and so on, each at least up to
// the recorded commit. A partner that fails does not stop the others.
func (s *Store) FetchAll(ctx context.Context, remotes []repo.Remote) []Status {
	var out []Status
	seen := map[string]bool{}
	type item struct {
		base string
		repo.Remote
	}
	var queue []item
	for _, r := range remotes {
		queue = append(queue, item{s.base, r})
	}
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		at := location(next.base, next.URL)
		if seen[at+" "+next.Commit] {
			continue
		}
		seen[at+" "+next.Commit] = true
		status := Status{Name: next.Name}
		_, status.Rewritten, status.Err = s.fetch(ctx, at)
		if err := s.pin(ctx, at, next.Commit); err != nil && status.Err == nil {
			status.Err = err
		}
		if status.Rewritten || status.Err != nil {
			out = append(out, status)
		}
		if r := s.at(ctx, at, next.Commit); r != nil {
			for _, child := range r.Config.Remotes {
				queue = append(queue, item{at, child})
			}
		}
	}
	return out
}

// Keep makes sure of commits that are no longer the recorded ones, and of those
// of their partners, as far as that is possible.
func (s *Store) Keep(ctx context.Context, remotes []repo.Remote) {
	type item struct {
		base string
		repo.Remote
	}
	var queue []item
	for _, r := range remotes {
		queue = append(queue, item{s.base, r})
	}
	seen, fetched := map[string]bool{}, map[string]bool{}
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		at := location(next.base, next.URL)
		if seen[at+" "+next.Commit] || !validID(next.Commit) {
			continue
		}
		seen[at+" "+next.Commit] = true
		if c := s.cache(at); (!s.exists(c) || !c.Has(ctx, next.Commit)) && !fetched[at] {
			fetched[at] = true
			_, _, _ = s.fetch(ctx, at)
		}
		_ = s.pin(ctx, at, next.Commit)
		if r := s.at(ctx, at, next.Commit); r != nil {
			for _, child := range r.Config.Remotes {
				queue = append(queue, item{at, child})
			}
		}
	}
}

// pin makes sure the commit is there and stays there.
func (s *Store) pin(ctx context.Context, at, commit string) error {
	if !validID(commit) {
		return fmt.Errorf("%q is not a complete commit ID", commit)
	}
	c := s.cache(at)
	if !s.exists(c) {
		return fmt.Errorf("%s has not been fetched", at)
	}
	if !c.Has(ctx, commit) {
		// Not on the default branch, ask for it by name.
		if err := c.Fetch(ctx, at, commit); err != nil {
			return err
		}
	}
	return c.SetRef(ctx, pinPrefix+commit, commit)
}

func validID(s string) bool {
	return (len(s) == 40 || len(s) == 64) && !strings.ContainsFunc(s, func(r rune) bool {
		return !strings.ContainsRune("0123456789abcdef", r)
	})
}

// at reads a partner at a commit, nil if that is not possible.
func (s *Store) at(ctx context.Context, at, commit string) *repo.Repository {
	key := at + " " + commit
	if r, ok := s.read[key]; ok {
		return r
	}
	c := s.cache(at)
	if !validID(commit) || !s.exists(c) || !c.Has(ctx, commit) {
		return nil // not remembered, a fetch may change that
	}
	files := repo.Files
	if s.SkipTerms {
		files = repo.RequirementFiles
	}
	snap, err := c.Tree(ctx, commit, files...)
	if err != nil {
		return nil
	}
	// The errors of a partner are its own business, what can be read is used.
	// Only those of terms are kept, shall term has to tell of them.
	r, errs, err := repo.Validate(snap, nil, nil, func(*repo.Config) repo.External {
		return repo.External{}
	})
	if err != nil {
		return nil
	}
	s.read[key] = r
	for _, f := range errs {
		if len(f.Terms) > 0 || strings.HasPrefix(f.Message, repo.TermsDir+"/") {
			s.termErrs[key] = append(s.termErrs[key], f)
		}
	}
	return r
}

// Resolver reads the partners of a configuration from the copies.
func (s *Store) Resolver(ctx context.Context) repo.Resolver {
	return func(config *repo.Config) repo.External {
		out := repo.External{Foreign: map[string]*repo.Foreign{}}
		versions := map[string][]string{} // ID -> current versions seen
		seen := map[string]bool{}
		// The own repository and a partner that is there twice, at two commits,
		// bring their terms once or not at all.
		listed := map[string]bool{s.base: true}
		type item struct {
			base string
			repo.Remote
		}
		// Breadth first, so that the partners listed come before theirs.
		var queue []item
		for _, r := range config.Remotes {
			queue = append(queue, item{s.base, r})
		}
		for len(queue) > 0 {
			next := queue[0]
			queue = queue[1:]
			at := location(next.base, next.URL)
			if seen[at+" "+next.Commit] {
				continue
			}
			seen[at+" "+next.Commit] = true
			r := s.at(ctx, at, next.Commit)
			if r == nil {
				out.Errors = append(out.Errors, repo.MissingPartner(next.Name, next.Commit))
				continue
			}
			for _, id := range r.IDs() {
				req := r.Requirements[id]
				if out.Foreign[id] == nil {
					out.Foreign[id] = &repo.Foreign{Requirement: req, Config: &r.Config,
						Partner: next.Name}
				}
				if v := req.Version(); !slices.Contains(versions[id], v) {
					versions[id] = append(versions[id], v)
				}
			}
			// See wkshxvtwvxmvjxsx:
			// 81df482d6d0a77890488c216ba82f220d1e22eb346c03e6d692798a8df6d55bd.
			errs := s.termErrs[at+" "+next.Commit]
			if !listed[at] && (len(r.Terms) > 0 || len(errs) > 0) {
				out.Terms = append(out.Terms,
					repo.Glossary{Partner: next.Name, Terms: r.SortedTerms(), Errors: errs})
			}
			listed[at] = true
			for _, child := range r.Config.Remotes {
				queue = append(queue, item{at, child})
			}
		}
		for id, v := range versions {
			if len(v) > 1 {
				out.Notices = append(out.Notices, repo.NewFinding("diverging", fmt.Sprintf(
					"partners bring %d different current versions, that of %s counts", len(v),
					out.Foreign[id].Partner), id))
			}
		}
		slices.SortFunc(out.Notices, func(a, b repo.Finding) int {
			return strings.Compare(a.IDs[0], b.IDs[0])
		})
		return out
	}
}

// Holds reports whether the partner, or one of its partners, has one of the
// requirements.
func (s *Store) Holds(ctx context.Context, remote repo.Remote, ids []string) bool {
	external := s.Resolver(ctx)(&repo.Config{Remotes: []repo.Remote{remote}})
	return slices.ContainsFunc(ids, func(id string) bool { return external.Foreign[id] != nil })
}
