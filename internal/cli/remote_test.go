package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// product creates a partner repository next to s.
func (s *sandbox) product(name string, initArgs ...string) *sandbox {
	s.t.Helper()
	p := s.at(filepath.Join(filepath.Dir(s.dir), name))
	if err := os.Mkdir(p.dir, 0o777); err != nil {
		s.t.Fatal(err)
	}
	p.ok(append([]string{"init", "-m", name}, initArgs...)...)
	return p
}

func codes(r reply) (errs, notices []string) {
	for _, f := range r.Errors {
		errs = append(errs, f.Code)
	}
	for _, f := range r.Notices {
		notices = append(notices, f.Code)
	}
	return errs, notices
}

func TestRemote(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	// A partner of the other object format, and a partner of the partner.
	deep := s.product("deep")
	d, _ := deep.new("deep goal")
	router := s.product("router", "--object-format", "sha256")
	sha1 := s.product("sub")
	sha1.ok("remote", "add", "deep", deep.dir)
	x, _ := sha1.new("sub goal")
	sha1.ok("link", x, "depends-on", d, "-m", "m")
	g, gAnchor := router.new("router goal")

	s.ok("remote", "add", "router", "../router")
	s.ok("remote", "add", "sub", sha1.dir)
	a, _ := s.new("system goal")
	s.ok("link", a, "refines", g[:8], "-m", "m")
	s.ok("link", a, "depends-on", x, "-m", "m")
	s.ok("link", a, "replaces", d, "-m", "m") // of the partner of a partner
	s.ok("check")
	s.ok("check", "--history")
	show := s.ok("show", g)
	if !strings.Contains(show, "from partner router, read-only") ||
		!strings.Contains(show, "backlink: refines") {
		t.Errorf("show: %q", show)
	}
	s.fails("read-only", "modify", g, "--status", "active", "-m", "m")
	s.fails("links still need it", "remote", "remove", "router")
	s.ok("outdated", gAnchor)

	// A newer commit of the partner changes nothing until updated.
	router.ok("modify", g, "--text", "new goal", "-m", "m")
	if r := s.json(ExitOK, "check"); len(r.Notices) != 0 {
		t.Errorf("notices %+v", r.Notices)
	}
	s.ok("remote", "update", "router")
	// A link means the current state of its target, so there is nothing to tell.
	if _, n := codes(s.json(ExitOK, "check")); len(n) != 0 {
		t.Errorf("notices %v", n)
	}
	s.ok("check", "--history") // the old commit of the partner is still there

	// A clone fetches the partners.
	hub := filepath.Join(filepath.Dir(s.dir), "hub.git")
	s.git("init", "-q", "--bare", hub)
	// Relative addresses only mean something next to the original.
	s.ok("sync", hub)
	s.at(filepath.Dir(s.dir)).ok("clone", hub, "copy")
	c := s.at(filepath.Join(filepath.Dir(s.dir), "copy"))
	c.ok("check")
	c.ok("show", g)

	// Rewritten and unreachable partners.
	head := router.head()
	router.git("reset", "-q", "--hard", "HEAD~1")
	router.ok("modify", g, "--text", "rewritten", "-m", "m")
	if _, n := s.syncCodes(); !slices.Contains(n, "remote-rewritten") {
		t.Errorf("notices %v", n)
	}
	s.fails("was rewritten", "remote", "update", "router")
	// 6c424574-2fa8-413f-99dd-69c2ebdfe540:78989a239e42ddbf4b3f3a5342e7e7d69de527361eb019b9238c97039bd585bb
	for _, other := range []string{"HEAD", "main", "master", router.head() + "~1"} {
		s.fails("unknown commit", "remote", "update", "router", other)
	}
	s.fails("neither before nor after", "remote", "update", "router", router.head()[:12])
	if !strings.Contains(s.read("shall.toml"), head) {
		t.Error("the recorded commit moved")
	}
	s.ok("remote", "update", "router", "--accept-rewritten")
	s.ok("check")
	s.ok("check", "--history")
	os.Rename(sha1.dir, sha1.dir+".gone")
	if _, n := s.syncCodes(); !slices.Contains(n, "remote-unreachable") {
		t.Errorf("notices %v", n)
	}
	s.ok("check") // what was fetched is kept

	// Never fetched.
	os.RemoveAll(filepath.Join(c.dir, ".git/shall/partners"))
	errs, _ := codes(c.json(ExitFindings, "check"))
	if !slices.Equal(errs, []string{"remote-missing", "remote-missing", "remote-missing"}) &&
		!slices.Equal(errs, []string{"remote-missing", "remote-missing"}) {
		t.Errorf("errors %v", errs)
	}
}

