package cli

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hgn/shall/internal/repo"
)

// What a snapshot yields follows from the snapshot alone, not from what has been
// declared or removed since.
func TestSnapshotFrozenConfig(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	s.ok("group", "add", "gui:left")
	s.ok("label", "add", "hlr")
	s.ok("label", "add", "unused")
	s.ok("field", "add", "x-team", "--type", "string", "--default", "none")
	s.ok("field", "add", "x-safety", "--type", "boolean", "--default", "false", "--content")
	a, _ := s.new("a", "--group", "gui:left", "--labels", "hlr", "--x-team", "net",
		"--x-safety", "true")
	b, _ := s.new("b")
	// Declared, but in no requirement, so that it can go and come back.
	s.ok("field", "add", "x-idle", "--type", "integer", "--default", "1")
	s.snapshot("v1")

	frozen := func() string {
		var out strings.Builder
		for _, args := range [][]string{
			{"list", "--snapshot", "v1", "--all", "--full", "--json"},
			{"list", "--snapshot", "v1"},
			{"list", "--snapshot", "v1", "--group", "gui:left", "--labels", "hlr", "--json"},
			{"list", "--snapshot", "v1", "--labels", "unused", "--json"},
			{"list", "--snapshot", "v1", "--filter",
				`req["x-idle"] == 1 && req["content"]["x-safety"] == false`, "--json"},
			{"show", a, "--snapshot", "v1"},
			{"show", a, "--snapshot", "v1", "--full", "--json"},
			{"show", b, "--snapshot", "v1"},
			{"show", b, "--snapshot", "v1", "--full", "--json"},
		} {
			out.WriteString(strings.Join(args, " ") + "\n" + s.ok(args...))
		}
		return out.String()
	}
	then := frozen()
	for _, want := range []string{"x-team: none", `"x-idle":1`, "x-team: net", `"x-team":"none"`} {
		if !strings.Contains(then, want) {
			t.Fatalf("the output lacks %q:\n%s", want, then)
		}
	}
	check := func(what string) {
		t.Helper()
		if now := frozen(); now != then {
			t.Errorf("%s changed the snapshot:\n%s\n---\n%s", what, then, now)
		}
	}

	s.ok("group", "add", "api")
	s.ok("label", "add", "new")
	s.ok("field", "add", "x-later", "--type", "string", "--default", "later")
	s.ok("field", "add", "x-bound", "--type", "integer", "--default", "7", "--content")
	check("declaring")
	// What did not exist then is not declared there, and the other way round.
	s.fails("not declared", "list", "--snapshot", "v1", "--group", "api")
	s.fails("not declared", "list", "--snapshot", "v1", "--labels", "new")
	s.ok("list", "--group", "api", "--labels", "new")

	s.ok("modify", a, "--group", "", "--labels", "", "-m", "m")
	s.ok("group", "remove", "gui:left")
	s.ok("label", "remove", "hlr")
	s.ok("label", "remove", "unused")
	s.ok("field", "remove", "x-team")   // used, so retired
	s.ok("field", "remove", "x-safety") // likewise
	s.ok("field", "remove", "x-idle")   // gone
	s.ok("field", "add", "x-idle", "--type", "integer", "--default", "99")
	check("removing")
	s.fails("not declared", "list", "--labels", "hlr")

	// Each side of a comparison has its own defaults. What only one side
	// declares is a change only with a value, another default is one.
	s.ok("modify", b, "--x-later", "set", "-m", "m")
	d := s.diff("--since-snapshot", "v1")
	got := map[string]string{}
	for _, c := range d.Changed {
		got[c.ID] = strings.Join(c.Fields, ",")
	}
	if got[a] != "group,labels,x-idle" || got[b] != "x-idle,x-later" {
		t.Errorf("diff: %v", got)
	}
	s.ok("check")
	s.ok("check", "--history")
}

