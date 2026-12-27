// Package history compares the logs of a repository from commit to commit,
// where they may only grow.
package history

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hgn/shall/internal/repo"
)

// ErrMissing is returned for an object that is not there, as at the boundary of
// a shallow clone.
var ErrMissing = errors.New("object not found")

// Objects reads Git objects.
type Objects interface {
	Get(id string) (kind string, data []byte, err error)
}

// Lost names what a state lacks compared with another one: log entries of a
// requirement or of a term, or snapshots.
type Lost struct {
	ID        string   // of the requirement, empty for snapshots
	Missing   bool     // the requirement is not there at all
	Entries   []string // log entry IDs
	Snapshots []string // their directory names

	// Term is set for a term, TermEntries is then the number of log entries.
	Term        string
	TermEntries int
}

// snapshotsKey stands for snapshots/ among the requirement directories: it too
// is a set of IDs that may only grow. No ID of a requirement looks like it.
const snapshotsKey = repo.SnapshotsDir

// termsKey stands for terms/ in the same way. The IDs of its entries are the
// file, the term and all values of a log entry, see
// ghqmxxmvvmjwxgxq:
// 9ca41b91703a79c91c88209c0acde78422d7995251ca80d3a28ddc47b86f74c0.
const termsKey = repo.TermsDir

// state is what the files of one commit hold. Commits with the same files share
// it.
type state struct {
	config bool // there is a shall.toml
	valid  bool // no errors, partners aside
	// wrongIDs and wrongTerms are those that the errors name.
	wrongIDs, wrongTerms []string
	keys                 map[string]string
	// unread names the requirements whose files are there but cannot be read.
	unread map[string]bool
	// terms names the files in terms/, the value is set for one that is there
	// but cannot be read.
	terms map[string]bool
	// unreadSnapshots names the snapshot directories that cannot be read.
	unreadSnapshots map[string]bool
}

// Commit is the verdict on one commit.
type Commit struct {
	ID      string
	Parents []string
	Sound   bool
	Valid   bool
	Lost    []Lost // compared with the nearest sound commits before it
	// ErrorIDs and ErrorTerms are the requirements and terms that the errors
	// of the commit itself name.
	ErrorIDs, ErrorTerms []string

	// Ignored is set for a commit before the first one with a shall.toml.
	Ignored bool
	// Boundary is set for a commit that was not compared, see Walk.
	Boundary bool
	state    *state
	nearest  []*Commit // the commit itself if sound, else what it inherits
}

// History holds the verdicts on all commits that lead to the head.
type History struct {
	Head    *Commit
	Commits map[string]*Commit
	// Order lists the commits with every parent before its children.
	Order []*Commit
	// Incomplete is set if a parent of some commit is not there.
	Incomplete bool

	walker *walker
}

type walker struct {
	objects  Objects
	partners repo.Resolver
	cache    *repo.Cache
	// Blobs and trees of the last two states read, see repo.Cache.
	blobs, oldBlobs map[string][]byte
	trees, oldTrees map[string][]entry
	states          map[string]*state
	// entries holds the log entry IDs of a requirement directory, by its key, as
	// numbers: there are very many of them in a long history.
	entries map[string][]uint32
	numbers map[string]uint32
	ids     []string // by number, of log entries and of snapshots
	// dirs holds the directory a snapshot was first seen in, by its ID.
	dirs map[string]string
}

type entry struct{ mode, name, id string }

