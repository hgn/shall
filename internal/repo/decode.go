package repo

import (
	"errors"
	"fmt"
	"maps"
	"path"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/hgn/shall/internal/canon"
)

// Tree holds the bytes of the files named in Files, directories expanded,
// keyed by slash separated path. A nil value marks something that is not a
// regular file.
type Tree map[string][]byte

// ErrSpecVersion is returned for a repository this implementation must refuse.
var ErrSpecVersion = errors.New("unknown spec-version")

// table decodes one TOML table and records everything that does not fit.
type table struct {
	m     map[string]any
	where string
	used  map[string]bool
	errs  *[]string
	// bad holds the keys that are reported as missing or of a wrong kind.
	// Nothing else is said about them, see mngysqshypmtzvpg:
	// afb256d8806d5321c4dec8d69393e169402fbb7841810c6d33047a2764677761.
	bad map[string]bool
}

// sound reports whether nothing has been said against the value of key.
func (t *table) sound(key string) bool { return !t.bad[key] }

func (t *table) reject(key, format string, args ...any) {
	t.bad[key] = true
	t.fail(format, args...)
}

func newTable(m map[string]any, where string, errs *[]string) *table {
	return &table{m: m, where: where, used: map[string]bool{}, errs: errs,
		bad: map[string]bool{}}
}

func (t *table) fail(format string, args ...any) {
	*t.errs = append(*t.errs, t.where+": "+fmt.Sprintf(format, args...))
}

func (t *table) get(key string, required bool) (any, bool) {
	t.used[key] = true
	v, ok := t.m[key]
	if !ok && required {
		t.reject(key, "missing key %q", key)
	}
	return v, ok
}

func (t *table) checkString(key string, v any) string {
	s, ok := v.(string)
	switch {
	case !ok:
		t.reject(key, "%q must be a string", key)
	case !isNormalized(s):
		t.reject(key, "%q is not normalized", key)
	}
	return s
}

func (t *table) str(key string, required bool) string {
	v, ok := t.get(key, required)
	if !ok {
		return ""
	}
	return t.checkString(key, v)
}

func (t *table) boolean(key string) bool {
	v, ok := t.get(key, true)
	b, isBool := v.(bool)
	if ok && !isBool {
		t.reject(key, "%q must be a boolean", key)
	}
	return b
}

func (t *table) list(key string, required bool) []any {
	v, ok := t.get(key, required)
	if !ok {
		return nil
	}
	l, isList := v.([]any)
	if !isList {
		t.reject(key, "%q must be a list", key)
	}
	return l
}

func (t *table) strings(key string, required bool) []string {
	out := []string{}
	for _, v := range t.list(key, required) {
		out = append(out, t.checkString(key, v))
	}
	return out
}

func (t *table) sub(key string, required bool) (map[string]any, bool) {
	v, ok := t.get(key, required)
	if !ok {
		return nil, false
	}
	m, isTable := v.(map[string]any)
	if !isTable {
		t.reject(key, "%q must be a table", key)
	}
	return m, isTable
}

func (t *table) tables(key string, required bool) []map[string]any {
	var out []map[string]any
	for _, v := range t.list(key, required) {
		m, ok := v.(map[string]any)
		if !ok {
			t.reject(key, "%q must be a list of tables", key)
			continue
		}
		out = append(out, m)
	}
	return out
}

// value checks a custom field value, whose type the declaration fixes later.
func (t *table) value(key string, v any) any {
	switch v := v.(type) {
	case string:
		return t.checkString(key, v)
	case bool:
		return v
	case int64:
		if v > canon.MaxInt || v < -canon.MaxInt {
			t.fail("%q is out of range", key)
			return int64(0)
		}
		return v
	default:
		t.fail("%q must be a string, integer or boolean", key)
		return ""
	}
}

func (t *table) done() {
	for _, k := range slices.Sorted(maps.Keys(t.m)) {
		if !t.used[k] {
			t.fail("unknown key %q", k)
		}
	}
}

func parseTOML(data []byte, where string, errs *[]string) (map[string]any, bool) {
	var m map[string]any
	if err := toml.Unmarshal(data, &m); err != nil {
		*errs = append(*errs, fmt.Sprintf("%s: invalid TOML: %v", where, err))
		return nil, false
	}
	return m, true
}

