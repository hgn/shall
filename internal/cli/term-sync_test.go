package cli

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

type termConflicts struct {
	Commit    *string
	Conflicts []struct{ ID string }
	Terms     []struct {
		Mine, Theirs struct{ Term, Abbreviation, Status, Description string }
	} `json:"term-conflicts"`
}

func (s *sandbox) conflicts(args ...string) termConflicts {
	s.t.Helper()
	code, out, errOut := s.run(append(args, "--json")...)
	if code != ExitFindings {
		s.t.Fatalf("shall %q: exit %d, want 1\n%s%s", args, code, out, errOut)
	}
	var r termConflicts
	decodeJSON(s.t, out, &r)
	return r
}

// refuses expects a failure that changes nothing here or at the hub.
func (tm *team) refuses(s *sandbox, want string, args ...string) {
	s.t.Helper()
	before, hub := s.frozen(), s.git("ls-remote", tm.hub)
	code, out, errOut := s.run(args...)
	if code != ExitFailed || !strings.Contains(out+errOut, want) {
		s.t.Errorf("shall %q: exit %d, want 2 and %q\n%s%s", args, code, want, out, errOut)
	}
	if s.frozen() != before || s.git("ls-remote", tm.hub) != hub {
		s.t.Errorf("shall %q changed something", args)
	}
}

// diverged returns two copies that differ on the terms "Unit" and "a, b".
func diverged(t *testing.T) *team {
	t.Helper()
	tm := newTeam(t, func(s *sandbox) {
		s.addTerm("Unit", "base")
		s.addTerm("a, b", "base")
	})
	for side, s := range map[string]*sandbox{"mine": tm.a, "theirs": tm.b} {
		s.ok("term", "modify", "Unit", "--description", side, "-m", side)
		s.ok("term", "modify", "a, b", "--abbreviation", side, "-m", side)
	}
	tm.b.ok("sync")
	return tm
}

func (s *sandbox) logMessages(name string) []string {
	s.t.Helper()
	var out []string
	for _, e := range s.terms("show", name, "--log").Terms[0].Log {
		out = append(out, e.Message)
	}
	return out
}

// Anchors: aa173218-0360-480c-9cdf-af7e5fa4ffb6:
// d1f781534ddecd21dca9eaf5175887b40ad8e53c41a2bc1362df5a92abed2a21
// 6fc103c9-db48-4e55-b82d-9320b6b71a06:
// 5d2ce2f6d8a1461df7a0ba7a88c525e15b21067fe74d7fc38445992480d3577c
func TestTermMerge(t *testing.T) {
	t.Parallel()
	tm := newTeam(t, func(s *sandbox) { s.addTerm("Unit", "base") })
	a, b := tm.a, tm.b
	a.addTerm("Alpha", "a")
	a.addTerm("Both", "same", "--abbreviation", "B")
	a.ok("term", "modify", "Unit", "--description", "new", "-m", "mine")
	b.addTerm("Beta", "b")
	b.addTerm("Both", "same", "--abbreviation", "B")
	b.ok("term", "modify", "Unit", "--description", "new", "-m", "theirs")
	b.ok("sync")
	a.ok("sync")
	b.ok("sync")
	want := "Alpha,Beta,Both," + defaultNames + ",Unit"
	for _, s := range []*sandbox{a, b} {
		if got := s.terms().names(); got != want {
			t.Errorf("terms %q", got)
		}
		// Mine first, as seen by the copy that merged.
		if got := s.logMessages("Unit"); !slices.Equal(got, []string{"add", "mine", "theirs"}) {
			t.Errorf("log %q", got)
		}
		s.history(ExitOK)
	}
	tm.clean(t)
}

