package repo

import (
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// The states a term can be in.
const (
	TermActive  = "active"
	TermRemoved = "removed"
)

// Longest values of a term in code points, see
// 2fcb5870-adc7-43ff-8813-b0faa8582d9c:
// e6a861b0d870985d02ba5fe4e34e93108bb07b8dd7fc11d676a4e23d18974d7d.
const (
	maxTerm         = 128
	maxAbbreviation = 32
	maxDescription  = 512
)

// TermState is what a term means at one time. Two states are compared as a
// whole.
type TermState struct {
	Term         string
	Status       string
	Description  string
	Abbreviation string // empty if there is none
}

// TermEntry is one entry of the log of a term: the complete state after a
// change.
type TermEntry struct {
	Date    time.Time
	Author  string
	Agent   string
	Message string
	TermState
}

// Key tells entries apart that differ in any of their values.
func (e TermEntry) Key() string {
	return strings.Join([]string{e.Date.UTC().Format(DateFormat), e.Author, e.Agent, e.Message,
		e.Term, e.Status, e.Description, e.Abbreviation}, "\x00")
}

// Term is the content of one file in terms/.
type Term struct {
	TermState
	Log []TermEntry

	// damaged is set if the file has errors of its own, so that its log cannot
	// be relied on.
	damaged bool
}

// Modified is the date of the last entry.
func (t *Term) Modified() time.Time {
	if len(t.Log) == 0 {
		return time.Time{}
	}
	return t.Log[len(t.Log)-1].Date
}

// Sound reports whether the file has no errors of its own.
func (t *Term) Sound() bool { return !t.damaged }

// Complete reports whether the term has all that its output needs.
func (t *Term) Complete() bool {
	return (t.Status == TermActive || t.Status == TermRemoved) && t.Description != "" &&
		len(t.Log) > 0
}

// Active reports whether the term is in use.
func (t *Term) Active() bool { return t.Status == TermActive }

// Clone returns a copy that can be changed without affecting t.
func (t *Term) Clone() *Term {
	c := *t
	c.Log = slices.Clone(t.Log)
	return &c
}

// Record appends the current state to the log.
func (t *Term) Record(date time.Time, author, agent, message string) {
	t.Log = append(t.Log, TermEntry{Date: date, Author: author, Agent: agent, Message: message,
		TermState: t.TermState})
}

// Glossary holds the terms of one partner. They are read-only.
type Glossary struct {
	Partner string
	Terms   []*Term // ordered by their lowercase form
}

// Fold is the form in which terms and abbreviations are compared, see
// 70ca17be-dc13-46d5-9ba0-0f77f9711d9d:
// f375258b97bd98cb63383dc501950ecfdbc8ec41b475fbd5ed303e84f217f778.
func Fold(name string) string { return strings.ToLower(name) }

// TermPath returns the file of a term, see
// 2e79cbd3-cf99-4794-b44d-38670438f107:
// 81848ebf0a557722538915015f0d2200cd8378521752ef6fca6537ad499a9319.
func TermPath(term string) string {
	return fmt.Sprintf("%s/%x.toml", TermsDir, sha256.Sum256([]byte(Fold(term))))
}

// The rules for the form of the values of a term, see
// bec73235-c867-4fab-8441-4e291a7f5a32:
// 271a493920f656671f7e9324ad2a8b339c1116886fde85409cb9a7e20a24153f.

// CheckTermName checks a term.
func CheckTermName(s string) error { return checkName("the term", s, maxTerm) }

// CheckAbbreviation checks an abbreviation.
func CheckAbbreviation(s string) error {
	return checkName("the abbreviation", s, maxAbbreviation)
}

// CheckDescription checks the description of a term.
func CheckDescription(s string) error { return checkLine("the description", s, maxDescription) }

func checkLine(what, s string, longest int) error {
	switch n := utf8.RuneCountInString(s); {
	case n == 0:
		return errors.New(what + " must not be empty")
	case n > longest:
		return fmt.Errorf("%s has %d characters, at most %d are possible", what, n, longest)
	case strings.ContainsAny(s, "\n\t"):
		return errors.New(what + " must be a single line without tabs")
	}
	return nil
}

func checkName(what, s string, longest int) error {
	if err := checkLine(what, s, longest); err != nil {
		return err
	}
	space := true // no space at the start
	for _, r := range s {
		if !unicode.IsSpace(r) {
			space = false
			continue
		}
		if r != ' ' || space {
			return errors.New(what + " may only contain single spaces between words")
		}
		space = true
	}
	if space {
		return errors.New(what + " may only contain single spaces between words")
	}
	return nil
}

// SortedTerms returns the terms ordered by their lowercase form.
func (r *Repository) SortedTerms() []*Term {
	var out []*Term
	for _, k := range slices.Sorted(maps.Keys(r.Terms)) {
		out = append(out, r.Terms[k])
	}
	return out
}

// FindTerm returns the term that name means: the active one with that term or
// abbreviation, else the removed one with that term, nil if there is none. See
// 7f6cd303-04c1-4372-8a13-f81c2552b4c7:
// 90b318e6283c6892bc71729f68647257a3dbc0432db2c9b41c9a326ab9789376.
func FindTerm(terms []*Term, name string) *Term {
	name = Fold(name)
	matches := []func(*Term) bool{
		func(t *Term) bool { return t.Active() && Fold(t.Term) == name },
		func(t *Term) bool { return t.Active() && Fold(t.Abbreviation) == name },
		func(t *Term) bool { return Fold(t.Term) == name },
	}
	for _, match := range matches {
		if i := slices.IndexFunc(terms, match); i >= 0 && name != "" {
			return terms[i]
		}
	}
	return nil
}

// checkDuplicates reports names that more than one active term uses, see
// 53ff3d44-fec5-44fe-aa4b-7793d7a16734:
// 81f20fb66b8991d2e19442078eab891cfd234961555786f6db6db3d7c4437d6f.
func (r *Repository) checkDuplicates() []Finding {
	used := map[string][]string{} // folded name -> terms, once per use
	for _, t := range r.SortedTerms() {
		if !t.Active() {
			continue
		}
		used[Fold(t.Term)] = append(used[Fold(t.Term)], t.Term)
		if t.Abbreviation != "" {
			used[Fold(t.Abbreviation)] = append(used[Fold(t.Abbreviation)], t.Term)
		}
	}
	var out []Finding
	for _, name := range slices.Sorted(maps.Keys(used)) {
		terms := used[name]
		if len(terms) < 2 {
			continue
		}
		slices.Sort(terms)
		terms = slices.Compact(terms)
		quoted := make([]string, len(terms))
		for i, t := range terms {
			quoted[i] = fmt.Sprintf("%q", t)
		}
		what := "is the name of the terms " + strings.Join(quoted, " and ")
		if len(terms) == 1 {
			what = "is both the term and its abbreviation"
		}
		out = append(out, TermFinding("term-duplicate",
			fmt.Sprintf("%q %s", name, what), terms...))
	}
	return out
}

// TermFinding builds a finding about terms, see
// d1d5541c-1414-46a1-b28c-5018daaf4cea:
// 7ee35acd437bc42d69e094b13d8f4c1c0db04dbbc0058e1288cde94b7cd501c5.
func TermFinding(code, message string, terms ...string) Finding {
	f := finding(code, message)
	for _, t := range terms {
		if t != "" {
			f.Terms = append(f.Terms, t)
		}
	}
	slices.Sort(f.Terms)
	f.Terms = slices.Compact(f.Terms)
	return f
}

// termFile is what one file in terms/ holds. It depends on the path and the
// bytes only, which makes it safe to cache.
type termFile struct {
	term     *Term // nil if it cannot be read
	misnamed string
	findings []Finding
}

func decodeTerm(path string, data []byte) *termFile {
	out := &termFile{}
	var errs []string
	m, ok := parseTOML(data, path, &errs)
	if !ok {
		out.findings = []Finding{finding("format", errs[0])}
		return out
	}
	t := newTable(m, path, &errs)
	term := &Term{TermState: t.termState()}
	tables := t.tables("entry", true)
	if countHeadings(data) != len(tables) {
		t.fail("the entries must be written with the heading [[entry]]")
	}
	for i, em := range tables {
		et := newTable(em, fmt.Sprintf("%s: log entry %d", path, i+1), &errs)
		e := TermEntry{Author: et.str("author", true), Message: et.str("message", true)}
		e.Date = et.date("date")
		if et.sound("author") && !authorPattern.MatchString(e.Author) {
			et.fail("author is not of the form %q", "Name <email>")
		}
		if et.sound("message") && e.Message == "" {
			et.fail("message must not be empty")
		}
		if _, ok := em["agent"]; ok {
			if e.Agent = et.str("agent", true); et.sound("agent") && e.Agent == "" {
				et.fail("agent must not be empty")
			}
		}
		e.TermState = et.termState()
		et.done()
		term.Log = append(term.Log, e)
	}
	t.done()

	report := func(code, message string) {
		out.findings = append(out.findings, TermFinding(code, message, term.Term))
	}
	// See ce2ae623-6d76-4e28-8150-6ea7ad6c418e:
	// 189004932390645c7665b7c62f6ca2527c853d3976d622ce9be0639ce0d1acf6.
	named := t.sound("term") && path == TermPath(term.Term)
	if t.sound("term") && !named {
		errs = append(errs, fmt.Sprintf("%s: the name of the file does not match the term %q",
			path, term.Term))
	}
	if len(tables) == 0 && t.sound("entry") {
		errs = append(errs, path+": the log is empty")
	}
	for _, e := range errs {
		report("format", e)
	}
	term.damaged = len(errs) > 0
	// See 66ecccfb-2b96-4550-995e-0c100deff840:
	// e3c41f8e0a81e6b09038d27e8e9636365cd95ed84eaf7bc29b57980f42c06785.
	if !term.damaged && term.Log[len(term.Log)-1].TermState != term.TermState {
		report("log-replay", path+": the last log entry does not agree with the term")
	}
	if named {
		out.term = term
	} else {
		out.misnamed = term.Term
	}
	return out
}

// termState reads the keys that a term file and each of its log entries share.
func (t *table) termState() TermState {
	s := TermState{Term: t.str("term", true), Status: t.str("status", true),
		Description: t.str("description", true)}
	check := func(key string, err error) {
		if t.sound(key) && err != nil {
			t.fail("%v", err)
		}
	}
	check("term", CheckTermName(s.Term))
	check("description", CheckDescription(s.Description))
	if t.sound("status") && s.Status != TermActive && s.Status != TermRemoved {
		t.fail("unknown status %q", s.Status)
	}
	if _, ok := t.m["abbreviation"]; ok {
		s.Abbreviation = t.str("abbreviation", true)
		check("abbreviation", CheckAbbreviation(s.Abbreviation))
	} else {
		t.used["abbreviation"] = true
	}
	return s
}

func countHeadings(data []byte) int {
	n := 0
	for line := range strings.Lines(string(data)) {
		line, _, _ = strings.Cut(line, "#")
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "[["); ok {
			if name, ok := strings.CutSuffix(rest, "]]"); ok && strings.TrimSpace(name) == "entry" {
				n++
			}
		}
	}
	return n
}

