package repo

import (
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hgn/shall/internal/canon"
)

var snapshotNamePattern = regexp.MustCompile(`^[a-z0-9]+([.-][a-z0-9]+)*$`)

// ValidSnapshotName reports whether s may name a snapshot.
func ValidSnapshotName(s string) bool { return snapshotNamePattern.MatchString(s) }

// Ref is one line of refs.txt: a requirement as a snapshot froze it.
type Ref struct {
	ID      string // requirement
	Version string
	Entry   string // head of its log
}

// Snapshot is the frozen state of a whole repository.
type Snapshot struct {
	ID          string
	Name        string
	Description string
	Date        time.Time
	Author      string
	Agent       string
	Refs        string  // hash of refs.txt
	Config      string  // hash of its shall.toml
	Dir         string  // name of its directory
	Lines       []Ref   // of refs.txt
	Frozen      *Config // its shall.toml, which snapshots with equal files share
}

// Table returns meta.toml without the ID, in the form that is hashed.
func (s *Snapshot) Table() map[string]any {
	t := map[string]any{
		"name":   s.Name,
		"date":   s.Date.UTC().Format(DateFormat),
		"author": s.Author,
		"refs":   s.Refs,
		"config": s.Config,
	}
	if s.Description != "" {
		t["description"] = s.Description
	}
	if s.Agent != "" {
		t["agent"] = s.Agent
	}
	return t
}

// Hash returns the ID the snapshot must have.
func (s *Snapshot) Hash() (string, error) { return canon.Hash(s.Table()) }

// snapshotDir is the name of the directory: the day and the start of the ID.
func snapshotDir(date time.Time, id string) string {
	return date.UTC().Format("2006-01-02") + "-" + cut(id, 8)
}

// EncodeRefs renders refs.txt for the current state of the requirements.
func (r *Repository) EncodeRefs() []byte {
	b := []byte{}
	for _, id := range r.IDs() {
		req := r.Requirements[id]
		if len(req.Log) > 0 {
			b = fmt.Appendf(b, "%s:%s %s\n", id, req.Version(), req.Log[len(req.Log)-1].ID)
		}
	}
	return b
}

// Seal sets what follows from the rest of the snapshot, from refs.txt and from
// its copy of shall.toml, and returns its files.
func (s *Snapshot) Seal(refs, config []byte) (map[string][]byte, error) {
	var errs []string
	s.Lines = decodeRefs(refs, refsFile, &errs)
	if s.Frozen = decodeFrozen(config, &errs); len(errs) > 0 {
		return nil, errors.New(strings.Join(errs, "; "))
	}
	s.Refs, s.Config = FileHash(refs), FileHash(config)
	var err error
	if s.ID, err = s.Hash(); err != nil {
		return nil, fmt.Errorf("hash the snapshot: %w", err)
	}
	s.Dir = snapshotDir(s.Date, s.ID)
	return map[string][]byte{
		path.Join(SnapshotsDir, s.Dir, metaFile):   encodeMeta(s),
		path.Join(SnapshotsDir, s.Dir, refsFile):   refs,
		path.Join(SnapshotsDir, s.Dir, ConfigFile): config,
	}, nil
}

func encodeMeta(s *Snapshot) []byte {
	var w writer
	w.kv("id", s.ID)
	w.kv("name", s.Name)
	if s.Description != "" {
		w.kv("description", s.Description)
	}
	fmt.Fprintf(&w, "date = %s\n", s.Date.UTC().Format(DateFormat))
	w.kv("author", s.Author)
	if s.Agent != "" {
		w.kv("agent", s.Agent)
	}
	w.kv("refs", s.Refs)
	w.kv("config", s.Config)
	return []byte(w.String())
}

// snapshotDirectory is what one snapshot directory holds.
type snapshotDirectory struct {
	snapshot *Snapshot // nil if it cannot be read
	findings []Finding
	// refsChanged is set if refs.txt is not the one of the snapshot, so that
	// what it names says nothing.
	refsChanged bool
}

