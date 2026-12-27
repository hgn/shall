package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/hgn/shall/internal/repo"
)

// page runs shall graph and returns the page and the data embedded in it.
func (s *sandbox) page(args ...string) (string, graphData) {
	s.t.Helper()
	out := s.ok(append([]string{"graph"}, args...)...)
	_, rest, ok := strings.Cut(out, `<script id="data" type="application/json">`)
	encoded, _, closed := strings.Cut(rest, "</script>")
	if !ok || !closed {
		s.t.Fatalf("no data in the page: %.200q", out)
	}
	var data graphData
	if err := json.Unmarshal([]byte(encoded), &data); err != nil {
		s.t.Fatal(err)
	}
	return out, data
}

func (d graphData) find(id string) (graphRequirement, bool) {
	i := slices.IndexFunc(d.Requirements, func(r graphRequirement) bool { return r.ID == id })
	if i < 0 {
		return graphRequirement{}, false
	}
	return d.Requirements[i], true
}

func (d graphData) ids() (shown, outside []string) {
	for _, r := range d.Requirements {
		shown = append(shown, r.ID)
	}
	for _, o := range d.Outside {
		outside = append(outside, o.ID)
	}
	slices.Sort(shown)
	return shown, outside
}

// See kqzpjxkwtjhxxwjm:a779c1fdacb168354ec7c5f868de91a065aa5140ab4df74231dd402ca9821707
// and tgrpgyjvwmvhnxvs:cde4719b448940b4812dae66abd7d20efef14e0f20323ad90437c1f5173b90b7.
func TestGraphSelection(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	s.ok("group", "add", "gui:left")
	s.ok("label", "add", "hlr")
	goal, _ := s.new("goal", "--labels", "hlr")
	mid, _ := s.new("mid", "--group", "gui:left")
	low, _ := s.new("low", "--group", "gui")
	gone, _ := s.new("gone", "--status", "retired")
	alone, _ := s.new("unrelated secret")
	s.ok("link", mid, "refines", goal, "-m", "m")
	s.ok("link", low, "depends-on", mid, "-m", "m")
	s.ok("link", gone, "refines", low, "-m", "m")

	for name, c := range map[string]struct {
		args           []string
		shown, outside []string
	}{
		"all but ended": {nil, sorted(goal, mid, low, alone), []string{gone}},
		"--all":         {[]string{"--all"}, sorted(goal, mid, low, gone, alone), nil},
		"--group":       {[]string{"--group", "gui"}, sorted(mid, low), sorted(goal, gone)},
		"--labels":      {[]string{"--labels", "hlr"}, []string{goal}, []string{mid}},
		// Everything that the selected one builds on is there for its chain.
		"--filter": {[]string{"--filter", `req.content.text == "low"`}, []string{low},
			sorted(goal, mid, gone)},
	} {
		t.Run(name, func(t *testing.T) {
			page, data := s.page(c.args...)
			shown, outside := data.ids()
			if !slices.Equal(shown, c.shown) || !slices.Equal(outside, c.outside) {
				t.Errorf("shown %v want %v, outside %v want %v", shown, c.shown, outside, c.outside)
			}
			// What is neither selected nor linked does not get into the page.
			if !slices.Contains(c.shown, alone) && strings.Contains(page, "secret") {
				t.Error("an unrelated requirement is in the page")
			}
		})
	}
	s.fails("not declared", "graph", "--group", "none")
	s.fails("not declared", "graph", "--labels", "none")
	s.fails("invalid --filter", "graph", "--filter", "(")
	s.fails("usage: shall graph", "graph", goal)
	s.fails("not an option", "graph", "--full")

	s.snapshot("v1")
	s.new("later")
	if _, data := s.page("--snapshot", "v1"); len(data.Requirements) != 4 {
		t.Errorf("snapshot: %+v", data.Requirements)
	}
}

// See pynthvrmqjvmrwvw:8ee6a740fdf6e337d9df63a7d95644dac7b2d2da36ed017e493804ae634e38d4.
func TestGraphWritesNoJSON(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	r := s.json(ExitFailed, "graph")
	if r.Error == nil || r.Error.Errors != nil {
		t.Errorf("%+v", r)
	}
	if out := s.ok("--help"); !strings.Contains(out, "  graph [") {
		t.Errorf("help %q", out)
	}
}

// See rhpqwxqnsvszpjpt:94ac12020bdbdb61748dac622df2347d15894aa80299f4c3b9850b551ca2c713.
func TestGraphCount(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	s.ok("group", "add", "g")
	s.ok("label", "add", "x")
	goal, _ := s.new("goal", "--labels", "x")
	mid, _ := s.new("mid")
	low, _ := s.new("low", "--labels", "x")
	dep, _ := s.new("dep", "--labels", "x")
	successor, _ := s.new("successor", "--labels", "x")
	s.ok("link", mid, "refines", goal, "-m", "m")
	s.ok("link", low, "refines", mid, "-m", "m")
	s.ok("link", dep, "depends-on", goal, "-m", "m")
	s.ok("link", successor, "replaces", goal, "-m", "m")

	count := func(id string, args ...string) int {
		_, data := s.page(args...)
		r, ok := data.find(id)
		if !ok {
			t.Fatalf("%s is not shown", id)
		}
		return r.Count
	}
	if got := count(goal); got != 3 {
		t.Errorf("goal: %d", got)
	}
	// Only shown ones count, also if the way to them leads through a hidden one.
	if got := count(goal, "--labels", "x"); got != 2 {
		t.Errorf("goal among the labelled: %d", got)
	}
	_, data := s.page()
	if r, _ := data.find(successor); !slices.Equal(r.Links,
		[]linkView{{Type: "replaces", Target: goal}}) {
		t.Errorf("links %+v", r.Links)
	}
}