func (s *sandbox) syncCodes() (errs, notices []string) {
	s.t.Helper()
	for _, f := range s.sync(ExitOK).Notices {
		notices = append(notices, f.Code)
	}
	return nil, notices
}

func TestRemoteDiverging(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	base := s.product("base")
	g, _ := base.new("goal")
	one := s.product("one")
	one.ok("remote", "add", "base", base.dir)
	base.ok("modify", g, "--text", "newer goal", "-m", "m")
	two := s.product("two")
	two.ok("remote", "add", "base", base.dir)
	s.ok("remote", "add", "one", one.dir)
	out := s.ok("remote", "add", "two", two.dir)
	_, notices := codes(s.json(ExitOK, "check"))
	if !slices.Equal(notices, []string{"diverging"}) {
		t.Errorf("notices %v\n%s", notices, out)
	}
}

// Both copies move the same partner, the later commit wins.
func TestSyncPartnerMoves(t *testing.T) {
	t.Parallel()
	var router *sandbox
	var g string
	tm := newTeam(t, func(a *sandbox) {
		router = a.product("router")
		g, _ = router.new("goal")
		a.ok("remote", "add", "router", router.dir)
	})
	a, b := tm.a, tm.b
	router.ok("modify", g, "--text", "two", "-m", "m")
	a.ok("remote", "update", "router")
	router.ok("modify", g, "--text", "three", "-m", "m")
	b.ok("remote", "update", "router")
	newest := router.head()
	b.ok("sync")
	a.ok("sync")
	if !strings.Contains(a.read("shall.toml"), newest) {
		t.Errorf("config %s", a.read("shall.toml"))
	}
	tm.clean(t)
}

func TestApply(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	b, _ := s.new("b")
	s.write("../one.txt", "one")
	s.write("../two.txt", "two")
	n := s.commits()
	s.stdin = "# comment\nmodify " + a + ` --text "line one
line \"two\"" --status active

link ` + b + " refines " + a + `
modify ` + b + ` --rationale 'first'
modify ` + b + ` --rationale 'second'
attach ` + a + ` ../one.txt --name f --description d
attach ` + a + ` ../two.txt --name f --description d
new --text "a new one"
`
	r := s.json(ExitOK, "plumbing", "apply", "-m", "all at once")
	if len(r.Changed) != 3 || s.commits() != n+1 {
		t.Fatalf("%+v", r)
	}
	for id, want := range map[string]int{a: 2, b: 2} {
		if log := s.json(ExitOK, "show", id, "--log").Requirement["log"].([]any); len(log) != want {
			t.Errorf("%s: %d entries", id[:4], len(log))
		}
	}
	if got := s.field(a, "text"); got != "line one\nline \"two\"" {
		t.Errorf("text %q", got)
	}
	s.ok("check")
	s.ok("check", "--history")

	for input, want := range map[string]string{
		"modify " + a + " --status retired\nfrob":                       "line 2",
		"modify " + a + " --status retired -m x":                        "takes no -m",
		"modify " + a + " --status retired\nmodify zzzz --status draft": "line 2",
		"new --text 'open":                         "not closed",
		"group add x":                              "is not new, modify",
		"modify " + a + " --rationale -":           "only be read once",
		"link " + b + " depends-on " + a + ":0000": "is an anchor",
	} {
		s.stdin = input
		s.fails(want, "plumbing", "apply", "-m", "m")
	}
	// An operation that is undone adds nothing.
	s.stdin = "modify " + a + " --rationale x\nmodify " + a + " --rationale ''"
	if r := s.json(ExitOK, "plumbing", "apply", "-m", "m"); r.Commit != nil {
		t.Errorf("%+v", r)
	}
}

