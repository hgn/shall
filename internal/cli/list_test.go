package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hgn/shall/internal/canon"
	"github.com/hgn/shall/internal/repo"
)

func listedIDs(t *testing.T, s *sandbox, args ...string) (ids []string, ended int) {
	t.Helper()
	var r struct {
		Requirements []struct{ ID string }
		Ended        int
	}
	out := s.ok(append([]string{"list", "--json"}, args...)...)
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	for _, req := range r.Requirements {
		ids = append(ids, req.ID)
	}
	return ids, r.Ended
}

func TestList(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	s.ok("group", "add", "gui:left")
	s.ok("group", "add", "gui-x")
	s.ok("label", "add", "hlr")
	none, _ := s.new("no group")
	x, _ := s.new("x", "--group", "gui-x")
	left, _ := s.new("left", "--group", "gui:left", "--labels", "hlr")
	gui1, _ := s.new("gui one", "--group", "gui")
	gui2, _ := s.new("gui two\nsecond line", "--group", "gui")
	gone, _ := s.new("gone", "--group", "gui", "--status", "retired")
	no, _ := s.new("no", "--status", "rejected")
	gui := []string{gui1, gui2}
	slices.Sort(gui)

	ids, ended := listedIDs(t, s)
	if want := append(slices.Clone(gui), left, x, none); !slices.Equal(ids, want) || ended != 2 {
		t.Errorf("order %v, want %v, ended %d", ids, want, ended)
	}
	if ids, ended := listedIDs(t, s, "--all"); len(ids) != 7 || ended != 0 ||
		ids[5] != min(none, no) || !slices.Contains(ids, gone) {
		t.Errorf("--all: %v %d", ids, ended)
	}
	if ids, ended := listedIDs(t, s, "--group", "gui"); len(ids) != 3 || ended != 1 {
		t.Errorf("--group: %v %d", ids, ended)
	}

	lines := strings.Split(strings.TrimSuffix(s.ok("list"), "\n"), "\n")
	if len(lines) != 7 || lines[6] != "5 requirements" {
		t.Fatalf("%q", lines)
	}
	if f := strings.Fields(lines[0]); !slices.Equal(f,
		[]string{"ID", "STATUS", "GROUP", "LABELS", "MODIFIED", "TEXT"}) {
		t.Errorf("heading %q", lines[0])
	}
	row := regexp.MustCompile(`^` + left[:8] + `:[0-9a-f]{4}  draft   gui:left  hlr     ` +
		`\d{4}-\d\d-\d\d \d\d:\d\dZ  left$`)
	if !row.MatchString(lines[3]) {
		t.Errorf("row %q", lines[3])
	}
	if out := s.ok("list"); !strings.Contains(out, "gui two second line") ||
		strings.Contains(out, "ended") || strings.Contains(out, "retired") {
		t.Errorf("%s", out)
	}
	s.fails("not an option", "show", none, "--all")
	s.fails("unknown option", "list", "--ended")
}

func TestTable(t *testing.T) {
	t.Parallel()
	rows := [][]string{
		{"A", "TEXT"},
		{"Größe", "Die Anzeige läuft über den ganzen Bildschirm und noch viel weiter hinaus."},
		{"温度", "温度は常に表示されなければならない。温度は常に表示されなければならない。"},
		{"e\u0301te\u0301", oneLine("bell\a tab\t\tnew\r\nline\u2028end \x1b[31mred\u202e")},
	}
	lines := strings.Split(strings.TrimSuffix(table(rows, 40,
		func(s string) string { return s }), "\n"), "\n")
	for i, line := range lines {
		if textWidth(line) > 40 {
			t.Errorf("%d columns: %q", textWidth(line), line)
		}
		// The second column starts at the same place in every line.
		rest := strings.TrimPrefix(line, rows[i][0])
		start := textWidth(rows[i][0]) + len(rest) - len(strings.TrimLeft(rest, " "))
		if start != 7 {
			t.Errorf("column %d: %q", start, line)
		}
	}
	if !strings.HasSuffix(lines[1], "...") || !strings.HasSuffix(lines[2], "...") {
		t.Errorf("not marked: %q", lines)
	}
	if want := "bell tab new line end [31mred"; !strings.HasSuffix(lines[3], want) {
		t.Errorf("%q", lines[3])
	}
}