// See rhmgwpqphxqrtqyg:a086a60ec21f9e5b1f7733029ac8b4fbe01efb2a6629ffaf897b789b69f74be9
// and wqjqwrrgjqszwqqq:92da209144e2ef6ef31443e9e60f1a3a7ef2e1996f17a091473735a2edc18b12.
func TestGraphHasAllFields(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	s.ok("group", "add", "gui:left")
	s.ok("label", "add", "hlr")
	s.ok("field", "add", "x-team", "--type", "string", "--default", "none")
	s.ok("field", "add", "x-safety", "--type", "boolean", "--default", "false", "--content")
	id, anchor := s.new("text", "--group", "gui:left", "--labels", "hlr", "--rationale", "why",
		"--formal", "G p", "--formal-language", "ltl", "--x-safety", "true")
	s.write("../view.txt", "picture")
	s.ok("attach", id, "../view.txt", "--description", "seen", "-m", "m")
	s.ok("attach", id, "../view.txt", "--name", "bound", "--content", "--description", "d",
		"-m", "m")

	_, data := s.page()
	got, _ := data.find(id)
	_, version, _ := strings.Cut(anchor, ":")
	if got.Version == version || got.Status != "draft" || got.Group != "gui:left" ||
		!slices.Equal(got.Labels, []string{"hlr"}) || got.Text != "text" || got.Rationale != "why" ||
		got.Formal != "G p" || got.FormalLanguage != "ltl" || got.Modified == "" {
		t.Errorf("%+v", got)
	}
	if want := []graphField{{"x-safety", true}, {"x-team", "none"}}; !slices.Equal(got.Fields, want) {
		t.Errorf("fields %+v", got.Fields)
	}
	if want := []graphAttachment{{"bound", "text/plain", "d", true},
		{"view", "text/plain", "seen", false}}; !slices.Equal(got.Attachments, want) {
		t.Errorf("attachments %+v", got.Attachments)
	}
}

// See pwpzjwygxghxwykq:69ec05c9a27fcac43f80042c600ca6c6d2dd7bf197918faaa22d5d24370c4eb1
// and tyxstpsmpjwktznm:b82e951aa5b19701eb32b5eec6ec34ddec6dd83ee327979981fd196e7cfe3be9.
func TestGraphEscapesAndStandsAlone(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	const text = `</script><script>alert(1)</script><!-- <img src=x onerror=alert(2)> "&' @SCRIPT@`
	id, _ := s.new(text, "--rationale", "<!--<script>")
	page, data := s.page()
	if got, _ := data.find(id); got.Text != text {
		t.Errorf("text %q", got.Text)
	}
	if strings.Contains(page, "alert(1)</script>") || strings.Contains(page, "<img") ||
		strings.Contains(page, "<!--") {
		t.Error("a text ends up as markup")
	}
	// The data and the script are the only scripts.
	if n := strings.Count(page, "</script>"); n != 2 {
		t.Errorf("%d script ends", n)
	}
	for _, want := range []string{`Content-Security-Policy`, `default-src 'none'`,
		`script-src 'sha256-`} {
		if !strings.Contains(page, want) {
			t.Errorf("no %s", want)
		}
	}
	for _, other := range []string{"http://", "https://", "src=\"", "@import", "url("} {
		if strings.Contains(pageHTML+pageCSS+pageJS, other) {
			t.Errorf("the page refers to %q", other)
		}
	}
	if strings.Contains(pageJS, "</script") || strings.Contains(pageCSS, "</style") {
		t.Error("an embedded file ends its element")
	}
}

// The same state gives the same bytes, in every directory.
func TestGraphIsDeterministic(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	b, _ := s.new("b")
	s.ok("link", b, "refines", a, "-m", "m")
	first, _ := s.page()
	again, _ := s.page()
	if first != again {
		t.Error("two runs differ")
	}
	copied := s.at(t.TempDir())
	s.git("clone", "-q", s.dir, copied.dir)
	if other, _ := copied.page(); !bytes.Equal([]byte(first), []byte(other)) {
		t.Error("a copy gives another page")
	}
	if strings.Contains(first, s.dir) {
		t.Error("the path is in the page")
	}
}

// See wqjqwrrgjqszwqqq:92da209144e2ef6ef31443e9e60f1a3a7ef2e1996f17a091473735a2edc18b12.
func TestGraphEmptyPartnerAndDamaged(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	if _, data := s.page(); len(data.Requirements) != 0 || data.Requirements == nil {
		t.Errorf("empty: %+v", data)
	}

	base := s.product("base")
	theirs, _ := base.new("from the partner")
	s.ok("remote", "add", "base", base.dir)
	mine, _ := s.new("mine")
	s.ok("link", mine, "refines", theirs, "-m", "m")
	_, data := s.page()
	if len(data.Outside) != 1 || data.Outside[0].Partner != "base" ||
		data.Outside[0].Text != "from the partner" {
		t.Errorf("partner: %+v", data.Outside)
	}

	// Errors are reported as by list, and the page is still written.
	bad, _ := s.new("bad")
	if err := os.WriteFile(s.dir+"/"+repo.RequirementPath(bad), []byte("junk"), 0o666); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := s.run("graph")
	if code != ExitOK || !strings.Contains(out, "<!DOCTYPE html>") ||
		!strings.Contains(errOut, "error: ") || !strings.Contains(errOut, bad[:8]) {
		t.Errorf("%d %q", code, errOut)
	}
}