func decodeMeta(data []byte, where string, errs *[]string) *Snapshot {
	m, ok := parseTOML(data, where, errs)
	if !ok {
		return nil
	}
	t := newTable(m, where, errs)
	s := &Snapshot{
		ID:     t.str("id", true),
		Name:   t.str("name", true),
		Date:   t.date("date"),
		Author: t.str("author", true),
		Refs:   t.str("refs", true),
		Config: t.str("config", true),
	}
	if t.sound("name") && !ValidSnapshotName(s.Name) {
		t.fail("invalid name %q", s.Name)
	}
	for key, dst := range map[string]*string{"description": &s.Description, "agent": &s.Agent} {
		if _, ok := m[key]; !ok {
			t.used[key] = true
		} else if *dst = t.str(key, true); t.sound(key) && *dst == "" {
			t.fail("%s must not be empty", key)
		}
	}
	if t.sound("author") && !authorPattern.MatchString(s.Author) {
		t.fail("author is not of the form %q", "Name <email>")
	}
	for _, h := range [][2]string{{"id", s.ID}, {"refs", s.Refs}, {"config", s.Config}} {
		if t.sound(h[0]) && !hashPattern.MatchString(h[1]) {
			t.fail("%s must be a hash", h[0])
		}
	}
	t.done()
	return s
}

// decodeFrozen reads the shall.toml of a snapshot. A version of the
// specification that is not known is no reason to refuse the whole repository
// here, it only makes this file unreadable.
func decodeFrozen(data []byte, errs *[]string) *Config {
	var found []string
	config, err := decodeConfig(data, &found)
	if err != nil {
		found = append(found, ConfigFile+": "+err.Error())
	}
	*errs = append(*errs, found...)
	return &config
}

// frozenFiles remembers the decoded copies of shall.toml: most snapshots hold
// the same one, and every command reads all snapshots.
type frozenFiles map[string]struct {
	config *Config
	errs   []string
}

func (f frozenFiles) decode(data []byte) (*Config, []string) {
	got, ok := f[string(data)]
	if !ok {
		got.config = decodeFrozen(data, &got.errs)
		f[string(data)] = got
	}
	return got.config, got.errs
}

// isHash and isUUID are hashPattern and uuidPattern for the lines of refs.txt,
// of which every command reads all: with many snapshots, matching them by
// regular expression took most of its time.
func isHash(s string) bool { return len(s) == 64 && isHex(s) }

func isUUID(s string) bool {
	return len(s) == 36 && s[8] == '-' && s[13] == '-' && s[18] == '-' && s[23] == '-' &&
		s[14] == '4' && strings.IndexByte("89ab", s[19]) >= 0 &&
		isHex(s[:8]) && isHex(s[9:13]) && isHex(s[14:18]) && isHex(s[19:23]) && isHex(s[24:])
}