func TestListWidth(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	s.new(strings.Repeat("long text ", 30))
	for terminal, want := range map[int]int{0: 100, 70: 70, 150: 150, 20: 0} {
		var out strings.Builder
		code := Run(context.Background(), Env{Dir: s.dir, Stdout: &out, Stderr: &out,
			Getenv: func(string) string { return "" }, Width: terminal}, []string{"list"})
		row := strings.Split(out.String(), "\n")[1]
		if code != ExitOK || !strings.HasSuffix(row, "...") {
			t.Fatalf("%d: %s", code, out.String())
		}
		// A narrow terminal still gets some text.
		if want > 0 && (textWidth(row) > want || textWidth(row) < want-1) {
			t.Errorf("terminal %d: %d columns", terminal, textWidth(row))
		}
		// Ten characters of the text, even in a row that gets too long.
		if terminal == 20 && !strings.HasSuffix(row, "  long text...") {
			t.Errorf("%q", row)
		}
	}
}

// twin copies a requirement under an ID that starts like its own.
func (s *sandbox) twin(id string, same int) string {
	s.t.Helper()
	other := []byte(id)
	for i := same; i < len(other); i++ {
		if other[i] != '-' && i != 14 && i != 19 {
			other[i] = "0123456789abcdef"[(strings.IndexByte("0123456789abcdef", other[i])+1)%16]
			break
		}
	}
	twin := string(other)
	if err := os.CopyFS(s.dir+"/requirements/"+twin,
		os.DirFS(s.dir+"/requirements/"+id)); err != nil {
		s.t.Fatal(err)
	}
	path := repo.RequirementPath(twin)
	s.write(path, strings.Replace(s.read(path), id, twin, 1))
	snap, err := repo.ReadDir(s.dir, repo.Files)
	if err != nil {
		s.t.Fatal(err)
	}
	r, _, _, err := repo.Load(snap, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	s.write(repo.IndexFile, string(repo.EncodeIndex(r.Heads())))
	s.git("add", "-A")
	s.git("commit", "-qm", "twin")
	s.ok("check")
	return twin
}

// collision returns two texts whose versions start with the same four digits.
func collision(t *testing.T) (string, string) {
	t.Helper()
	seen := map[string]string{}
	for i := 0; ; i++ {
		text := fmt.Sprintf("text %d", i)
		hash, err := canon.Hash(map[string]any{"text": text})
		if err != nil {
			t.Fatal(err)
		}
		if other, ok := seen[hash[:4]]; ok {
			return other, text
		}
		seen[hash[:4]] = text
	}
}

func TestShortForms(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	b, _ := s.new("b")
	anchors := func(out string) (ids, versions []int) {
		for _, m := range regexp.MustCompile(`(?m)^([0-9a-f-]+):([0-9a-f]+) `).
			FindAllStringSubmatch(out, -1) {
			ids, versions = append(ids, len(m[1])), append(versions, len(m[2]))
		}
		return ids, versions
	}
	if ids, versions := anchors(s.ok("list")); !slices.Equal(ids, []int{8, 8}) ||
		!slices.Equal(versions, []int{4, 4}) {
		t.Errorf("%v %v", ids, versions)
	}

	// The ninth character is a hyphen, a prefix goes past it. All IDs of one
	// output are equally long.
	twin := s.twin(a, 8)
	out := s.ok("list")
	if ids, _ := anchors(out); !slices.Equal(ids, []int{10, 10, 10}) {
		t.Errorf("%v\n%s", ids, out)
	}
	for _, id := range []string{a, b, twin} {
		if !strings.Contains(out, id[:10]+":") {
			t.Errorf("%s lacks %s", out, id[:10])
		}
	}
	// Only what the output names counts.
	if out := s.ok("show", b); !strings.HasPrefix(out, b[:8]+":") {
		t.Errorf("%s", out)
	}
	if out := s.ok("show", a); !strings.HasPrefix(out, a[:10]+":") {
		t.Errorf("%s", out)
	}
	s.fails("ambiguous", "show", a[:8])
	s.ok("show", a[:10])

	first, second := collision(t)
	c, _ := s.new(first)
	s.ok("modify", c, "--text", second, "-m", "m")
	out = s.ok("show", c, "--log")
	line, _, _ := strings.Cut(out, " ")
	if _, version, _ := strings.Cut(line, ":"); len(version) < 5 {
		t.Errorf("version not extended: %s", out)
	}
	// The other hashes of this output grow with it.
	if !regexp.MustCompile(`(?m)^  [0-9a-f]{5,}  [0-9a-f]{5,}  `).MatchString(out) {
		t.Errorf("not uniform: %s", out)
	}
}

func TestUTC(t *testing.T) {
	s := initialized(t)
	t.Setenv("GIT_AUTHOR_DATE", "2026-01-01T03:30:45+14:00")
	s.new("a")
	shall := func(args ...string) string {
		cmd := exec.Command(os.Args[0], args...)
		cmd.Dir = s.dir
		cmd.Env = append(os.Environ(), "SHALL_TEST_MAIN=1", "TZ=Pacific/Kiritimati")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%v: %v %s", args, err, out)
		}
		return string(out)
	}
	const long, short = "2025-12-31T13:30:45Z", "2025-12-31 13:30Z"
	for _, args := range [][]string{{"list"}, {"list", "--json"}} {
		want := short
		if len(args) > 1 {
			want = long
		}
		if out := shall(args...); !strings.Contains(out, want) {
			t.Errorf("%v: %s", args, out)
		}
	}
	ids, _ := listedIDs(t, s)
	for _, args := range [][]string{{"show", ids[0], "--log"}, {"show", ids[0], "--log", "--json"}} {
		want := short
		if len(args) > 3 {
			want = long
		}
		if out := shall(args...); strings.Count(out, want) < 2 || strings.Contains(out, "+14") {
			t.Errorf("%v: %s", args, out)
		}
	}
}

