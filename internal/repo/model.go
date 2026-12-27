// Package repo reads, checks and writes the files of a Shall repository.
package repo

import (
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/hgn/shall/internal/canon"
)

// SpecVersion is the only specification version this implementation knows.
const SpecVersion = "0.1"

// Paths below the repository root.
const (
	ConfigFile      = "shall.toml"
	IndexFile       = "shall.index"
	AttributesFile  = ".gitattributes"
	RequirementsDir = "requirements"
	requirementFile = "requirement.toml"
	logFile         = "log.toml"
	versionsDir     = "versions"
	SnapshotsDir    = "snapshots"
	TermsDir        = "terms"
	metaFile        = "meta.toml"
	refsFile        = "refs.txt"
)

// Files are the paths of everything the format consists of.
var Files = []string{ConfigFile, IndexFile, AttributesFile, RequirementsDir, SnapshotsDir,
	TermsDir}

// RequirementFiles are Files without the terms, which what only deals with
// requirements does not have to read.
var RequirementFiles = []string{ConfigFile, IndexFile, AttributesFile, RequirementsDir,
	SnapshotsDir}

// DateFormat is the form of a log date inside the hash.
const DateFormat = "2006-01-02T15:04:05Z"

// TextDate is the layout of a date in text output. All times are in UTC.
const TextDate = "2006-01-02 15:04Z"

// Statuses lists the legal status values.
var Statuses = []string{"draft", "active", "rejected", "retired"}

// LinkTypes lists the legal link types.
var LinkTypes = []string{"refines", "depends-on", "replaces"}

// Field is the declaration of a custom field.
type Field struct {
	Type    string `json:"type"`
	Default any    `json:"default"`
	Content bool   `json:"content"`
	Retired bool   `json:"retired,omitempty"`
}

// Remote is a declared partner.
type Remote struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	Commit string `json:"commit"`
}

// Config is the content of shall.toml.
type Config struct {
	SpecVersion string
	Groups      [][]string
	Labels      []string
	Fields      map[string]Field
	Remotes     []Remote

	// unread is set if shall.toml cannot be read, unreadFields names the fields
	// whose declaration cannot. What depends on them is not checked.
	unread       bool
	unreadFields []string
}

// HasGroup reports whether the group path is declared.
func (c *Config) HasGroup(path []string) bool {
	return slices.ContainsFunc(c.Groups, func(g []string) bool { return slices.Equal(g, path) })
}

// Link is a typed reference to another requirement.
type Link struct {
	Type   string
	Target string // requirement ID
}

// String returns the form used in link-add and link-remove.
func (l Link) String() string { return l.Type + " " + l.Target }

// Entry is one log entry.
type Entry struct {
	ID         string
	Prev       []string
	Version    string
	Date       time.Time
	Author     string
	Agent      string
	Message    string
	LinkAdd    []string
	LinkRemove []string
	Set        map[string]any
}

// Table returns the entry without its ID, in the form that is hashed.
func (e *Entry) Table() map[string]any {
	t := map[string]any{
		"prev":    anyList(e.Prev),
		"version": e.Version,
		"date":    e.Date.UTC().Format(DateFormat),
		"author":  e.Author,
		"message": e.Message,
	}
	if e.Agent != "" {
		t["agent"] = e.Agent
	}
	if len(e.LinkAdd) > 0 {
		t["link-add"] = anyList(e.LinkAdd)
	}
	if len(e.LinkRemove) > 0 {
		t["link-remove"] = anyList(e.LinkRemove)
	}
	if len(e.Set) > 0 {
		t["set"] = e.Set
	}
	return t
}

// Hash returns the ID the entry must have.
func (e *Entry) Hash() (string, error) { return canon.Hash(e.Table()) }

func anyList(s []string) []any {
	l := make([]any, len(s))
	for i, v := range s {
		l[i] = v
	}
	return l
}

// Requirement is the content of one requirement directory.
type Requirement struct {
	ID        string
	Status    string
	Group     []string
	Labels    []string
	Rationale string
	// Attachments are the illustrative ones outside content.
	Attachments []Attachment
	Fields      map[string]any // custom fields outside content
	Content     map[string]any
	Links       []Link
	Log         []Entry
	// LogData is log.toml as it is. Changes are appended to it, see AppendLog.
	LogData []byte

	// Versions holds the files in versions/, keyed by file name without suffix.
	Versions map[string]map[string]any
	// Files holds the files in attachments/, keyed by name.
	Files map[string][]byte
}