func isHex(s string) bool {
	for i := range len(s) {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func decodeRefs(data []byte, where string, errs *[]string) []Ref {
	// One string for all lines, there can be very many of them.
	text := string(data)
	out := make([]Ref, 0, strings.Count(text, "\n"))
	last := ""
	malformed, unsorted := false, false
	for number := 1; text != ""; number++ {
		line, rest, complete := strings.Cut(text, "\n")
		text = rest
		anchor, entry, ok := strings.Cut(line, " ")
		id, version, ok2 := strings.Cut(anchor, ":")
		switch {
		case !ok || !ok2 || !isUUID(id) || !isHash(version) || !isHash(entry):
			if !malformed {
				*errs = append(*errs, fmt.Sprintf(
					"%s: line %d is not \"<uuid>:<version> <entry id>\"", where, number))
			}
			malformed = true
			continue
		case !complete:
			*errs = append(*errs, where+": the last line does not end with LF")
		case id <= last && !unsorted:
			unsorted = true
			*errs = append(*errs, fmt.Sprintf(
				"%s: line %d is out of order or repeats a requirement", where, number))
		}
		last = id
		out = append(out, Ref{id, version, entry})
	}
	return out
}

func decodeSnapshot(dir string, meta, refs, config []byte, frozen frozenFiles) *snapshotDirectory {
	d := &snapshotDirectory{}
	prefix := path.Join(SnapshotsDir, dir)
	var errs []string
	var s *Snapshot
	var lines []Ref
	if meta == nil {
		errs = append(errs, path.Join(prefix, metaFile)+": missing or not a regular file")
	} else {
		s = decodeMeta(meta, path.Join(prefix, metaFile), &errs)
	}
	if refs == nil {
		errs = append(errs, path.Join(prefix, refsFile)+": missing or not a regular file")
	} else {
		lines = decodeRefs(refs, path.Join(prefix, refsFile), &errs)
	}
	var settings *Config
	if config == nil {
		errs = append(errs, path.Join(prefix, ConfigFile)+": missing or not a regular file")
	} else {
		var found []string
		settings, found = frozen.decode(config)
		for _, m := range found {
			errs = append(errs, prefix+"/"+m)
		}
	}
	for _, m := range errs {
		d.findings = append(d.findings, finding("format", m))
	}
	if len(errs) > 0 || s == nil {
		return d
	}
	mismatch := func(what string) {
		d.findings = append(d.findings, finding("snapshot-hash",
			fmt.Sprintf("snapshot %s: %s", dir, what)))
	}
	if h, err := s.Hash(); err != nil || h != s.ID {
		mismatch("meta.toml does not match its id")
	} else if dir != snapshotDir(s.Date, s.ID) {
		mismatch("the name of the directory does not match date and id")
	}
	if d.refsChanged = FileHash(refs) != s.Refs; d.refsChanged {
		mismatch("refs.txt does not match refs in meta.toml")
	}
	if FileHash(config) != s.Config {
		mismatch("shall.toml does not match config in meta.toml")
	}
	s.Dir, s.Lines, s.Frozen = dir, lines, settings
	d.snapshot = s
	return d
}

// wanted is a state of a requirement that snapshots name, and their directories.
type wanted struct {
	version, entry string
	snapshots      []string
}

// snapshotSet is all of snapshots/.
type snapshotSet struct {
	list     []*Snapshot // the newest first
	findings []Finding
	// refs gathers what the snapshots name by requirement. Most of them name the
	// same states, which makes checking much cheaper.
	refs map[string][]wanted
}

func decodeSnapshots(snap Tree, keys map[string]string, cache *Cache) *snapshotSet {
	key := keys[SnapshotsDir]
	if cache != nil && key != "" && cache.snapshotsKey == key {
		return cache.snapshotSet
	}
	set := &snapshotSet{refs: map[string][]wanted{}}
	files := map[string]map[string][]byte{} // directory -> file -> content
	for _, p := range slices.Sorted(maps.Keys(snap)) {
		parts := strings.Split(p, "/")
		if parts[0] != SnapshotsDir {
			continue
		}
		if len(parts) != 3 || snap[p] == nil || (parts[2] != metaFile && parts[2] != refsFile &&
			parts[2] != ConfigFile) {
			set.findings = append(set.findings, finding("format", p+": unknown file"))
			continue
		}
		if files[parts[1]] == nil {
			files[parts[1]] = map[string][]byte{}
		}
		files[parts[1]][parts[2]] = snap[p]
	}

	kept, frozen := map[string]*Snapshot{}, frozenFiles{}
	unchecked := map[*Snapshot]bool{}
	decoded := map[string]bool{}
	for _, dir := range slices.Sorted(maps.Keys(files)) {
		var d *snapshotDirectory
		id := dir + " " + keys[SnapshotsDir+"/"+dir]
		if cache != nil && keys[SnapshotsDir+"/"+dir] != "" {
			if s := cache.snapshots[id]; s != nil {
				d = &snapshotDirectory{snapshot: s}
			}
		}
		if d == nil {
			d = decodeSnapshot(dir, files[dir][metaFile], files[dir][refsFile],
				files[dir][ConfigFile], frozen)
		}
		set.findings = append(set.findings, d.findings...)
		if d.snapshot == nil {
			continue
		}
		set.list = append(set.list, d.snapshot)
		if d.refsChanged {
			unchecked[d.snapshot] = true
		}
		// Only what has no findings can be reused without them.
		if len(d.findings) == 0 {
			kept[id], decoded[dir] = d.snapshot, true
		}
	}
	slices.SortFunc(set.list, func(a, b *Snapshot) int {
		if c := b.Date.Compare(a.Date); c != 0 {
			return c
		}
		return strings.Compare(a.Dir, b.Dir)
	})

	type state struct{ id, version, entry string }
	at := map[state]int{}
	for _, s := range set.list {
		if unchecked[s] {
			continue
		}
		for _, l := range s.Lines {
			k := state{l.ID, l.Version, l.Entry}
			i, ok := at[k]
			if !ok {
				i = len(set.refs[l.ID])
				at[k] = i
				set.refs[l.ID] = append(set.refs[l.ID], wanted{version: l.Version, entry: l.Entry})
			}
			w := &set.refs[l.ID][i]
			w.snapshots = append(w.snapshots, s.Dir)
		}
	}
	if cache != nil && key != "" {
		cache.snapshots, cache.snapshotSet, cache.snapshotsKey = kept, set, key
	}
	return set
}

// checkRefs reports snapshots that name something that is not there.
func (r *Repository) checkRefs(set *snapshotSet, directories map[string]*directory,
	gone map[string]bool) []Finding {

	var out []Finding
	for _, id := range slices.Sorted(maps.Keys(set.refs)) {
		report := func(w wanted, format string, args ...any) {
			where := "snapshot " + w.snapshots[0]
			if more := len(w.snapshots) - 1; more > 0 {
				where += fmt.Sprintf(" and %d more", more)
			}
			out = append(out, finding("snapshot-ref", where+": "+fmt.Sprintf(format, args...), id))
		}
		req := r.Requirements[id]
		if req == nil {
			// A requirement that cannot be read is reported for itself.
			if directories[id] == nil && !gone[id] {
				report(set.refs[id][0], "the requirement %s does not exist", MarkID(id, r.AllIDs()))
			}
			continue
		}
		if broken(directories[id]) {
			continue
		}
		versions := make(map[string]string, len(req.Log))
		for _, e := range req.Log {
			versions[e.ID] = e.Version
		}
		for _, w := range set.refs[id] {
			switch v, ok := versions[w.entry]; {
			case !ok:
				report(w, "the log of %s has no entry %s", r.ShortID(id),
					MarkHash(w.entry, req.entryIDs()))
			case v != w.version:
				report(w, "the version %s of %s does not belong to the log entry %s",
					MarkHash(w.version, req.LogVersions()), r.ShortID(id),
					MarkHash(w.entry, req.entryIDs()))
			}
		}
	}
	return out
}

// snapshotNames reports names that several snapshots have, which only an
// exchange can bring about.
func (r *Repository) snapshotNames() []Finding {
	named := map[string][]string{}
	for _, s := range r.Snapshots {
		named[s.Name] = append(named[s.Name], s.Dir)
	}
	var out []Finding
	for _, name := range slices.Sorted(maps.Keys(named)) {
		if dirs := named[name]; len(dirs) > 1 {
			slices.Sort(dirs)
			out = append(out, finding("snapshot-name", fmt.Sprintf("%d snapshots are named %s: %s",
				len(dirs), name, strings.Join(dirs, ", "))))
		}
	}
	return out
}