func TestFilter(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	s.ok("group", "add", "gui:left")
	s.ok("label", "add", "hlr")
	old, _ := s.new("older than the fields")
	s.ok("field", "add", "x-team", "--type", "string", "--default", "")
	s.ok("field", "add", "x-rank", "--type", "integer", "--default", "0")
	s.ok("field", "add", "x-safety", "--type", "boolean", "--default", "false", "--content")
	a, _ := s.new("The alarm sounds.", "--x-team", "net", "--x-rank", "3", "--x-safety", "true",
		"--group", "gui:left", "--labels", "hlr", "--status", "active")
	b, _ := s.new("retired one", "--status", "retired", "--x-team", "net")
	s.ok("link", a, "refines", old, "-m", "m")

	for expression, want := range map[string][]string{
		`true`:                             {a, old},
		`req.status == "active"`:           {a},
		`req["x-team"] == "net"`:           {a},
		"req.`x-team` == \"net\"":          {a},
		`req["x-rank"] + 1 > 3`:            {a},
		`req.content["x-safety"] == false`: {old},
		`"hlr" in req.labels && req.group == ["gui", "left"]`: {a},
		`req.content.text.matches("(?i)ALARM")`:               {a},
		`has(req.content.formal)`:                             {a, old},
		`req.modified.startsWith("2")`:                        {a, old},
		fmt.Sprintf(`req.id.startsWith(%q)`, old[:8]):         {old},
		`req.status == "retired"`:                             {},
	} {
		ids, _ := listedIDs(t, s, "--filter", expression)
		slices.Sort(ids)
		slices.Sort(want)
		if !slices.Equal(ids, want) {
			t.Errorf("%s: %v, want %v", expression, ids, want)
		}
	}
	if ids, ended := listedIDs(t, s, "--filter", `req["x-team"] == "net"`); len(ids) != 1 ||
		ended != 1 {
		t.Errorf("ended %v %d", ids, ended)
	}
	if ids, _ := listedIDs(t, s, "--all", "--filter", `req.status == "retired"`); !slices.Equal(
		ids, []string{b}) {
		t.Errorf("--all %v", ids)
	}

	huge := "[0,1,2,3,4,5,6,7,8,9]"
	nested := "true"
	for i := range 7 {
		nested = fmt.Sprintf("%s.all(v%d, %s)", huge, i, nested)
	}
	for expression, want := range map[string]string{
		``:                                 "invalid --filter",
		`req.status ==`:                    "Syntax error",
		`other == 1`:                       "undeclared reference",
		`1 + 1`:                            "yields int, not a boolean",
		`"a" + 1 == 2`:                     "no matching overload",
		`req.status`:                       "yields string",
		`req.status > 1`:                   "no such overload",
		`req.x-team == "net"`:              `is written req["x-name"]`,
		`req.nothing == 1`:                 "no such key",
		`req.omitted.size() == 0`:          "no such key",
		nested:                             "cost limit",
		strings.Repeat(" ", 5000) + `true`: "size",
	} {
		s.fails(want, "list", "--filter", expression)
	}
}