// Walk judges all commits that lead to head. With within, only the commits it
// accepts are compared with their predecessors: any other one is taken as it is,
// a reference if it has no errors, and its parents are not read.
func Walk(objects Objects, head string, partners repo.Resolver,
	within func(id string) bool) (*History, error) {

	w := &walker{
		objects: objects, partners: partners, cache: repo.NewCache(), blobs: map[string][]byte{},
		trees: map[string][]entry{}, states: map[string]*state{},
		entries: map[string][]uint32{}, numbers: map[string]uint32{},
		dirs: map[string]string{},
	}
	h := &History{Commits: map[string]*Commit{}, walker: w}
	type raw struct {
		tree    string
		parents []string
	}
	read := map[string]*raw{}
	absent := map[string]bool{}
	get := func(id string) (*raw, error) {
		if c := read[id]; c != nil {
			return c, nil
		}
		data, err := w.object(id, "commit")
		if err != nil {
			return nil, err
		}
		c := &raw{}
		headers, _, _ := strings.Cut(string(data), "\n\n")
		for _, line := range strings.Split(headers, "\n") {
			if v, ok := strings.CutPrefix(line, "tree "); ok {
				c.tree = v
			}
			if v, ok := strings.CutPrefix(line, "parent "); ok {
				c.parents = append(c.parents, v)
			}
		}
		read[id] = c
		return c, nil
	}

	// Depth first without recursion, a history can be long.
	for stack := []string{head}; len(stack) > 0; {
		id := stack[len(stack)-1]
		if h.Commits[id] != nil {
			stack = stack[:len(stack)-1]
			continue
		}
		c, err := get(id)
		if err != nil {
			return nil, err
		}
		var pending, parents []string
		given := c.parents
		boundary := within != nil && !within(id)
		if boundary {
			given = nil
		}
		for _, p := range given {
			switch {
			case absent[p]:
			case h.Commits[p] != nil:
				parents = append(parents, p)
			default:
				if _, err := get(p); errors.Is(err, ErrMissing) {
					absent[p], h.Incomplete = true, true
				} else if err != nil {
					return nil, err
				} else {
					pending = append(pending, p)
				}
			}
		}
		if len(pending) > 0 {
			stack = append(stack, pending...)
			continue
		}
		commit, err := w.judge(h, id, c.tree, parents)
		if err != nil {
			return nil, fmt.Errorf("commit %.12s: %w", id, err)
		}
		commit.Boundary = boundary
		h.Commits[id] = commit
		h.Order = append(h.Order, commit)
		stack = stack[:len(stack)-1]
	}
	h.Head = h.Commits[head]
	return h, nil
}

func (w *walker) judge(h *History, id, tree string, parents []string) (*Commit, error) {
	c := &Commit{ID: id, Parents: parents, Ignored: true}
	s, err := w.state(tree)
	if err != nil {
		return nil, err
	}
	c.state = s
	var before []*Commit
	for _, p := range parents {
		parent := h.Commits[p]
		c.Ignored = c.Ignored && parent.Ignored
		for _, n := range parent.nearest {
			if !slices.Contains(before, n) {
				before = append(before, n)
			}
		}
	}
	if s.config {
		c.Ignored = false
	}
	if c.Ignored {
		return c, nil
	}
	c.Valid = s.valid
	c.ErrorIDs, c.ErrorTerms = s.wrongIDs, s.wrongTerms
	c.Lost = w.lost(before, s)
	c.Sound = c.Valid && len(c.Lost) == 0
	c.nearest = before
	if c.Sound {
		c.nearest = []*Commit{c}
	}
	return c, nil
}

// lost compares a state with sound commits.
func (w *walker) lost(sound []*Commit, s *state) []Lost {
	found := map[string]*Lost{}
	type lack struct {
		id    string
		entry uint32
	}
	seen := map[lack]bool{}
	for _, c := range sound {
		for id, key := range c.state.keys {
			now, present := s.keys[id]
			if present && now == key {
				continue
			}
			// The entries of files that cannot be read are not missing, the
			// state has its own errors for them. See mngysqshypmtzvpg:
			// afb256d8806d5321c4dec8d69393e169402fbb7841810c6d33047a2764677761.
			if s.unread[id] {
				continue
			}
			have := map[uint32]bool{}
			for _, e := range w.entries[now] {
				have[e] = true
			}
			for _, e := range w.entries[key] {
				if have[e] || seen[lack{id, e}] {
					continue
				}
				seen[lack{id, e}] = true
				if id == termsKey {
					file, rest, _ := strings.Cut(w.ids[e], "\x00")
					name, _, _ := strings.Cut(rest, "\x00")
					unread, there := s.terms[file]
					if unread {
						continue
					}
					at := id + "/" + file
					if found[at] == nil {
						found[at] = &Lost{Term: name, Missing: !there}
					}
					found[at].TermEntries++
					continue
				}
				if found[id] == nil {
					found[id] = &Lost{ID: id, Missing: !present}
				}
				if id == snapshotsKey {
					dir := w.dirs[w.ids[e]]
					if s.unreadSnapshots[dir] {
						continue
					}
					*found[id] = Lost{Snapshots: append(found[id].Snapshots, dir)}
					continue
				}
				found[id].Entries = append(found[id].Entries, w.ids[e])
			}
		}
	}
	var out []Lost
	for _, id := range slices.Sorted(maps.Keys(found)) {
		out = append(out, *found[id])
	}
	return out
}