func decodeConfig(data []byte, errs *[]string) (Config, error) {
	c := Config{Groups: [][]string{}, Labels: []string{}, Fields: map[string]Field{},
		Remotes: []Remote{}}
	m, ok := parseTOML(data, ConfigFile, errs)
	if !ok {
		c.unread = true
		return c, nil
	}
	t := newTable(m, ConfigFile, errs)
	c.SpecVersion = t.str("spec-version", true)
	if c.SpecVersion != "" && c.SpecVersion != SpecVersion {
		return c, fmt.Errorf("%w %q, this implementation knows %q",
			ErrSpecVersion, c.SpecVersion, SpecVersion)
	}
	for _, v := range t.list("groups", false) {
		l, _ := v.([]any)
		var group []string
		for _, e := range l {
			s := t.checkString("groups", e)
			if !ValidName(s) {
				t.fail("invalid group name %q", s)
			}
			group = append(group, s)
		}
		switch {
		case len(group) == 0:
			t.fail("every group must be a non-empty list of names")
		case c.HasGroup(group):
			t.fail("group %q is declared twice", JoinGroup(group))
		default:
			c.Groups = append(c.Groups, group)
		}
	}
	for _, l := range t.strings("labels", false) {
		switch {
		case !ValidName(l):
			t.fail("invalid label %q", l)
		case slices.Contains(c.Labels, l):
			t.fail("label %q is declared twice", l)
		default:
			c.Labels = append(c.Labels, l)
		}
	}
	if fields, ok := t.sub("field", false); ok {
		for _, name := range slices.Sorted(maps.Keys(fields)) {
			def, ok := fields[name].(map[string]any)
			if !ok || !ValidFieldName(name) {
				t.fail("invalid field declaration %q", name)
				c.unreadFields = append(c.unreadFields, name)
				continue
			}
			ft := newTable(def, ConfigFile+": field "+name, errs)
			f := Field{Type: ft.str("type", true), Content: ft.boolean("content")}
			if _, ok := def["retired"]; ok {
				f.Retired = ft.boolean("retired")
			}
			if ft.sound("type") && !knownType(f.Type) {
				ft.fail("unknown type %q", f.Type)
			}
			if v, ok := ft.get("default", true); ok {
				f.Default = ft.value("default", v)
				if ft.sound("default") && knownType(f.Type) && TypeOf(f.Default) != f.Type {
					ft.fail("default is not of type %q", f.Type)
				}
			}
			ft.done()
			c.Fields[name] = f
		}
	}
	c.Remotes = append(c.Remotes, t.remotes(ConfigFile)...)
	t.done()
	return c, nil
}

func (t *table) remotes(where string) []Remote {
	var out []Remote
	for _, m := range t.tables("remote", false) {
		rt := newTable(m, where+": remote", t.errs)
		out = append(out, Remote{
			Name: rt.str("name", true), URL: rt.str("url", true), Commit: rt.str("commit", true)})
		rt.done()
	}
	return out
}

func (t *table) date(key string) time.Time {
	v, ok := t.get(key, true)
	if !ok {
		return time.Time{}
	}
	d, isTime := v.(time.Time)
	_, offset := d.Zone()
	if !isTime || offset != 0 || d.Nanosecond() != 0 {
		t.fail("%s must be a UTC date and time in whole seconds", key)
	}
	return d.UTC()
}

func knownType(t string) bool { return t == "string" || t == "integer" || t == "boolean" }

// TypeOf returns the declared type name that matches v.
func TypeOf(v any) string {
	switch v.(type) {
	case string:
		return "string"
	case int64:
		return "integer"
	case bool:
		return "boolean"
	}
	return ""
}