// Finding messages and the conflict dialog are output too: with two IDs that
// share nine characters, all short forms they print are longer.
func TestShortFormsInMessagesAndDialog(t *testing.T) {
	t.Parallel()
	var a, twin, c string
	tm := newTeam(t, func(s *sandbox) {
		a, _ = s.new("a")
		twin = s.twin(a, 8)
		c, _ = s.new("c")
		s.ok("link", c, "refines", a, "-m", "m")
		s.ok("link", twin, "refines", c, "-m", "m")
	})
	s := tm.a
	s.ok("modify", c, "--text", "c2", "-m", "m")
	// The notice about c names a, which needs 10 characters.
	r := s.json(ExitOK, "modify", a, "--text", "a2", "-m", "m")
	if len(r.Notices) == 0 || !strings.Contains(r.Notices[0].Message, "refines "+a[:10]) {
		t.Errorf("%+v", r.Notices)
	}
	s.ok("modify", a, "--status", "retired", "-m", "m")
	r = s.json(ExitOK, "check")
	if len(r.Notices) == 0 {
		t.Error("no notices")
	}
	for _, n := range r.Notices {
		if !regexp.MustCompile(`^refines [0-9a-f-]{10}, which is retired$`).
			MatchString(n.Message) || strings.ContainsRune(n.Message, 0) {
			t.Errorf("%q", n.Message)
		}
	}
	if out := s.ok("check"); strings.Contains(out, c[:8]+" ") || strings.ContainsRune(out, 0) {
		t.Errorf("%q", out)
	}

	s.ok("sync")
	tm.b.ok("sync")
	for _, sb := range []*sandbox{s, tm.b} {
		sb.ok("modify", twin, "--rationale", sb.dir, "-m", "m")
		sb.ok("modify", c, "--rationale", sb.dir, "-m", "m")
	}
	s.ok("sync")
	code, out := tm.b.terminal(&typist{answers: []string{"q"}})
	if code != ExitFindings || !strings.Contains(out, ": "+min(twin, c)[:10]+"\n") ||
		strings.ContainsRune(out, 0) {
		t.Errorf("%d %q", code, out)
	}
	_, out, _ = tm.b.run("sync")
	for _, id := range []string{twin, c} {
		if !strings.Contains(out, "conflict: "+id[:10]+"\n") {
			t.Errorf("%q lacks %s", out, id[:10])
		}
	}
}