// Entries returns the log entry IDs of a requirement in the head, and IDs all
// requirements the head has.
func (h *History) Entries(id string) []string {
	var out []string
	for _, n := range h.walker.entries[h.Head.state.keys[id]] {
		out = append(out, h.walker.ids[n])
	}
	return out
}

// IDs returns the requirements of the head.
func (h *History) IDs() []string {
	return slices.DeleteFunc(slices.Collect(maps.Keys(h.Head.state.keys)),
		func(id string) bool { return id == snapshotsKey || id == termsKey })
}

// LostBy reports what a new commit on top of the head with the files of target
// would still lack. It is only sound if this is empty.
func (h *History) LostBy(target *Commit) []Lost {
	return h.walker.lost(h.Head.nearest, target.state)
}

func (w *walker) object(id, kind string) ([]byte, error) {
	got, data, err := w.objects.Get(id)
	if err != nil {
		return nil, err
	}
	if got != kind {
		return nil, fmt.Errorf("object %.12s is a %s, not a %s", id, got, kind)
	}
	return data, nil
}

// tree lists a tree object. An ID in it is binary and as long as the hash
// function of the repository makes it.
func (w *walker) tree(id string) ([]entry, error) {
	if t, ok := w.trees[id]; ok {
		return t, nil
	}
	if t, ok := w.oldTrees[id]; ok {
		w.trees[id] = t
		return t, nil
	}
	data, err := w.object(id, "tree")
	if err != nil {
		return nil, err
	}
	size := len(id) / 2
	var out []entry
	for len(data) > 0 {
		header, rest, ok := bytes.Cut(data, []byte{0})
		mode, name, ok2 := strings.Cut(string(header), " ")
		if !ok || !ok2 || len(rest) < size {
			return nil, fmt.Errorf("malformed tree %.12s", id)
		}
		out = append(out, entry{mode, name, fmt.Sprintf("%x", rest[:size])})
		data = rest[size:]
	}
	w.trees[id] = out
	return out, nil
}

// add puts a tree entry into the snapshot, directories expanded.
func (w *walker) add(snap repo.Tree, path string, e entry) error {
	switch {
	case e.mode == "40000":
		entries, err := w.tree(e.id)
		if err != nil {
			return err
		}
		for _, child := range entries {
			if err := w.add(snap, path+"/"+child.name, child); err != nil {
				return err
			}
		}
	case strings.HasPrefix(e.mode, "100"):
		data, ok := w.blobs[e.id]
		if !ok {
			data, ok = w.oldBlobs[e.id]
		}
		if !ok {
			var err error
			if data, err = w.object(e.id, "blob"); err != nil {
				return err
			}
		}
		w.blobs[e.id] = data
		snap[path] = data
	default:
		snap[path] = nil // a link or a submodule
	}
	return nil
}