func decodeContent(m map[string]any, where string, errs *[]string) map[string]any {
	t := newTable(m, where, errs)
	out := map[string]any{}
	text := t.str("text", true)
	out["text"] = text
	if t.sound("text") && text == "" {
		t.fail("%q must not be empty", "text")
	}
	_, hasFormal := m["formal"]
	_, hasLanguage := m["formal-language"]
	if hasFormal != hasLanguage {
		t.fail("formal and formal-language are only allowed together")
	}
	for _, k := range []string{"formal", "formal-language"} {
		if _, ok := m[k]; !ok {
			t.used[k] = true
			continue
		}
		s := t.str(k, false)
		if t.sound(k) && s == "" {
			t.fail("%q must not be empty", k)
		}
		out[k] = s
	}
	if _, ok := m[attachmentKey]; ok {
		list := t.attachments(attachmentKey)
		if t.sound(attachmentKey) && len(list) == 0 {
			t.fail("%q must not be empty", attachmentKey)
		}
		out[attachmentKey] = AttachmentList(list)
	}
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if strings.HasPrefix(k, "x-") {
			v, _ := t.get(k, true)
			out[k] = t.value(k, v)
		}
	}
	t.done()
	return out
}

func decodeSet(m map[string]any, where string, errs *[]string) map[string]any {
	t := newTable(m, where+": set", errs)
	out := map[string]any{}
	for _, k := range slices.Sorted(maps.Keys(m)) {
		switch {
		case k == "status" || k == "rationale":
			out[k] = t.str(k, true)
		case k == attachmentKey:
			out[k] = AttachmentList(t.attachments(k))
		case k == "group" || k == "labels":
			out[k] = anyList(t.strings(k, true))
		case strings.HasPrefix(k, "x-"):
			v, _ := t.get(k, true)
			out[k] = t.value(k, v)
		}
	}
	t.done()
	return out
}

func decodeEntry(m map[string]any, where string, errs *[]string) Entry {
	t := newTable(m, where, errs)
	e := Entry{
		ID:      t.str("id", true),
		Prev:    t.strings("prev", true),
		Version: t.str("version", true),
		Author:  t.str("author", true),
		Message: t.str("message", true),
	}
	if t.sound("version") && !hashPattern.MatchString(e.Version) {
		t.fail("version is not a hash")
	}
	if t.sound("author") && !authorPattern.MatchString(e.Author) {
		t.fail("author is not of the form %q", "Name <email>")
	}
	if t.sound("message") && e.Message == "" {
		t.fail("message must not be empty")
	}
	e.Date = t.date("date")
	if _, ok := m["agent"]; ok {
		if e.Agent = t.str("agent", true); t.sound("agent") && e.Agent == "" {
			t.fail("agent must not be empty")
		}
	}
	for key, dst := range map[string]*[]string{
		"link-add": &e.LinkAdd, "link-remove": &e.LinkRemove,
	} {
		if _, ok := m[key]; !ok {
			t.used[key] = true
			continue
		}
		l := t.strings(key, true)
		if t.sound(key) && (len(l) == 0 || !slices.IsSorted(l)) {
			t.fail("%q must be sorted and not empty", key)
		}
		for _, s := range l {
			if _, ok := ParseLink(s); !ok && t.sound(key) {
				t.fail("%q has an invalid link %q", key, s)
			}
		}
		*dst = l
	}
	if set, ok := t.sub("set", false); ok {
		if len(set) == 0 {
			t.fail("set must not be empty")
		}
		e.Set = decodeSet(set, where, errs)
	}
	t.done()
	return e
}

// ParseLink parses the "<type> <id>" form of a log entry.
func ParseLink(s string) (Link, bool) {
	typ, id, ok := strings.Cut(s, " ")
	if !ok || !slices.Contains(LinkTypes, typ) || !idPattern.MatchString(id) {
		return Link{}, false
	}
	return Link{Type: typ, Target: id}, true
}