func TestLogOnlyGrows(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	b, _ := s.new("b")
	// A hand edit that keeps the meaning is not rewritten by the next change.
	s.write(repo.LogPath(a), "# kept by hand\n"+strings.TrimSuffix(s.read(repo.LogPath(a)), "\n"))
	s.git("commit", "-qam", "comment")
	s.write("../one.txt", "one")

	before := map[string]string{a: s.read(repo.LogPath(a)), b: s.read(repo.LogPath(b))}
	for _, args := range [][]string{
		{"modify", a, "--text", "a2"},
		{"modify", a, "--status", "active"},
		{"link", a, "refines", b},
		{"attach", a, "../one.txt", "--description", "d"},
		{"detach", a, "one"},
		{"unlink", a, "refines", b},
		{"plumbing", "apply"},
	} {
		s.stdin = "modify " + a + " --text a3\nmodify " + b + " --text b2\n"
		s.ok(append(args, "-m", "m")...)
		for id, was := range before {
			now := s.read(repo.LogPath(id))
			if !strings.HasPrefix(now, was) {
				t.Fatalf("%v changed earlier bytes:\n%s\n---\n%s", args, was, now)
			}
			before[id] = now
		}
	}
	if got := s.read(repo.RequirementPath(a)); strings.Contains(got, "[[entry]]") ||
		strings.Contains(got, "[[log]]") {
		t.Errorf("requirement.toml holds the log:\n%s", got)
	}
	if n := strings.Count(before[a], "[[entry]]"); n != 8 {
		t.Errorf("%d entries", n)
	}
	s.ok("check")
	s.ok("check", "--history")
}

func TestLogDamaged(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	s.ok("modify", a, "--status", "active", "-m", "m")
	log, file := repo.LogPath(a), repo.RequirementPath(a)
	sound := s.read(log)
	first, second, _ := strings.Cut(sound, "\n[[entry]]\n")

	for name, damage := range map[string]struct {
		do   func()
		want []string
	}{
		"missing": {func() { s.git("rm", "-q", log) }, []string{"format"}},
		"empty":   {func() { s.write(log, "") }, []string{"format"}},
		"cut": {func() { s.write(log, sound[:len(sound)-30]) },
			[]string{"format", "log-hash", "log-replay", "index"}},
		"shortened": {func() { s.write(log, first) },
			[]string{"index", "log-replay"}},
		"reordered": {func() { s.write(log, "[[entry]]\n"+second+"\n"+first) },
			[]string{"index", "log-structure", "log-replay"}},
		"old key": {func() { s.write(file, s.read(file)+"\n[[log]]\nid = \"x\"\n") },
			[]string{"format"}},
		"extra": {func() { s.write(path.Join(path.Dir(log), "log.bak"), sound) },
			[]string{"format"}},
	} {
		t.Run(name, func(t *testing.T) {
			s.t = t
			damage.do()
			s.git("add", "-A")
			s.git("commit", "-qm", name)
			errs, _ := codes(s.json(ExitFindings, "check"))
			for _, got := range errs {
				if !slices.Contains(damage.want, got) {
					t.Errorf("finding %s, want %v", got, damage.want)
				}
			}
			// Reading still works, writing does not.
			s.ok("list")
			s.run("show", a, "--log")
			s.fails("invalid", "modify", a, "--text", "x", "-m", "m")
			s.ok("recover")
			s.ok("check")
			if s.read(log) != sound {
				t.Error("the log was not restored")
			}
		})
	}
}

// Both sides extend a log. The entries of the current branch keep their bytes
// and their place, those of the other side follow.
func TestSyncLogs(t *testing.T) {
	t.Parallel()
	tm, ids := conflicted(t, 1)
	a, b, id := tm.a, tm.b, ids[0]
	log := repo.LogPath(id)

	// b has merged nothing yet, a decides.
	mine := a.read(log)
	a.sync(ExitFindings)
	a.sync(ExitOK, "--mine", id, "-m", "settled")
	merged := a.read(log)
	if !strings.HasPrefix(merged, mine) || !strings.Contains(merged, `message = "b changes"`) {
		t.Fatalf("decision:\n%s\n---\n%s", mine, merged)
	}

	// b goes on without having seen that, then takes it over without a conflict
	// of its own: a knows everything of b, in another order.
	b.sync(ExitOK)
	b.new("unrelated")
	before := b.read(log)
	a.new("something else")
	a.sync(ExitOK)
	b.sync(ExitOK)
	after := b.read(log)
	if !strings.HasPrefix(after, before) {
		t.Errorf("fast-forwarded entries:\n%s\n---\n%s", before, after)
	}
	tm.clean(t)

	// Only the other side extended the log, both have commits of their own.
	a.ok("modify", id, "--rationale", "why", "-m", "a again")
	b.new("more")
	a.sync(ExitOK)
	before = b.read(log)
	b.sync(ExitOK)
	if after = b.read(log); !strings.HasPrefix(after, before) || !strings.Contains(after, "a again") {
		t.Errorf("merge without conflict:\n%s\n---\n%s", before, after)
	}
	tm.clean(t)
}

