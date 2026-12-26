package repo

import (
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"shall/internal/canon"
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
	for _, m := range regexp.MustCompile("(?s)```[a-z]+\n(.*?)```").FindAllStringSubmatch(a, -1) {
		blocks = append(blocks, m[1])
	}
	if len(blocks) != 5 {
		t.Fatalf("Appendix A has %d code blocks, want 5", len(blocks))
	}
	return blocks
}

const (
	targetVersion = "8e89f64d6a4f8dd2dc5b38f334ee2413b6e3ce2f8a1e75f3fc0983a5bbea9b95"
	oldVersion    = "70c1ca606f4b6b5500852dd788d151c7af49a6b98a7fd90e600c0980e2b01c5d"
	newVersion    = "0d6ee7369bd088f0ee6f912a19a6a4c5d36c1c381e91f38656a19c233dbbabb9"
)

var entryIDs = []string{
	"c429f0d0d3eab644271a58e644bb36bd4a2b0b75e9b970c58e92d46f2d4883a5",
	"c1bd5cf54a0aac371c300fd2e0424251060f747d88cdb8d86ccda3407b9aaccb",
	"653bf9d7e3e6b426b84e9d30a75bd9b2c7cb4d9cd6d96719d12b58c93e53bfd2",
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

func appendixSnapshot(t *testing.T) Snapshot {
	t.Helper()
	b := appendix(t)
	config := Config{SpecVersion: SpecVersion, Groups: [][]string{{"gui"}, {"gui", "left"}},
		Labels: []string{"llr"},
		Fields: map[string]Field{"x-team": {Type: "string", Default: ""}}}
	target := simple(t, targetID,
		map[string]any{"text": "The interface reacts without a noticeable delay."})
	return Snapshot{
		ConfigFile:                          EncodeConfig(&config),
		RequirementPath(targetID):           EncodeRequirement(target),
		RequirementPath(refiningID):         []byte(b[2]),
		VersionPath(refiningID, oldVersion): []byte(b[3]),
		AttributesFile:                      []byte("* -text\n"),
		IndexFile: EncodeIndex(map[string]string{
			targetID: target.Log[0].ID, refiningID: entryIDs[2]}),
	}
}

func load(t *testing.T, snap Snapshot) (*Repository, []Finding, []Finding) {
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
	r, _, _ := load(t, appendixSnapshot(t))
	first := r.Requirements[refiningID].Log[0]

	tests := []struct {
		name  string
		value any
		json  string
		hash  string
	}{
		{"content", content, b[1], targetVersion},
		{"first log entry", first.Table(), b[4], entryIDs[0]},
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

func TestAppendixRepository(t *testing.T) {
	t.Parallel()
	snap := appendixSnapshot(t)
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

	t.Run("rewritten file is equivalent", func(t *testing.T) {
		again := maps.Clone(snap)
		again[RequirementPath(refiningID)] = EncodeRequirement(req)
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
	version := VersionPath(refiningID, oldVersion)
	replace := func(path, old, new string) func(Snapshot) {
		return func(s Snapshot) {
			s[path] = []byte(strings.Replace(string(s[path]), old, new, 1))
		}
	}
	tests := []struct {
		name   string
		damage func(Snapshot)
		want   []string
	}{
		{"old message changed", replace(file, "100 ms.", "90 ms."), []string{"log-hash"}},
		{"status changed by hand", replace(file, `status = "active"`, `status = "retired"`),
			[]string{"log-replay"}},
		{"text changed by hand", replace(file, "within 50 ms", "within 70 ms"),
			[]string{"log-replay", "version-missing"}},
		{"old version changed", replace(version, "100 ms", "10 ms"),
			[]string{"version-hash", "version-missing"}},
		{"old version removed", func(s Snapshot) { delete(s, version) },
			[]string{"version-missing"}},
		{"log entry removed", func(s Snapshot) {
			text := string(s[file])
			start := strings.Index(text, "[[log]]\nid = \"c1bd")
			end := strings.Index(text, "[[log]]\nid = \"653b")
			s[file] = []byte(text[:start] + text[end:])
		}, []string{"log-structure"}},
		{"unknown key", replace(file, "status", "colour = \"red\"\nstatus"), []string{"format"}},
		{"unknown file", func(s Snapshot) {
			s["requirements/"+refiningID+"/notes.txt"] = []byte("x")
		}, []string{"format"}},
		{"string not normalized", replace(file, `x-team = "network"`, `x-team = " network"`),
			[]string{"format"}},
		{"label not declared", replace(ConfigFile, `"llr"`, ``), []string{"undeclared"}},
		{"parent group not declared", replace(ConfigFile, `["gui"], `, ``), []string{"undeclared"}},
		{"link removed twice", func(s Snapshot) {
			reseal(t, s, func(r *Requirement) {
				gone := Link{Type: "replaces", Target: targetID, Version: targetVersion}.String()
				appendEntry(t, r, Entry{LinkRemove: []string{gone}})
			})
		}, []string{"log-replay"}},
		{"link added twice", func(s Snapshot) {
			reseal(t, s, func(r *Requirement) {
				appendEntry(t, r, Entry{LinkAdd: []string{r.Links[0].String()}})
			})
		}, []string{"log-replay"}},
		{"empty attachment list in set", func(s Snapshot) {
			reseal(t, s, func(r *Requirement) {
				appendEntry(t, r, Entry{Set: map[string]any{"attachment": []any{}}})
			})
		}, nil},
		{"version file the log does not name", func(s Snapshot) {
			c := map[string]any{"text": "never used"}
			h, err := canon.Hash(c)
			if err != nil {
				t.Fatal(err)
			}
			s[VersionPath(refiningID, h)] = EncodeContent(c)
		}, []string{"format"}},
		{"attachment file nobody names", func(s Snapshot) {
			s[AttachmentPath(refiningID, FileHash([]byte("x")))] = []byte("x")
		}, []string{"format"}},
		{"attachment file changed", func(s Snapshot) {
			s[AttachmentPath(refiningID, FileHash([]byte("x")))] = []byte("y")
		}, []string{"attachment-hash", "format"}},
		{"log cut off with its effects", func(s Snapshot) {
			text := string(s[file])
			start := strings.Index(text, "\n[[log]]\nid = \"653b")
			text = text[:start]
			text = strings.Replace(text, `status = "active"`, `status = "draft"`, 1)
			s[file] = []byte(strings.Replace(text,
				`rationale = "Tests with 80 ms and 60 ms showed that users notice the delay."`,
				`rationale = ""`, 1))
		}, []string{"index"}},
		{"index missing", func(s Snapshot) { delete(s, IndexFile) }, []string{"index"}},
		{"index lacks a line", func(s Snapshot) {
			_, rest, _ := strings.Cut(string(s[IndexFile]), "\n")
			s[IndexFile] = []byte(rest)
		}, []string{"index"}},
		{"index without final LF", func(s Snapshot) {
			s[IndexFile] = s[IndexFile][:len(s[IndexFile])-1]
		}, []string{"index"}},
		{"index out of order", func(s Snapshot) {
			lines := strings.SplitAfter(string(s[IndexFile]), "\n")
			s[IndexFile] = []byte(lines[1] + lines[0])
		}, []string{"index"}},
		{"index with CR LF", replace(IndexFile, "\n", "\r\n"), []string{"index"}},
		{"attributes missing", func(s Snapshot) { delete(s, AttributesFile) },
			[]string{"gitattributes"}},
		{"attributes without the line", replace(AttributesFile, "* -text", "*.png binary"),
			[]string{"gitattributes"}},
		{"target missing", func(s Snapshot) { delete(s, RequirementPath(targetID)) },
			[]string{"index", "link-target"}},
		{"partner", func(s Snapshot) {
			s[ConfigFile] = append(s[ConfigFile],
				"\n[[remote]]\nname = \"r\"\nurl = \"u\"\ncommit = \"c\"\n"...)
		}, []string{"remote-missing"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			snap := appendixSnapshot(t)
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

	if f := checkLog(req); len(f) > 0 {
		t.Fatal(f)
	}
	req.Status = "retired"
	if got := codes(checkLog(req)); !slices.Equal(got, []string{"log-replay"}) {
		t.Errorf("codes = %v", got)
	}

	t.Run("two heads", func(t *testing.T) {
		req.Log = req.Log[:3]
		if got := codes(checkLog(req)); !slices.Equal(got, []string{"log-structure"}) {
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

func reseal(t *testing.T, s Snapshot, change func(*Requirement)) {
	t.Helper()
	r, _, _ := load(t, s)
	req := r.Requirements[refiningID]
	change(req)
	s[RequirementPath(refiningID)] = EncodeRequirement(req)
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

	snap := Snapshot{
		ConfigFile:                       EncodeConfig(&Config{SpecVersion: SpecVersion}),
		RequirementPath(targetID):        EncodeRequirement(req),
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
			f := checkAttributes(Snapshot{AttributesFile: []byte("* -text\n" + tt.line + "\n")})
			if (len(f) == 0) != tt.ok {
				t.Errorf("findings %v, want ok = %v", f, tt.ok)
			}
		})
	}
}