func decodeRequirement(id string, data []byte, errs *[]string) *Requirement {
	where := path.Join(RequirementsDir, id, requirementFile)
	m, ok := parseTOML(data, where, errs)
	if !ok {
		return nil
	}
	t := newTable(m, where, errs)
	r := &Requirement{
		ID:        t.str("id", true),
		Status:    t.str("status", true),
		Group:     t.strings("group", true),
		Labels:    t.strings("labels", true),
		Rationale: t.str("rationale", true),
		Fields:    map[string]any{},
		Content:   map[string]any{},
		Versions:  map[string]map[string]any{},
		Files:     map[string][]byte{},
	}
	if t.sound("id") && r.ID != id {
		t.fail("id %q does not match the directory name", r.ID)
	}
	r.ID = id
	if t.sound("status") && !slices.Contains(Statuses, r.Status) {
		t.fail("unknown status %q", r.Status)
	}
	if t.sound("labels") && !slices.IsSorted(r.Labels) || t.sound("labels") && len(slices.Compact(slices.Clone(r.Labels))) != len(r.Labels) {
		t.fail("labels must be sorted and free of duplicates")
	}
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if strings.HasPrefix(k, "x-") {
			v, _ := t.get(k, true)
			r.Fields[k] = t.value(k, v)
		}
	}
	if c, ok := t.sub("content", true); ok {
		r.Content = decodeContent(c, where+": content", errs)
	}
	// Empty lists are left out, see xvhnvvtpzvggpshs:
	// 6b1c08de121c0dfd3b88e08008f727ca191f933302c2c35d2631448c1088fd58.
	for _, k := range []string{attachmentKey, "link"} {
		if l, ok := m[k].([]any); ok && len(l) == 0 {
			t.fail("an empty %q is left out", k)
		}
	}
	if _, ok := m[attachmentKey]; ok {
		r.Attachments = t.attachments(attachmentKey)
	}
	for _, a := range r.Attachments {
		if slices.ContainsFunc(ContentAttachments(r.Content),
			func(b Attachment) bool { return a.Name == b.Name }) {
			t.fail("the attachment name %q is used in both places", a.Name)
		}
	}
	for _, lm := range t.tables("link", false) {
		lt := newTable(lm, where+": link", errs)
		typ, target := lt.str("type", true), lt.str("target", true)
		lt.done()
		if !lt.sound("type") || !lt.sound("target") {
			continue
		}
		if !slices.Contains(LinkTypes, typ) || !idPattern.MatchString(target) {
			lt.fail("invalid link type %q or target %q", typ, target)
			continue
		}
		r.Links = append(r.Links, Link{Type: typ, Target: target})
	}
	// Two equal links are a finding of their own, see link-duplicate.
	if !slices.IsSortedFunc(r.Links, compareLinks) {
		t.fail("links must be sorted by type and target")
	}
	t.done()
	return r
}

// startsWithHeading reports whether the first line that says something is the
// heading of a table. Without that, entry may be an inline list, which TOML
// does not let shall append to.
func startsWithHeading(data []byte) bool {
	for line := range strings.Lines(string(data)) {
		if line = strings.TrimSpace(line); line != "" && line[0] != '#' {
			return line[0] == '['
		}
	}
	return true
}

// decodeLog reads log.toml.
func decodeLog(id string, data []byte, errs *[]string) []Entry {
	where := LogPath(id)
	m, ok := parseTOML(data, where, errs)
	if !ok {
		return nil
	}
	t := newTable(m, where, errs)
	tables := t.tables("entry", true)
	if !startsWithHeading(data) {
		t.fail("the entries must be written with the heading [[entry]]")
	}
	var log []Entry
	for i, em := range tables {
		log = append(log, decodeEntry(em, fmt.Sprintf("%s: log entry %d", where, i+1), errs))
	}
	t.done()
	return log
}

// directory is what one requirement directory holds. Everything in it depends
// on the files of that directory only, which makes it safe to cache.
type directory struct {
	req    *Requirement // nil if requirement.toml cannot be read
	decode []Finding    // from reading the files
	local  []Finding    // from checking the requirement by itself
}

// damage is what the files with a wrong hash say about themselves, so that what
// follows from them is not reported.
type damage struct {
	// versions and attachments hold the names that a damaged file has and the
	// hashes its content has, which tells apart a renamed file.
	versions    map[string]bool
	attachments map[string]bool
	stray       map[string]bool // damaged attachment files
}

// Cache remembers requirement directories from one snapshot to the next. The
// caller names each with a key that changes whenever a file in the directory
// does. Only the last two generations are kept: logs grow with the history, so
// keeping every state would need memory quadratic in its length.
type Cache struct {
	current, previous map[string]*directory
	terms, oldTerms   map[string]*termFile
	// The snapshots change rarely, so that one of each is enough.
	snapshots    map[string]*Snapshot
	snapshotSet  *snapshotSet
	snapshotsKey string
}

// NewCache returns an empty Cache.
func NewCache() *Cache {
	return &Cache{current: map[string]*directory{}, terms: map[string]*termFile{}}
}

