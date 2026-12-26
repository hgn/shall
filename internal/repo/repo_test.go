package repo

import (
	"crypto/sha256"
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hgn/shall/internal/canon"
)

const (
	refiningID = "3f9a6c1e-52d7-4b08-9e3a-7c15d0f2a864"
	targetID   = "b2107f4d-8e35-4c9a-a1d6-0f93e7b5c218"
)

// appendix returns the fenced code blocks of Appendix A, so that the test runs
// against the specification itself and not against a copy.
func appendix(t *testing.T) []string {
	t.Helper()
	spec, err := os.ReadFile("../../spec.md")
	if err != nil {
		t.Fatal(err)
	}
	_, a, _ := strings.Cut(string(spec), "## Appendix A")
	a, _, _ = strings.Cut(a, "## Appendix B")
	var blocks []string
	for _, m := range regexp.MustCompile("(?s)```[a-z]*\n(.*?)```").FindAllStringSubmatch(a, -1) {
		blocks = append(blocks, m[1])
	}
	if len(blocks) != 10 {
		t.Fatalf("Appendix A has %d code blocks, want 10", len(blocks))
	}
	return blocks
}

const (
	targetVersion = "8e89f64d6a4f8dd2dc5b38f334ee2413b6e3ce2f8a1e75f3fc0983a5bbea9b95"
	oldVersion    = "70c1ca606f4b6b5500852dd788d151c7af49a6b98a7fd90e600c0980e2b01c5d"
	newVersion    = "0d6ee7369bd088f0ee6f912a19a6a4c5d36c1c381e91f38656a19c233dbbabb9"
)

var entryIDs = []string{
	"d076794fef173407ea516d85099cc82c889405de758790189d4ee690c940d5f2",
	"49269395c3f6b4491ac3b44d79bc0ec98956855e1c63fa1bbf5e0d1bd35efdae",
	"f2ddd6e9af311dcab8ab97ce392ba72ca35bb370cf3188b8b359a2e0b72d24f0",
}

func seal(t *testing.T, e Entry) Entry {
	t.Helper()
	id, err := e.Hash()
	if err != nil {
		t.Fatal(err)
	}
	e.ID = id
	return e
}

func simple(t *testing.T, id string, content map[string]any) *Requirement {
	t.Helper()
	r := &Requirement{ID: id, Status: "active", Group: []string{}, Labels: []string{},
		Fields: map[string]any{}, Content: content}
	r.Log = []Entry{seal(t, Entry{
		Prev: []string{}, Version: r.Version(), Author: "A <a@example.org>", Message: "m",
		Date: time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC),
		Set: map[string]any{"status": "active", "group": []any{}, "labels": []any{},
			"rationale": ""},
	})}
	return r
}

func appendixTree(t *testing.T) Tree {
	t.Helper()
	b := appendix(t)
	target := simple(t, targetID,
		map[string]any{"text": "The interface reacts without a noticeable delay."})
	return Tree{
		ConfigFile:                          []byte(b[7]),
		RequirementPath(targetID):           EncodeRequirement(target),
		LogPath(targetID):                   AppendLog(nil, target.Log...),
		RequirementPath(refiningID):         []byte(b[2]),
		LogPath(refiningID):                 []byte(b[3]),
		VersionPath(refiningID, oldVersion): []byte(b[4]),
		AttributesFile:                      []byte("* -text\n"),
		IndexFile: EncodeIndex(map[string]string{
			targetID: target.Log[0].ID, refiningID: entryIDs[2]}),
	}
}