// Anchors: ae0710d7-54f1-4922-abc8-860dad16f59e:
// 4454b580db056245807ad23281ac4fdc057cccce7d3555ab4a8f46ea85a81e72
// 713a7e47-436b-4344-8ac5-d9ac7d4b40ee:
// c206f92bab3222568076ca7cb0c6d5639a99d78b0a60b6f125ef0e87ee2ceb51
// 621e1835-c44b-409b-905d-9e82f51d03e5:
// 4a9174f59176677589c77399a813c8eef3aa565fe99f407a355dcfb924d54d2d
// 5487a23d-1a4b-4c9c-b41c-2ecdf33f9109:
// ffe566ee1ac20ad892c779fd77fe325d1ee10c99070ad0529266447583bea98a
// 17378f68-4163-4d34-87eb-7364e0800652:
// 9911f62d3137b79c0b793cc54394285f7a5a6d1c4d5b859ddefd794b87e58603
// be774662-f640-426d-86be-fc215e470aa7:
// 5e4cf6a7068c42e51733041e8438d37c042e48602b22ca884506e8be5ea7a868
// 40147a08-e64c-417c-9a6c-ca382d11abce:
// b26f2ea3b5a2e087b42c9b82784e1bb02ba441c5b884a9dfa27d9f01b9bdd70c
func TestTermConflicts(t *testing.T) {
	t.Parallel()
	t.Run("decide", func(t *testing.T) {
		t.Parallel()
		tm := diverged(t)
		a := tm.a
		head := a.git("rev-parse", "HEAD")
		r := a.conflicts("sync")
		if r.Commit != nil || len(r.Conflicts) != 0 || len(r.Terms) != 2 ||
			r.Terms[1].Mine.Description != "mine" || r.Terms[1].Theirs.Description != "theirs" {
			t.Fatalf("conflicts %+v", r)
		}
		if a.git("rev-parse", "HEAD") != head {
			t.Error("moved")
		}
		code, out, _ := a.run("sync")
		if code != ExitFindings || !strings.Contains(out, "--mine-term 'a, b' --mine-term Unit") {
			t.Errorf("%d %s", code, out)
		}
		tm.refuses(a, "-m <message>", "sync", "--mine-term", "unit")
		tm.refuses(a, "named twice", "sync", "--mine-term", "unit", "--theirs-term", "UNIT",
			"-m", "m")
		tm.refuses(a, "no conflict", "sync", "--mine-term", "mine", "-m", "m")
		tm.refuses(a, "no conflict", "sync", "--mine-term", "MUST", "-m", "m")
		tm.refuses(a, "exactly one", "sync", "--mine-term", "unit", "--description", "d",
			"-m", "m")
		if r := a.conflicts("sync", "--mine-term", "unit", "-m", "m"); len(r.Terms) != 2 {
			t.Errorf("one decision: %+v", r)
		}
		a.ok("sync", "--mine-term", "unit", "--theirs-term", "a, b", "-m", "decided")
		if got := a.terms("show", "Unit").Terms[0].Description; got != "mine" {
			t.Errorf("Unit %q", got)
		}
		if got := a.terms("show", "a, b").Terms[0].Abbreviation; got != "theirs" {
			t.Errorf("a, b %q", got)
		}
		want := []string{"add", "mine", "theirs", "decided"}
		if got := a.logMessages("Unit"); !slices.Equal(got, want) {
			t.Errorf("log %q", got)
		}
		tm.b.ok("sync")
		tm.b.history(ExitOK)
		tm.clean(t)
	})
	t.Run("with a description", func(t *testing.T) {
		t.Parallel()
		tm := newTeam(t, func(s *sandbox) { s.addTerm("Unit", "base") })
		tm.a.ok("term", "modify", "Unit", "--abbreviation", "U", "-m", "mine")
		tm.b.ok("term", "remove", "Unit", "-m", "theirs")
		tm.b.ok("sync")
		tm.refuses(tm.a, "exactly one term", "sync", "--description", "d", "-m", "m")
		tm.refuses(tm.a, "at most 512", "sync", "--mine-term", "unit", "--description",
			strings.Repeat("a", 513), "-m", "m")
		tm.a.conflicts("sync")
		tm.a.ok("sync", "--theirs-term", "unit", "--description", "both", "--abbreviation", "UN",
			"-m", "decided")
		got := tm.a.terms("show", "unit").Terms[0]
		if got.Status != "removed" || got.Description != "both" || got.Abbreviation != "UN" {
			t.Errorf("%+v", got)
		}
	})
	t.Run("with requirements", func(t *testing.T) {
		t.Parallel()
		var id string
		tm := newTeam(t, func(s *sandbox) {
			s.addTerm("Unit", "base")
			id, _ = s.new("base")
		})
		for side, s := range map[string]*sandbox{"mine": tm.a, "theirs": tm.b} {
			s.ok("term", "modify", "Unit", "--description", side, "-m", side)
			s.ok("modify", id, "--text", side, "-m", side)
		}
		tm.b.ok("sync")
		if r := tm.a.conflicts("sync"); len(r.Conflicts) != 1 || len(r.Terms) != 1 {
			t.Fatalf("%+v", r)
		}
		tm.refuses(tm.a, "exactly one", "sync", "--mine-term", "Unit", "--description", "d",
			"--mine", id, "-m", "m")
		tm.a.conflicts("sync", "--mine", id, "-m", "m")
		tm.a.ok("sync", "--mine", id, "--theirs-term", "Unit", "-m", "m")
		tm.clean(t)
	})
}