func (c *Cache) rotate() {
	c.previous, c.current = c.current, map[string]*directory{}
	c.oldTerms, c.terms = c.terms, map[string]*termFile{}
}

func decodeDirectory(id string, snap Tree, paths []string) *directory {
	d := &directory{}
	report := func(code string, errs []string) {
		for _, m := range errs {
			d.decode = append(d.decode, finding(code, m, id))
		}
	}
	var versions, attachments []string
	for _, p := range paths {
		parts := strings.Split(p, "/")
		switch {
		case snap[p] == nil:
			if p == LogPath(id) || p == RequirementPath(id) {
				continue // reported as missing below
			}
		case len(parts) == 3 && parts[2] == requirementFile:
			var errs []string
			d.req = decodeRequirement(id, snap[p], &errs)
			report("format", errs)
			continue
		case len(parts) == 3 && parts[2] == logFile:
			continue // see below
		case len(parts) == 4 && parts[2] == versionsDir && strings.HasSuffix(parts[3], ".toml") &&
			hashPattern.MatchString(strings.TrimSuffix(parts[3], ".toml")):
			versions = append(versions, p)
			continue
		case len(parts) == 4 && parts[2] == attachmentsDir && hashPattern.MatchString(parts[3]):
			attachments = append(attachments, p)
			continue
		}
		report("format", []string{p + ": unknown file"})
	}

	if data := snap[LogPath(id)]; data != nil {
		var errs []string
		log := decodeLog(id, data, &errs)
		report("format", errs)
		if d.req != nil {
			d.req.Log, d.req.LogData = log, data
		}
	} else if snap[RequirementPath(id)] != nil {
		report("format", []string{LogPath(id) + ": missing or not a regular file"})
	}
	if snap[RequirementPath(id)] == nil && len(paths) > 0 {
		report("format", []string{RequirementPath(id) + ": missing or not a regular file"})
	}
	bad := damage{map[string]bool{}, map[string]bool{}, map[string]bool{}}
	for _, p := range versions {
		var errs []string
		if m, ok := parseTOML(snap[p], p, &errs); ok {
			t := newTable(m, p, &errs)
			c, ok := t.sub("content", true)
			t.done()
			if ok {
				content := decodeContent(c, p+": content", &errs)
				name := strings.TrimSuffix(path.Base(p), ".toml")
				if h, err := canon.Hash(content); len(errs) == 0 && (err != nil || h != name) {
					report("version-hash", []string{p + ": content does not match the file name"})
					bad.versions[name], bad.versions[h] = true, true
				} else if d.req != nil {
					d.req.Versions[name] = content
				}
			}
		}
		report("format", errs)
	}
	for _, p := range attachments {
		if h := FileHash(snap[p]); h != path.Base(p) {
			report("attachment-hash", []string{p + ": content does not match the file name"})
			bad.attachments[h], bad.stray[path.Base(p)] = true, true
		}
		if d.req != nil {
			d.req.Files[path.Base(p)] = snap[p]
		}
	}
	// Checking half parsed files would only produce follow-up noise.
	broken := slices.ContainsFunc(d.decode, func(f Finding) bool { return f.Code == "format" })
	if d.req != nil && !broken {
		d.local = checkRequirement(d.req, bad)
	}
	return d
}