// Version returns the hash of the current content.
func (r *Requirement) Version() string {
	// Content only ever holds hashable types, the decoder enforces it.
	h, err := canon.Hash(r.Content)
	if err != nil {
		return ""
	}
	return h
}

// Binding reports whether the requirement is one to act on: a draft or active.
func (r *Requirement) Binding() bool { return r.Status == "draft" || r.Status == "active" }

// Ended reports whether the requirement no longer applies.
func (r *Requirement) Ended() bool { return r.Status == "rejected" || r.Status == "retired" }

// Anchor returns the anchor of the current content.
func (r *Requirement) Anchor() string { return r.ID + ":" + r.Version() }

// Text returns content.text.
func (r *Requirement) Text() string {
	s, _ := r.Content["text"].(string)
	return s
}

// LogVersions returns the distinct versions named in the log, oldest first.
func (r *Requirement) LogVersions() []string {
	var out []string
	for _, e := range r.Log {
		if !slices.Contains(out, e.Version) {
			out = append(out, e.Version)
		}
	}
	return out
}

// ContentOf returns the content of a version of this requirement.
func (r *Requirement) ContentOf(version string) (map[string]any, bool) {
	if version == r.Version() {
		return r.Content, true
	}
	c, ok := r.Versions[version]
	return c, ok
}

// Clone returns a copy that can be changed without affecting r. The log entries
// themselves are shared because they are immutable.
func (r *Requirement) Clone() *Requirement {
	c := *r
	c.Group = slices.Clone(r.Group)
	c.Labels = slices.Clone(r.Labels)
	c.Fields = maps.Clone(r.Fields)
	c.Content = maps.Clone(r.Content)
	c.Attachments = slices.Clone(r.Attachments)
	c.Links = slices.Clone(r.Links)
	c.Log = slices.Clone(r.Log)
	c.Versions = maps.Clone(r.Versions)
	c.Files = maps.Clone(r.Files)
	return &c
}

// Repository is a parsed tree of files.
type Repository struct {
	Config       Config
	Requirements map[string]*Requirement
	// Foreign holds the requirements that only partners have. They are
	// read-only.
	Foreign map[string]*Foreign
	// Terms are the own ones by the folded form of their term, PartnerTerms
	// those of the partners in the order in which partners are searched.
	Terms        map[string]*Term
	PartnerTerms []Glossary
	// Misnamed holds the terms of files whose name does not match them.
	Misnamed []string
	// badDirs holds the files of the requirement directories whose name is no
	// ID, renamed the requirements that the index misses because of them.
	badDirs map[string][]string
	renamed map[string]bool
	// Snapshots are those that can be read, the newest first.
	Snapshots []*Snapshot
	// incomplete is set if a partner is missing, so that an unknown link target
	// may well exist.
	incomplete bool
	allIDs     []string
}

// Foreign is a requirement of a partner, with the declarations it follows.
type Foreign struct {
	Requirement *Requirement
	Config      *Config
	Partner     string
}

// External is what the partners of a repository contribute to the checks.
type External struct {
	Foreign map[string]*Foreign
	Terms   []Glossary // in the order in which partners are searched
	Errors  []Finding  // partners that have not been fetched
	Notices []Finding
}

// Resolver reads the partners a configuration names. A nil Resolver means that
// none has been fetched.
type Resolver func(*Config) External

// Lookup returns a requirement of the repository or of a partner, or nil.
func (r *Repository) Lookup(id string) *Requirement {
	if req := r.Requirements[id]; req != nil {
		return req
	}
	if f := r.Foreign[id]; f != nil {
		return f.Requirement
	}
	return nil
}

// ConfigOf returns the declarations that apply to a requirement.
func (r *Repository) ConfigOf(id string) *Config {
	if f := r.Foreign[id]; f != nil && r.Requirements[id] == nil {
		return f.Config
	}
	return &r.Config
}

// AllIDs returns the IDs of the requirements here and at partners, sorted.
// The result is kept, the requirements do not change their IDs after loading.
func (r *Repository) AllIDs() []string {
	if r.allIDs != nil {
		return r.allIDs
	}
	ids := r.IDs()
	for id := range r.Foreign {
		if r.Requirements[id] == nil {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	r.allIDs = ids
	return ids
}

// IDs returns all requirement IDs in sorted order.
func (r *Repository) IDs() []string {
	return slices.Sorted(maps.Keys(r.Requirements))
}

// JoinGroup returns the colon form of a group path.
func JoinGroup(path []string) string { return strings.Join(path, ":") }