// A merge in which both sides give one abbreviation to different terms is not
// possible.
//
// Anchor: 53ff3d44-fec5-44fe-aa4b-7793d7a16734:
// 81f20fb66b8991d2e19442078eab891cfd234961555786f6db6db3d7c4437d6f
func TestTermMergeDuplicate(t *testing.T) {
	t.Parallel()
	tm := newTeam(t)
	tm.a.addTerm("Left hand side", "l", "--abbreviation", "LHS")
	tm.b.addTerm("Linkes Hauptsystem", "h", "--abbreviation", "lhs")
	tm.b.ok("sync")
	tm.refuses(tm.a, "term-duplicate", "sync")
	tm.refuses(tm.a, "term-duplicate", "sync", "--json")
	tm.a.ok("plumbing", "fetch")
	tm.refuses(tm.a, "term-duplicate", "plumbing", "merge", "origin/"+
		strings.TrimSpace(tm.a.git("branch", "--show-current")))
}

// Anchor: 157765e1-e30a-4785-b793-439ea5c3a078:
// ba2bb9c8a197d1934e93e24deddc0a3c8ba9e7a160d88b3114f1545212c897d3
func TestTermSyncRefusesVanished(t *testing.T) {
	t.Parallel()
	tm := newTeam(t, func(s *sandbox) { s.addTerm("Unit", "base") })
	tm.b.git("rm", "-qr", "terms")
	tm.b.git("commit", "-qm", "gone")
	tm.b.git("push", "-q", "origin", "HEAD")
	tm.a.new("work")
	tm.refuses(tm.a, "not sound", "sync")
}

// Anchor: 621e1835-c44b-409b-905d-9e82f51d03e5:
// 4a9174f59176677589c77399a813c8eef3aa565fe99f407a355dcfb924d54d2d
func TestTermTerminal(t *testing.T) {
	t.Parallel()
	t.Run("mine and theirs", func(t *testing.T) {
		t.Parallel()
		tm := diverged(t)
		code, out := tm.a.terminal(&typist{answers: []string{"m", "first", "t", "second"}})
		if code != ExitOK || !strings.Contains(out, "conflict 2 of 2: term Unit") {
			t.Fatalf("exit %d\n%s", code, out)
		}
		if got := tm.a.terms("show", "Unit").Terms[0].Description; got != "theirs" {
			t.Errorf("Unit %q", got)
		}
		tm.clean(t)
	})
	t.Run("editor", func(t *testing.T) {
		t.Parallel()
		tm := newTeam(t, func(s *sandbox) { s.addTerm("Unit", "base") })
		tm.a.ok("term", "modify", "Unit", "--description", "mine", "-m", "mine")
		tm.b.ok("term", "modify", "Unit", "--description", "theirs", "-m", "theirs")
		tm.b.ok("sync")
		// The first try keeps the markers.
		tm.a.editor(`[ $n -eq 1 ] || sed -i '/^<<<<<<< mine$/d; /^=======$/,/^>>>>>>> theirs$/d; s/^mine$/combined/' "$f"`)
		code, out := tm.a.terminal(&typist{answers: []string{"e", "e", "why"}})
		if code != ExitOK || !strings.Contains(out, "marker") {
			t.Fatalf("exit %d\n%s", code, out)
		}
		if got := tm.a.terms("show", "Unit").Terms[0].Description; got != "combined" {
			t.Errorf("Unit %q", got)
		}
	})
}

func decodeJSON(t *testing.T, data string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(data), v); err != nil {
		t.Fatalf("%v in %q", err, data)
	}
}