func TestBranchAndMerge(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	first := strings.TrimSpace(s.git("branch", "--show-current"))
	s.ok("plumbing", "branch", "side")
	s.ok("modify", a, "--status", "active", "-m", "side")
	s.ok("plumbing", "branch", first)
	s.ok("modify", a, "--rationale", "main", "-m", "main")
	if out := s.ok("plumbing", "branch"); !strings.Contains(out, "  side\n") {
		t.Errorf("branches %q", out)
	}
	before := s.frozen()
	code, out, _ := s.terminalMerge("side")
	if code != ExitFindings || strings.Contains(out, "[m]ine") || s.frozen() != before ||
		!strings.Contains(out, "shall plumbing merge side --mine") {
		t.Fatalf("exit %d %q", code, out)
	}
	s.ok("plumbing", "merge", "side", "--theirs", a, "--rationale", "combined", "-m", "take side")
	if s.field(a, "status") != "active" || s.field(a, "rationale") != "combined" {
		t.Error("state")
	}
	s.ok("check")
	s.ok("check", "--history")
	if out := s.ok("plumbing", "merge", "side"); !strings.Contains(out, "up to date") {
		t.Errorf("%q", out)
	}
	s.fails("unknown branch", "plumbing", "merge", "nothing")
	s.fails("not an option", "plumbing", "push", "--mine", a)
	s.fails("there is no origin", "plumbing", "push")
	if code, out, _ := s.run("plumbing", "--help"); code != ExitOK ||
		!strings.Contains(out, "apply -m") {
		t.Errorf("help %d %q", code, out)
	}
}

func (s *sandbox) terminalMerge(branch string) (int, string, string) {
	s.t.Helper()
	var b strings.Builder
	code := Run(s.t.Context(), Env{Dir: s.dir, Stdin: strings.NewReader("m\nw\n"), Stdout: &b,
		Stderr: &b, Terminal: true, StdinTerminal: true,
		Getenv: func(string) string { return "" }}, []string{"plumbing", "merge", branch})
	return code, b.String(), ""
}

func TestPushAndFetch(t *testing.T) {
	t.Parallel()
	tm := newTeam(t)
	a, b := tm.a, tm.b
	a.new("a")
	a.ok("plumbing", "push")
	b.new("b")
	b.fails("the origin has news", "plumbing", "push")
	// 4b87835b-8e3b-4f4f-9199-5ec4dbcc5725:0493e2a34ca245e237bed3312fb25fdb0a74540967afbf36444ac453aa989174
	if out := b.ok("plumbing", "fetch"); strings.Contains(out, "not sent") {
		t.Errorf("fetch reminds: %q", out)
	}
	out := b.ok("check")
	if !strings.Contains(out, "1 change not sent, 1 change not merged") {
		t.Errorf("%q", out)
	}
	r := b.sync(ExitOK)
	if r.Received != 1 || r.SyncNeeded != nil {
		t.Errorf("%+v", r)
	}
	s := b.json(ExitOK, "check")
	if len(s.Errors) != 0 {
		t.Errorf("%+v", s.Errors)
	}
}

func TestClone(t *testing.T) {
	t.Parallel()
	tm := newTeam(t)
	parent := tm.a.at(filepath.Dir(tm.a.dir))
	parent.stdin = ""
	code, _, errOut := parent.run("clone", tm.hub)
	if code != ExitOK {
		t.Fatalf("%d %s", code, errOut)
	}
	if _, err := os.Stat(filepath.Join(parent.dir, "hub", "shall.toml")); err != nil {
		t.Error(err)
	}
	for _, args := range [][]string{
		{"clone", tm.hub, "b"}, {"clone", "--", "--upload-pack=x", "y"},
		{"clone", filepath.Join(parent.dir, "none"), "z"},
	} {
		if code, _, _ := parent.run(args...); code != ExitFailed {
			t.Errorf("%v: exit %d", args, code)
		}
	}
	plain := filepath.Join(parent.dir, "plain")
	tm.a.git("init", "-q", plain)
	tm.a.git("-C", plain, "commit", "-q", "--allow-empty", "-m", "m")
	code, _, errOut = parent.run("clone", plain, "w")
	if code != ExitFailed || !strings.Contains(errOut, "not a Shall repository") {
		t.Fatalf("%d %s", code, errOut)
	}
	if _, err := os.Stat(filepath.Join(parent.dir, "w")); err == nil {
		t.Error("the directory was left behind")
	}
}