// An earlier merge elsewhere can leave the other side with the same entries in
// another order, ahead of which the own order counts.
func TestSyncLogOrder(t *testing.T) {
	t.Parallel()
	tm, ids := conflicted(t, 1)
	a, b, id := tm.a, tm.b, ids[0]
	log := repo.LogPath(id)
	ownB := b.read(log)
	a.sync(ExitFindings)
	a.sync(ExitOK, "--mine", id, "-m", "settled")
	b.new("unrelated")
	b.sync(ExitOK)
	after := b.read(log)
	if !strings.HasPrefix(after, ownB) || !strings.Contains(after, `message = "settled"`) {
		t.Errorf("order of the current branch:\n%s\n---\n%s", ownB, after)
	}
	tm.clean(t)
}

func TestSnapshotConfigTampered(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	s.ok("label", "add", "hlr")
	s.new("a", "--labels", "hlr")
	dir := s.snapshot("v1")
	copy := path.Join("snapshots", dir, "shall.toml")
	if s.read(copy) != s.read("shall.toml") {
		t.Errorf("the copy differs:\n%s", s.read(copy))
	}
	for name, do := range map[string]func(){
		"changed": func() { s.write(copy, strings.Replace(s.read(copy), "hlr", "llr", 1)) },
		"removed": func() {
			if err := os.Remove(filepath.Join(s.dir, copy)); err != nil {
				t.Fatal(err)
			}
		},
	} {
		do()
		s.git("add", "-A")
		s.git("commit", "-qm", name)
		want := map[string]string{"changed": "snapshot-hash", "removed": "format"}[name]
		if errs, _ := codes(s.json(ExitFindings, "check")); !slices.Contains(errs, want) {
			t.Errorf("%s: %v", name, errs)
		}
		s.fails("invalid", "snapshot", "new", "--name", "v2")
		s.ok("recover")
		s.ok("check")
	}
}

// A version restored on two branches: what led to either restore is left out,
// whichever stands last in the log of a copy.
func TestOutdatedRestoredOnBothSides(t *testing.T) {
	t.Parallel()
	var id, anchor string
	tm := newTeam(t, func(a *sandbox) { id, anchor = a.new("first") })
	a, b := tm.a, tm.b
	for side, s := range map[string]*sandbox{"a": a, "b": b} {
		s.ok("modify", id, "--text", side+" between", "-m", side+" changes")
		s.ok("modify", id, "--text", "first", "-m", side+" restores")
		s.ok("modify", id, "--text", side+" after", "-m", side+" goes on")
	}
	b.ok("sync")
	a.sync(ExitFindings)
	a.sync(ExitOK, "--mine", id, "-m", "merged")
	// A commit of its own makes b merge, so that it keeps its own order.
	b.new("unrelated")
	b.sync(ExitOK)

	if a.read(repo.LogPath(id)) == b.read(repo.LogPath(id)) {
		t.Fatal("the copies have the entries in the same order")
	}
	for name, s := range map[string]*sandbox{"a": a, "b": b} {
		r := s.json(ExitFindings, "outdated", anchor)
		if len(r.Outdated) != 1 || r.Outdated[0].Messages == nil {
			t.Fatalf("%s: %+v", name, r.Outdated)
		}
		got := slices.Sorted(slices.Values(*r.Outdated[0].Messages))
		if !slices.Equal(got, []string{"a goes on", "b goes on"}) {
			t.Errorf("%s: messages %q", name, got)
		}
	}
	tm.clean(t)
}