func load(t *testing.T, snap Tree) (*Repository, []Finding, []Finding) {
	t.Helper()
	r, errs, notices, err := Load(snap, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r, errs, notices
}

func TestAppendixCanonicalJSON(t *testing.T) {
	t.Parallel()
	b := appendix(t)
	var errs []string
	m, _ := parseTOML([]byte(b[0]), "content", &errs)
	content := decodeContent(m["content"].(map[string]any), "content", &errs)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	r, _, _ := load(t, appendixTree(t))
	first := r.Requirements[refiningID].Log[0]

	tests := []struct {
		name  string
		value any
		json  string
		hash  string
	}{
		{"content", content, b[1], targetVersion},
		{"first log entry", first.Table(), b[5], entryIDs[0]},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := canon.Marshal(tt.value)
			if err != nil {
				t.Fatal(err)
			}
			if want := strings.TrimSuffix(tt.json, "\n"); string(got) != want {
				t.Errorf("canonical JSON\n got %s\nwant %s", got, want)
			}
			if h, _ := canon.Hash(tt.value); h != tt.hash {
				t.Errorf("hash = %s, want %s", h, tt.hash)
			}
		})
	}
}

// The hashes of the snapshot example are computed here from the blocks of the
// specification alone, and then compared with what the implementation makes.
func TestAppendixSnapshot(t *testing.T) {
	t.Parallel()
	b := appendix(t)
	refs, config, meta, canonical := b[6], b[7], b[8], strings.TrimSuffix(b[9], "\n")
	const (
		configSum = "5eb0eb30f038dd7232bf725ae51e2841657bbae34afce170404a7334ba48b727"
		id        = "b5636bb219d9aff4f7d674ebd04db9f38f9c5077151a637552641314a5c1434c"
		refsSum   = "14f23825523c10d73c30f11ea6ed521546c7f2ea50aa5bda80551fe71631d7e2"
		directory = "2027-01-16-b5636bb2"
	)
	sum := func(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
	if got := sum(refs); got != refsSum {
		t.Errorf("hash of refs.txt = %s", got)
	}
	if got := sum(config); got != configSum {
		t.Errorf("hash of shall.toml = %s", got)
	}
	if got := sum(canonical); got != id {
		t.Errorf("hash of the canonical JSON = %s", got)
	}

	tree := appendixTree(t)
	r, _, _ := load(t, tree)
	// The example leaves all but the one requirement out of consideration.
	only := &Repository{Requirements: map[string]*Requirement{
		refiningID: r.Requirements[refiningID]}}
	if got := string(only.EncodeRefs()); got != refs {
		t.Errorf("refs.txt\n got %q\nwant %q", got, refs)
	}
	s := &Snapshot{Name: "release-1.0", Description: "As delivered.",
		Date:   time.Date(2027, 1, 16, 8, 0, 0, 0, time.UTC),
		Author: "Hagen <hagen@example.org>"}
	files, err := s.Seal([]byte(refs), []byte(config))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := canon.Marshal(s.Table()); err != nil || string(got) != canonical {
		t.Errorf("canonical JSON %v\n got %s\nwant %s", err, got, canonical)
	}
	if s.ID != id || s.Refs != refsSum || s.Config != configSum || s.Dir != directory {
		t.Errorf("id %s, refs %s, config %s, directory %s", s.ID, s.Refs, s.Config, s.Dir)
	}
	path := SnapshotsDir + "/" + directory + "/"
	if got := string(files[path+"meta.toml"]); got != meta {
		t.Errorf("meta.toml\n got %q\nwant %q", got, meta)
	}

	// The files of the specification as they are pass the checks.
	tree[path+"meta.toml"], tree[path+"refs.txt"] = []byte(meta), []byte(refs)
	tree[path+"shall.toml"] = []byte(config)
	r, errs, _ := load(t, tree)
	if len(errs) > 0 || len(r.Snapshots) != 1 {
		t.Fatalf("errors %v, snapshots %v", errs, r.Snapshots)
	}
	then, missing := r.At(r.Snapshots[0], nil)
	req := then.Requirements[refiningID]
	if len(missing) > 0 || len(then.Requirements) != 1 || req.Version() != newVersion ||
		req.Status != "active" {
		t.Errorf("state %v %v", missing, then.Requirements)
	}
}

func TestAppendixRepository(t *testing.T) {
	t.Parallel()
	snap := appendixTree(t)
	r, errs, notices := load(t, snap)
	if len(errs) > 0 || len(notices) > 0 {
		t.Fatalf("errors %v, notices %v", errs, notices)
	}
	req := r.Requirements[refiningID]
	if req.Version() != newVersion {
		t.Errorf("version = %s", req.Version())
	}
	if _, ok := req.Versions[oldVersion]; !ok {
		t.Error("the superseded version was not read")
	}
	states, problems := replay(req.Log)
	if len(problems) > 0 {
		t.Fatal(problems)
	}
	for i, want := range []struct{ status, rationale, version string }{
		{"draft", "", oldVersion},
		{"draft", "", newVersion},
		{"active", "Tests with 80 ms and 60 ms showed that users notice the delay.", newVersion},
	} {
		e := req.Log[i]
		if h, _ := e.Hash(); h != entryIDs[i] || e.ID != entryIDs[i] {
			t.Errorf("entry %d: ID %s, hash %s", i+1, e.ID, h)
		}
		s := states[e.ID]
		if s.fields["status"] != want.status || s.fields["rationale"] != want.rationale ||
			s.version != want.version || len(s.links) != 1 {
			t.Errorf("state after entry %d = %+v", i+1, s)
		}
	}
	if got := ContentMessages(req, oldVersion); !slices.Equal(got,
		[]string{"User tests: input feels sluggish above 60 ms."}) {
		t.Errorf("messages = %q", got)
	}

	t.Run("files are written as the specification shows them", func(t *testing.T) {
		if got := string(AppendLog(nil, req.Log...)); got != string(snap[LogPath(refiningID)]) {
			t.Errorf("log.toml\n%s", got)
		}
		if got := string(EncodeRequirement(req)); got != string(snap[RequirementPath(refiningID)]) {
			t.Errorf("requirement.toml\n%s", got)
		}
	})

	t.Run("rewritten file is equivalent", func(t *testing.T) {
		again := maps.Clone(snap)
		again[RequirementPath(refiningID)] = EncodeRequirement(req)
		again[LogPath(refiningID)] = AppendLog(nil, req.Log...)
		r, errs, _ := load(t, again)
		if len(errs) > 0 {
			t.Fatal(errs)
		}
		for i, e := range r.Requirements[refiningID].Log {
			if h, _ := e.Hash(); h != entryIDs[i] {
				t.Errorf("entry %d changed its hash", i+1)
			}
		}
	})
}

func codes(findings []Finding) []string {
	var out []string
	for _, f := range findings {
		out = append(out, f.Code)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func TestCheckFindsDamage(t *testing.T) {
	t.Parallel()
	file := RequirementPath(refiningID)
	history := LogPath(refiningID)
	version := VersionPath(refiningID, oldVersion)
	replace := func(path, old, new string) func(Tree) {
		return func(s Tree) {
			s[path] = []byte(strings.Replace(string(s[path]), old, new, 1))
		}
	}
	b := appendix(t)
	const dir = "snapshots/2027-01-16-b5636bb2/"
	snapshot := func(change func(meta, refs *string)) func(Tree) {
		return func(s Tree) {
			refs, meta := b[6], b[8]
			change(&meta, &refs)
			s[dir+"meta.toml"] = []byte(meta)
			s[dir+"refs.txt"] = []byte(refs)
			s[dir+"shall.toml"] = []byte(b[7])
		}
	}
	// frozen damages the shall.toml of a sound snapshot.
	frozen := func(change func(Tree, string)) func(Tree) {
		return func(s Tree) {
			snapshot(func(meta, refs *string) {})(s)
			change(s, dir+"shall.toml")
		}
	}
	cutAt := func(s Tree) (first, second, third string) {
		parts := strings.Split(string(s[history]), "[[entry]]\n")
		return "[[entry]]\n" + parts[1], "[[entry]]\n" + parts[2], "[[entry]]\n" + parts[3]
	}
	// reseal the hash of refs.txt, so that what it names counts.
	refsOf := func(meta, refs *string, old, new string) {
		before := FileHash([]byte(*refs))
		*refs = strings.Replace(*refs, old, new, 1)
		*meta = strings.Replace(*meta, before, FileHash([]byte(*refs)), 1)
	}
	tests := []struct {
		name   string
		damage func(Tree)
		want   []string
	}{
		{"old message changed", replace(history, "sluggish", "slow"), []string{"log-hash"}},
		{"status changed by hand", replace(file, `status = "active"`, `status = "retired"`),
			[]string{"log-replay"}},
		{"text changed by hand", replace(file, "within 50 ms", "within 70 ms"),
			[]string{"log-replay"}},
		{"old version changed", replace(version, "100 ms", "10 ms"),
			[]string{"version-hash"}},
		{"old version removed", func(s Tree) { delete(s, version) },
			[]string{"version-missing"}},
		{"log entry removed", func(s Tree) {
			first, _, third := cutAt(s)
			s[history] = []byte(first + third)
		}, []string{"log-structure"}},
		{"log reordered", func(s Tree) {
			first, second, third := cutAt(s)
			s[history] = []byte(second + "\n" + first + third)
		}, []string{"log-structure"}},
		{"log missing", func(s Tree) { delete(s, history) }, []string{"format"}},
		{"log not a file", func(s Tree) { s[history] = nil }, []string{"format"}},
		{"log empty", func(s Tree) { s[history] = []byte{} }, []string{"format"}},
		{"log without entries", func(s Tree) { s[history] = []byte("entry = []\n") },
			[]string{"format"}},
		{"log as an inline list", func(s Tree) {
			s[history] = []byte("# by hand\nentry = [{id = \"x\"}]\n")
		}, []string{"format"}},
		{"log truncated within an entry", func(s Tree) {
			s[history] = s[history][:len(s[history])-40]
		}, []string{"format"}},
		{"log truncated between entries", func(s Tree) {
			first, second, _ := cutAt(s)
			s[history] = []byte(first + second)
		}, []string{"index", "log-replay"}},
		{"unknown key in the log", replace(history, "[[entry]]", "note = 1\n[[entry]]"),
			[]string{"format"}},
		{"log left in requirement.toml", func(s Tree) {
			s[file] = append(s[file],
				strings.ReplaceAll(strings.ReplaceAll(string(s[history]), "[[entry]]", "[[log]]"),
					"[entry.set]", "[log.set]")...)
		}, []string{"format"}},
		{"log without requirement.toml", func(s Tree) { delete(s, file) },
			[]string{"format"}},
		{"second log file", func(s Tree) {
			s["requirements/"+refiningID+"/log-2.toml"] = s[history]
		}, []string{"format"}},
		{"unknown key", replace(file, "status", "colour = \"red\"\nstatus"), []string{"format"}},
		{"unknown file", func(s Tree) {
			s["requirements/"+refiningID+"/notes.txt"] = []byte("x")
		}, []string{"format"}},
		{"string not normalized", replace(file, `x-team = "network"`, `x-team = " network"`),
			[]string{"format"}},
		{"label not declared", replace(ConfigFile, `"llr"`, ``), []string{"undeclared"}},
		{"parent group not declared", replace(ConfigFile, `["gui"], `, ``), []string{"format"}},
		{"link removed twice", func(s Tree) {
			reseal(t, s, func(r *Requirement) {
				gone := Link{Type: "replaces", Target: targetID}.String()
				appendEntry(t, r, Entry{LinkRemove: []string{gone}})
			})
		}, []string{"log-replay"}},
		{"link added twice", func(s Tree) {
			reseal(t, s, func(r *Requirement) {
				appendEntry(t, r, Entry{LinkAdd: []string{r.Links[0].String()}})
			})
		}, []string{"log-replay"}},
		{"empty attachment list in set", func(s Tree) {
			reseal(t, s, func(r *Requirement) {
				appendEntry(t, r, Entry{Set: map[string]any{"attachment": []any{}}})
			})
		}, nil},
		{"version file the log does not name", func(s Tree) {
			c := map[string]any{"text": "never used"}
			h, err := canon.Hash(c)
			if err != nil {
				t.Fatal(err)
			}
			s[VersionPath(refiningID, h)] = EncodeContent(c)
		}, []string{"format"}},
		{"attachment file nobody names", func(s Tree) {
			s[AttachmentPath(refiningID, FileHash([]byte("x")))] = []byte("x")
		}, []string{"format"}},
		{"attachment file changed", func(s Tree) {
			s[AttachmentPath(refiningID, FileHash([]byte("x")))] = []byte("y")
		}, []string{"attachment-hash"}},
		{"log cut off with its effects", func(s Tree) {
			first, second, _ := cutAt(s)
			s[history] = []byte(first + second)
			text := strings.Replace(string(s[file]), `status = "active"`, `status = "draft"`, 1)
			s[file] = []byte(strings.Replace(text,
				`rationale = "Tests with 80 ms and 60 ms showed that users notice the delay."`,
				`rationale = ""`, 1))
		}, []string{"index"}},
		{"index missing", func(s Tree) { delete(s, IndexFile) }, []string{"index"}},
		{"index lacks a line", func(s Tree) {
			_, rest, _ := strings.Cut(string(s[IndexFile]), "\n")
			s[IndexFile] = []byte(rest)
		}, []string{"index"}},
		{"index without final LF", func(s Tree) {
			s[IndexFile] = s[IndexFile][:len(s[IndexFile])-1]
		}, []string{"index"}},
		{"index out of order", func(s Tree) {
			lines := strings.SplitAfter(string(s[IndexFile]), "\n")
			s[IndexFile] = []byte(lines[1] + lines[0])
		}, []string{"index"}},
		{"index with CR LF", replace(IndexFile, "\n", "\r\n"), []string{"index"}},
		{"attributes missing", func(s Tree) { delete(s, AttributesFile) },
			[]string{"gitattributes"}},
		{"attributes without the line", replace(AttributesFile, "* -text", "*.png binary"),
			[]string{"gitattributes"}},
		{"target missing", func(s Tree) {
			delete(s, RequirementPath(targetID))
			delete(s, LogPath(targetID))
		},
			[]string{"index", "link-target"}},
		{"snapshot changed", snapshot(func(meta, refs *string) {
			*meta = strings.Replace(*meta, "As delivered.", "As planned.", 1)
		}), []string{"snapshot-hash"}},
		{"refs.txt changed", snapshot(func(meta, refs *string) {
			*refs = strings.Replace(*refs, "f2ddd6", "49269 3", 1)
		}), []string{"format"}},
		{"refs.txt names another entry", snapshot(func(meta, refs *string) {
			*refs = strings.Replace(*refs, entryIDs[2], entryIDs[1], 1)
		}), []string{"snapshot-hash"}},
		{"refs.txt with a wrong hash", snapshot(func(meta, refs *string) {
			*refs = strings.Replace(*refs, entryIDs[2], oldVersion, 1)
		}), []string{"snapshot-hash"}},
		{"snapshot names a missing entry", snapshot(func(meta, refs *string) {
			refsOf(meta, refs, entryIDs[2], oldVersion)
		}), []string{"snapshot-hash", "snapshot-ref"}},
		{"version of another entry", snapshot(func(meta, refs *string) {
			refsOf(meta, refs, newVersion, oldVersion)
		}), []string{"snapshot-hash", "snapshot-ref"}},
		{"snapshot of a missing requirement", snapshot(func(meta, refs *string) {
			refsOf(meta, refs, refiningID, "00000000-0000-4000-8000-000000000000")
		}), []string{"snapshot-hash", "snapshot-ref"}},
		{"snapshot without a name", snapshot(func(meta, refs *string) {
			*meta = strings.Replace(*meta, "name = \"release-1.0\"\n", "", 1)
		}), []string{"format"}},
		{"snapshot name", snapshot(func(meta, refs *string) {
			*meta = strings.Replace(*meta, "release-1.0", "Release 1", 1)
		}), []string{"format"}},
		{"snapshot with an unknown key", snapshot(func(meta, refs *string) {
			*meta += "note = \"x\"\n"
		}), []string{"format"}},
		{"snapshot without refs.txt", func(s Tree) {
			snapshot(func(meta, refs *string) {})(s)
			delete(s, dir+"refs.txt")
		}, []string{"format"}},
		{"unknown file in snapshots", func(s Tree) { s["snapshots/notes.txt"] = []byte("x") },
			[]string{"format"}},
		{"snapshot in another directory", func(s Tree) {
			snapshot(func(meta, refs *string) {})(s)
			for _, f := range []string{"meta.toml", "refs.txt", "shall.toml"} {
				s["snapshots/2027-01-16-00000000/"+f] = s[dir+f]
				delete(s, dir+f)
			}
		}, []string{"snapshot-hash"}},
		{"frozen configuration changed", frozen(func(s Tree, p string) {
			s[p] = []byte(strings.Replace(string(s[p]), `"llr"`, `"other"`, 1))
		}), []string{"snapshot-hash"}},
		{"frozen configuration reformatted", frozen(func(s Tree, p string) {
			s[p] = append(s[p], "# a comment\n"...)
		}), []string{"snapshot-hash"}},
		{"frozen configuration missing", frozen(func(s Tree, p string) { delete(s, p) }),
			[]string{"format"}},
		{"frozen configuration broken", frozen(func(s Tree, p string) { s[p] = []byte("x =") }),
			[]string{"format"}},
		{"frozen configuration of another version", frozen(func(s Tree, p string) {
			s[p] = []byte("spec-version = \"9.9\"\n")
		}), []string{"format"}},
		{"snapshot with the old remote table", snapshot(func(meta, refs *string) {
			*meta += "\n[[remote]]\nname = \"r\"\nurl = \"u\"\ncommit = \"c\"\n"
		}), []string{"format"}},
		{"snapshot without config", snapshot(func(meta, refs *string) {
			*meta, _, _ = strings.Cut(*meta, "config = ")
		}), []string{"format"}},
		{"partner", func(s Tree) {
			s[ConfigFile] = append(s[ConfigFile],
				"\n[[remote]]\nname = \"r\"\nurl = \"u\"\ncommit = \"c\"\n"...)
		}, []string{"remote-missing"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			snap := appendixTree(t)
			tt.damage(snap)
			_, errs, _ := load(t, snap)
			if got := codes(errs); !slices.Equal(got, tt.want) {
				t.Errorf("codes = %v, want %v (%v)", got, tt.want, errs)
			}
		})
	}
}

func TestMergeEntry(t *testing.T) {
	t.Parallel()
	req := simple(t, targetID, map[string]any{"text": "base"})
	date := req.Log[0].Date
	next := func(prev []string, set map[string]any) Entry {
		return seal(t, Entry{Prev: prev, Version: req.Version(), Date: date,
			Author: "A <a@example.org>", Message: "m", Set: set})
	}
	ours := next([]string{req.Log[0].ID}, map[string]any{"rationale": "ours"})
	theirs := next([]string{req.Log[0].ID}, map[string]any{"status": "retired"})
	// Relative to the first predecessor, so "theirs" contributes only by name.
	merge := next([]string{ours.ID, theirs.ID}, map[string]any{"status": "rejected"})
	req.Log = append(req.Log, ours, theirs, merge)
	req.Status, req.Rationale = "rejected", "ours"

	if f := checkRequirement(req, damage{}); len(f) > 0 {
		t.Fatal(f)
	}
	req.Status = "retired"
	if got := codes(checkRequirement(req, damage{})); !slices.Equal(got, []string{"log-replay"}) {
		t.Errorf("codes = %v", got)
	}

	t.Run("two heads", func(t *testing.T) {
		req.Log = req.Log[:3]
		if got := codes(checkRequirement(req, damage{})); !slices.Equal(got, []string{"log-structure"}) {
			t.Errorf("codes = %v", got)
		}
	})
}

func TestEncodeStrings(t *testing.T) {
	t.Parallel()
	for _, s := range []string{
		"plain", `quote " and \ backslash`, "two\nlines", "\"\"\"\nquotes\"\"\"", "tab\there",
		"ends with quote\nx\"", "a\n\nb\\", "Umlaut ä, degree °C",
	} {
		var errs []string
		m, ok := parseTOML(EncodeContent(map[string]any{"text": s}), "t", &errs)
		if !ok {
			t.Fatalf("%q: %v", s, errs)
		}
		if got := m["content"].(map[string]any)["text"]; got != s {
			t.Errorf("round trip of %q gave %q", s, got)
		}
	}
}

func TestNormalize(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, in, want string
		fails          bool
	}{
		{"nfc", "a\u0308", "\u00e4", false},
		{"line endings", "a\r\nb\rc", "a\nb\nc", false},
		{"outer space", " \n a b \t\n", "a b", false},
		{"control", "a\x1bb", "", true},
		{"encoding", "a\xffb", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Normalize(tt.in)
			if (err != nil) != tt.fails || got != tt.want {
				t.Errorf("Normalize(%q) = %q, %v", tt.in, got, err)
			}
		})
	}
}

func FuzzContentRoundTrip(f *testing.F) {
	f.Add("a \"b\"\n\\c")
	f.Fuzz(func(t *testing.T, s string) {
		n, err := Normalize(s)
		if err != nil {
			t.Skip()
		}
		var errs []string
		m, ok := parseTOML(EncodeContent(map[string]any{"text": n}), "t", &errs)
		if !ok || m["content"].(map[string]any)["text"] != n {
			t.Errorf("%q did not survive: %v", n, errs)
		}
	})
}

// appendEntry adds a correctly hashed entry after the head.
func appendEntry(t *testing.T, r *Requirement, e Entry) {
	t.Helper()
	e.Prev = []string{r.Log[len(r.Log)-1].ID}
	e.Version, e.Author, e.Message = r.Version(), "A <a@example.org>", "m"
	e.Date = r.Log[0].Date
	r.Log = append(r.Log, seal(t, e))
}

func reseal(t *testing.T, s Tree, change func(*Requirement)) {
	t.Helper()
	r, _, _ := load(t, s)
	req := r.Requirements[refiningID]
	change(req)
	s[RequirementPath(refiningID)] = EncodeRequirement(req)
	s[LogPath(refiningID)] = AppendLog(nil, req.Log...)
	s[IndexFile] = EncodeIndex(r.Heads())
}

func TestAttachmentRoundTrip(t *testing.T) {
	t.Parallel()
	data := []byte("\x89PNG\r\n\x00")
	a := Attachment{Name: "mockup", Type: "image/png", Hash: FileHash(data),
		Description: "two\nlines \"quoted\""}
	req := simple(t, targetID, map[string]any{"text": "t"})
	old := req.Version()
	SetContentAttachments(req.Content, []Attachment{a})
	if req.Version() == old {
		t.Fatal("a binding attachment must change the version")
	}
	req.Versions = map[string]map[string]any{old: {"text": "t"}}
	req.Attachments = []Attachment{{Name: "sketch", Type: "text/plain", Hash: a.Hash,
		Description: "d"}}
	appendEntry(t, req, Entry{Set: map[string]any{
		"attachment": AttachmentList(req.Attachments)}})
	req.Attachments = nil
	appendEntry(t, req, Entry{Set: map[string]any{"attachment": []any{}}})

	snap := Tree{
		ConfigFile:                       EncodeConfig(&Config{SpecVersion: SpecVersion}),
		RequirementPath(targetID):        EncodeRequirement(req),
		LogPath(targetID):                AppendLog(nil, req.Log...),
		VersionPath(targetID, old):       EncodeContent(req.Versions[old]),
		AttributesFile:                   []byte("* -text\n"),
		IndexFile:                        EncodeIndex(map[string]string{targetID: req.Log[len(req.Log)-1].ID}),
		AttachmentPath(targetID, a.Hash): data,
	}
	r, errs, _ := load(t, snap)
	if len(errs) > 0 {
		t.Fatalf("%v\n%s", errs, snap[RequirementPath(targetID)])
	}
	got := r.Requirements[targetID]
	if got.Version() != req.Version() || !slices.Equal(ContentAttachments(got.Content),
		[]Attachment{a}) {
		t.Errorf("content %v", got.Content)
	}
	// The log still names the file, so losing it is an error.
	delete(snap, AttachmentPath(targetID, a.Hash))
	_, errs, _ = load(t, snap)
	if got := codes(errs); !slices.Equal(got, []string{"attachment-missing"}) {
		t.Errorf("codes = %v", got)
	}
}

func FuzzRefsForms(f *testing.F) {
	f.Add(refiningID)
	f.Add(newVersion)
	f.Add("3f9a6c1e-52d7-4b08-9e3a-7c15d0f2a86-")
	f.Fuzz(func(t *testing.T, s string) {
		if isUUID(s) != uuidPattern.MatchString(s) || isHash(s) != hashPattern.MatchString(s) {
			t.Errorf("%q: the forms differ", s)
		}
	})
}

func TestAttributeRules(t *testing.T) {
	t.Parallel()
	tests := []struct {
		line string
		ok   bool
	}{
		{"", true},
		{"# * text", true},
		{"*.png binary", true},
		{"*.sh text eol=lf", true},
		{"docs/** filter=lfs", true},
		{"*.toml -text -filter", true},
		{"requirements/ text", true}, // a directory pattern matches no file
		{"* !eol", false},
		{"* !diff", true},
		{"* ident", false},
		{"*.toml -ident", true},
		{"* text", false},
		{"* text=auto", false},
		{"* !text", false},
		{"*.toml eol=crlf", false},
		{"shall.index text", false},
		{"/shall.index text", false},
		{"shall.* filter=x", false},
		{"requirements/** filter=lfs", false},
		{"**/attachments/* filter=lfs", false},
		{"requirements/*/versions/*.toml text", false},
		{"requirements/*.toml text", true}, // "*" does not cross a slash
		{".gitattributes working-tree-encoding=UTF-16", false},
		{"shall.[it]* text", false},
		{`"shall.toml" text`, false},
		{"[attr]lf text eol=lf\n*.toml lf", false},
		{"[attr]lf text eol=lf\n*.sh lf", true},
	}
	for _, tt := range tests {
		t.Run(tt.line, func(t *testing.T) {
			f := checkAttributes(Tree{AttributesFile: []byte("* -text\n" + tt.line + "\n")})
			if (len(f) == 0) != tt.ok {
				t.Errorf("findings %v, want ok = %v", f, tt.ok)
			}
		})
	}
}

// Enough requirements to be decoded in parallel, with a finding in some of them.
func TestLoadMany(t *testing.T) {
	t.Parallel()
	snap := Tree{
		ConfigFile:     EncodeConfig(&Config{SpecVersion: SpecVersion}),
		AttributesFile: []byte("* -text\n"),
	}
	heads := map[string]string{}
	var broken []string
	for i := range 200 {
		id := fmt.Sprintf("%08x-0000-4000-8000-000000000000", i)
		req := simple(t, id, map[string]any{"text": "t"})
		snap[RequirementPath(id)] = EncodeRequirement(req)
		snap[LogPath(id)] = AppendLog(nil, req.Log...)
		heads[id] = req.Log[0].ID
		if i%7 == 0 {
			snap[LogPath(id)] = []byte("x =")
			broken = append(broken, id)
		}
	}
	snap[IndexFile] = EncodeIndex(heads)
	r, errs, _ := load(t, snap)
	var got []string
	for _, f := range errs {
		if f.Code != "format" {
			t.Fatalf("finding %+v", f)
		}
		got = append(got, f.IDs...)
	}
	if len(r.Requirements) != 200 || !slices.Equal(got, broken) {
		t.Errorf("%d requirements, findings for %v", len(r.Requirements), got)
	}
}