func (w *walker) state(tree string) (*state, error) {
	root, err := w.tree(tree)
	if err != nil {
		return nil, err
	}
	var files []entry
	signature := ""
	for _, e := range root {
		if slices.Contains(repo.Files, e.name) {
			files = append(files, e)
			signature += e.mode + " " + e.name + " " + e.id + "\n"
		}
	}
	if s := w.states[signature]; s != nil {
		return s, nil
	}

	w.oldBlobs, w.blobs = w.blobs, map[string][]byte{}
	w.oldTrees, w.trees = w.trees, map[string][]entry{}
	s := &state{keys: map[string]string{}, unread: map[string]bool{},
		terms: map[string]bool{}, unreadSnapshots: map[string]bool{}}
	snap := repo.Tree{}
	keys := map[string]string{}
	for _, e := range files {
		s.config = s.config || e.name == repo.ConfigFile
		if e.name == repo.RequirementsDir && e.mode == "40000" {
			dirs, err := w.tree(e.id)
			if err != nil {
				return nil, err
			}
			for _, d := range dirs {
				if d.mode == "40000" {
					keys[d.name] = d.id
					s.keys[d.name] = d.name + " " + d.id
				}
			}
		}
		if e.name == repo.SnapshotsDir && e.mode == "40000" {
			dirs, err := w.tree(e.id)
			if err != nil {
				return nil, err
			}
			keys[e.name] = e.id
			for _, d := range dirs {
				keys[e.name+"/"+d.name] = d.id
			}
			s.keys[snapshotsKey] = snapshotsKey + " " + e.id
		}
		if e.name == repo.TermsDir && e.mode == "40000" {
			files, err := w.tree(e.id)
			if err != nil {
				return nil, err
			}
			for _, f := range files {
				keys[e.name+"/"+f.name] = f.id
			}
			s.keys[termsKey] = termsKey + " " + e.id
		}
		if err := w.add(snap, e.name, e); err != nil {
			return nil, err
		}
	}
	r, errs, err := repo.Validate(snap, keys, w.cache, w.partners)
	switch {
	case errors.Is(err, repo.ErrSpecVersion):
		// Not a state this implementation can judge, so never a reference.
	case err != nil:
		return nil, err
	default:
		s.valid = true
		for _, f := range errs {
			if f.Code != "remote-missing" {
				s.valid = false
				s.wrongIDs = append(s.wrongIDs, f.IDs...)
				s.wrongTerms = append(s.wrongTerms, f.Terms...)
			}
		}
		for id, req := range r.Requirements {
			key := s.keys[id]
			if _, known := w.entries[key]; !known {
				ids := make([]string, len(req.Log))
				for i, e := range req.Log {
					ids[i] = e.ID
				}
				w.entries[key] = w.number(ids)
			}
		}
		for id := range s.keys {
			if id == snapshotsKey || id == termsKey || snap[repo.RequirementPath(id)] == nil {
				continue
			}
			req := r.Requirements[id]
			if req == nil || len(req.Log) == 0 && len(snap[repo.LogPath(id)]) > 0 {
				s.unread[id] = true
			}
		}
		w.readTerms(s, snap, r)
		for p := range snap {
			if rest, ok := strings.CutPrefix(p, repo.SnapshotsDir+"/"); ok {
				dir, _, _ := strings.Cut(rest, "/")
				s.unreadSnapshots[dir] = true
			}
		}
		// A snapshot is known by its ID, so that one in a directory with another
		// name is not missing. That name is an error of its own.
		for _, sn := range r.Snapshots {
			delete(s.unreadSnapshots, sn.Dir)
			if _, known := w.dirs[sn.ID]; !known {
				w.dirs[sn.ID] = sn.Dir
			}
		}
		if key := s.keys[snapshotsKey]; key != "" {
			if _, known := w.entries[key]; !known {
				ids := make([]string, len(r.Snapshots))
				for i, sn := range r.Snapshots {
					ids[i] = sn.ID
				}
				w.entries[key] = w.number(ids)
			}
		}
	}
	w.states[signature] = s
	return s, nil
}

// readTerms records the log entries of the terms of a state.
func (w *walker) readTerms(s *state, snap repo.Tree, r *repo.Repository) {
	var ids []string
	for _, t := range r.SortedTerms() {
		file := repo.TermPath(t.Term)
		s.terms[file] = !t.Sound()
		for _, e := range t.Log {
			ids = append(ids, file+"\x00"+e.Term+"\x00"+e.Key())
		}
	}
	for p := range snap {
		if _, read := s.terms[p]; !read && strings.HasPrefix(p, repo.TermsDir+"/") {
			s.terms[p] = true
		}
	}
	// A renamed file is still there, its name is an error of its own.
	for _, name := range r.Misnamed {
		s.terms[repo.TermPath(name)] = true
	}
	if key := s.keys[termsKey]; key != "" {
		if _, known := w.entries[key]; !known {
			w.entries[key] = w.number(ids)
		}
	}
}

func (w *walker) number(ids []string) []uint32 {
	out := make([]uint32, len(ids))
	for i, id := range ids {
		n, ok := w.numbers[id]
		if !ok {
			n = uint32(len(w.ids))
			w.numbers[id] = n
			w.ids = append(w.ids, id)
		}
		out[i] = n
	}
	return out
}