// EncodeTerm writes the file of a term.
func EncodeTerm(t *Term) []byte {
	var w writer
	state := func(s TermState) {
		w.kv("term", s.Term)
		if s.Abbreviation != "" {
			w.kv("abbreviation", s.Abbreviation)
		}
		w.kv("status", s.Status)
		w.kv("description", s.Description)
	}
	state(t.TermState)
	for _, e := range t.Log {
		w.WriteString("\n[[entry]]\n")
		fmt.Fprintf(&w, "date = %s\n", e.Date.UTC().Format(DateFormat))
		w.kv("author", e.Author)
		if e.Agent != "" {
			w.kv("agent", e.Agent)
		}
		w.kv("message", e.Message)
		state(e.TermState)
	}
	return []byte(w.String())
}

// The file is the attachment of 3998516f-8ceb-4b0c-9d56-f7473c7f3a18, byte for
// byte.
//
//go:embed default-terms.json
var defaultTerms []byte

// DefaultTerms returns the terms a new repository starts with, without a log,
// see 3998516f-8ceb-4b0c-9d56-f7473c7f3a18:
// 7ecd889328179214340e97b3297c95c9836410b8b28f9092b473eb4b482aec18.
func DefaultTerms() ([]*Term, error) {
	var described map[string]string
	if err := json.Unmarshal(defaultTerms, &described); err != nil {
		return nil, fmt.Errorf("the default terms: %w", err)
	}
	var out []*Term
	for _, name := range slices.Sorted(maps.Keys(described)) {
		out = append(out, &Term{TermState: TermState{Term: name, Status: TermActive,
			Description: described[name]}})
	}
	return out, nil
}