// decode parses a snapshot. keys names the directories that may be taken from
// the cache.
func decode(snap Tree, keys map[string]string, cache *Cache) (
	*Repository, []Finding, map[string]*directory, error,
) {
	repo := &Repository{Requirements: map[string]*Requirement{}, Terms: map[string]*Term{}}
	var findings []Finding
	var errs []string
	data := snap[ConfigFile]
	if data == nil {
		errs = append(errs, ConfigFile+": missing or not a regular file")
		repo.Config = Config{Groups: [][]string{}, Labels: []string{},
			Fields: map[string]Field{}, Remotes: []Remote{}, unread: true}
	} else {
		var err error
		if repo.Config, err = decodeConfig(data, &errs); err != nil {
			return nil, nil, nil, err
		}
	}
	for _, m := range errs {
		findings = append(findings, finding("format", m))
	}

	paths := map[string][]string{} // requirement ID -> files
	var terms []string
	for _, p := range slices.Sorted(maps.Keys(snap)) {
		if p == ConfigFile || p == IndexFile || p == AttributesFile {
			continue
		}
		parts := strings.Split(p, "/")
		if parts[0] == SnapshotsDir {
			continue // see decodeSnapshots
		}
		if parts[0] == TermsDir && len(parts) == 2 {
			name, isTOML := strings.CutSuffix(parts[1], ".toml")
			switch {
			case !isTOML || !hashPattern.MatchString(name):
				findings = append(findings, finding("format", p+": unknown file"))
			case snap[p] == nil:
				findings = append(findings, finding("format", p+": not a regular file"))
			default:
				terms = append(terms, p)
			}
			continue
		}
		if len(parts) > 2 && idPattern.MatchString(parts[1]) {
			paths[parts[1]] = append(paths[parts[1]], p)
			continue
		}
		// The name of the directory is the one cause of what is wrong with its
		// files, see mngysqshypmtzvpg:
		// afb256d8806d5321c4dec8d69393e169402fbb7841810c6d33047a2764677761.
		if len(parts) > 2 && parts[0] == RequirementsDir {
			if repo.badDirs == nil {
				repo.badDirs = map[string][]string{}
			}
			if repo.badDirs[parts[1]] == nil {
				findings = append(findings, finding("format", RequirementsDir+"/"+parts[1]+
					": the name of the directory is not the ID of a requirement"))
			}
			repo.badDirs[parts[1]] = append(repo.badDirs[parts[1]], p)
			continue
		}
		findings = append(findings, finding("format", p+": unknown file"))
	}

	if cache != nil {
		cache.rotate()
	}
	for _, file := range decodeTerms(snap, terms, keys, cache) {
		findings = append(findings, file.findings...)
		if file.misnamed != "" {
			repo.Misnamed = append(repo.Misnamed, file.misnamed)
		}
		if file.term != nil {
			repo.Terms[Fold(file.term.Term)] = file.term
		}
	}
	ids := slices.Sorted(maps.Keys(paths))
	found := make([]*directory, len(ids))
	var missing []int
	for i, id := range ids {
		if cache != nil && keys[id] != "" {
			key := id + " " + keys[id]
			if found[i] = cache.current[key]; found[i] == nil {
				found[i] = cache.previous[key]
			}
		}
		if found[i] == nil {
			missing = append(missing, i)
		}
	}
	inParallel(missing, func(i int) { found[i] = decodeDirectory(ids[i], snap, paths[ids[i]]) })
	directories := map[string]*directory{}
	for i, id := range ids {
		d := found[i]
		if cache != nil && keys[id] != "" {
			cache.current[id+" "+keys[id]] = d
		}
		directories[id] = d
		findings = append(findings, d.decode...)
		if d.req != nil {
			repo.Requirements[id] = d.req
		}
	}
	return repo, findings, directories, nil
}

// decodeTerms reads the term files, those that keys names from the cache.
func decodeTerms(snap Tree, paths []string, keys map[string]string, cache *Cache) []*termFile {
	out := make([]*termFile, len(paths))
	var missing []int
	for i, p := range paths {
		if cache != nil && keys[p] != "" {
			key := p + " " + keys[p]
			if out[i] = cache.terms[key]; out[i] == nil {
				out[i] = cache.oldTerms[key]
			}
		}
		if out[i] == nil {
			missing = append(missing, i)
		}
	}
	inParallel(missing, func(i int) { out[i] = decodeTerm(paths[i], snap[paths[i]]) })
	if cache != nil {
		for i, p := range paths {
			if keys[p] != "" {
				cache.terms[p+" "+keys[p]] = out[i]
			}
		}
	}
	return out
}

// inParallel calls do for every index and returns when all calls have. The
// calls must not share anything that they write.
func inParallel(indexes []int, do func(int)) {
	workers := min(runtime.GOMAXPROCS(0), len(indexes)/16)
	if workers < 2 {
		for _, i := range indexes {
			do(i)
		}
		return
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for n := next.Add(1) - 1; n < int64(len(indexes)); n = next.Add(1) - 1 {
				do(indexes[n])
			}
		})
	}
	wg.Wait()
}
