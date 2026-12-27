package cli

// Each test names the anchor of the requirement it holds up.

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/hgn/shall/internal/repo"
)

// 4e9b992a-965a-42f9-b150-2684b3149733:51ae2a2a44770d8fdee106fb8fe476da829bd8b4bae8b88cf2a49db625e064f1
// 4e5eda69-8d24-4aa4-b224-3d42811777f0:fe4773a6833cf93c27e4b6cd263b490c12717cc94a9f2f083690a27348080103
func TestDiffStatesByKind(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	head := func() string { return strings.TrimSpace(s.git("rev-parse", "HEAD")) }
	a, _ := s.new("a")
	s.ok("snapshot", "new", "--name", "v1")
	first := head()
	b, _ := s.new("b")
	second := head()
	s.ok("modify", a, "--text", "a2", "-m", "m")
	id := s.snapshotID()

	for _, c := range []struct {
		args         []string
		from, to     map[string]string
		new, changed []string
	}{
		{[]string{"--since-snapshot", "v1"}, map[string]string{"snapshot": id}, nil,
			[]string{b}, []string{a}},
		{[]string{"--since-commit", first}, map[string]string{"commit": first}, nil,
			[]string{b}, []string{a}},
		{[]string{"--since-commit", "HEAD~2", "--until-commit", second[:8]},
			map[string]string{"commit": first}, map[string]string{"commit": second},
			[]string{b}, []string{}},
		{[]string{"--since-snapshot", "v1", "--until-commit", second},
			map[string]string{"snapshot": id}, map[string]string{"commit": second},
			[]string{b}, []string{}},
		{[]string{"--since-commit", second, "--until-snapshot", "v1"},
			map[string]string{"commit": second}, map[string]string{"snapshot": id},
			[]string{}, []string{}},
	} {
		d := s.diff(c.args...)
		if !equalRef(d.From, c.from) || !equalRef(d.To, c.to) || !slices.Equal(d.New, c.new) ||
			!slices.Equal(d.changed(), c.changed) {
			t.Errorf("%q: %+v", c.args, d)
		}
	}
	for _, c := range []struct {
		want string
		args []string
	}{
		{"cannot be combined", []string{"--since-snapshot", "v1", "--since-commit", "HEAD"}},
		{"cannot be combined", []string{"--since-snapshot", "v1", "--until-snapshot", "v1",
			"--until-commit", "HEAD"}},
		{"usage", []string{"--until-commit", "HEAD"}},
		{"unknown snapshot", []string{"--since-snapshot", "HEAD"}},
		{"unknown or ambiguous commit", []string{"--since-commit", "v1"}},
	} {
		s.fails(c.want, append([]string{"diff"}, c.args...)...)
	}
}

func equalRef(a, b map[string]string) bool {
	return (a == nil) == (b == nil) && a["snapshot"] == b["snapshot"] && a["commit"] == b["commit"]
}

// snapshotID returns the ID of the only snapshot.
func (s *sandbox) snapshotID() string {
	s.t.Helper()
	var r struct{ Snapshots []snapshotView }
	s.decode(&r, "snapshot")
	return r.Snapshots[0].ID
}

// e684e845-bb90-45a7-bc66-35cf8232c90d:de3141aba02857035e9c0343c88ddb24a5907a8eac2744d52b7b180fd2607164
// e7716eaa-f48b-4740-9ffb-33038b1503fd:c42c8da53c2c381652faa3e95560f323a820114a14256c2a8db171c9fe0339fc
func TestReferencesAreNeverGuessed(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, anchor := s.new("a")
	// Names that could be taken for something else.
	s.ok("snapshot", "new", "--name", a[:8])
	s.ok("snapshot", "new", "--name", "v1")
	s.ok("diff", anchor, a)
	s.ok("diff", a[:8], a[:6])
	s.fails("usage", "diff", "v1")
	s.fails("--since-commit", "diff", "v1")
	s.fails("--since-snapshot", "diff", "v1", a)
	s.fails("--since-snapshot", "diff", "nothing", "v1")
	s.fails("cannot be combined", "diff", "--since-snapshot", "v1", a)
	s.fails("--snapshot, --commit or --branch", "outdated", "--against", "v1", anchor)
}

// 12b0dbc7-7931-4308-800c-a749e91fdf5c:8149ea0a94ef5f4feb21ddf0370ad7982e27e91d4be79b56730d473be42ba1eb
func TestStateOfACommit(t *testing.T) {
	t.Parallel()
	s := newSandbox(t)
	if err := os.Mkdir(s.dir, 0o777); err != nil {
		t.Fatal(err)
	}
	s.git("init", "-q")
	s.write("README", "r")
	s.git("add", ".")
	s.git("commit", "-qm", "before shall")
	plain := strings.TrimSpace(s.git("rev-parse", "HEAD"))
	s.git("checkout", "-q", "--orphan", "requirements")
	s.git("rm", "-qrf", ".")
	s.ok("init")
	s.ok("field", "add", "x-a", "--type", "string", "--default", "then")
	_, anchor := s.new("a")
	old := strings.TrimSpace(s.git("rev-parse", "HEAD"))
	s.ok("field", "add", "x-b", "--type", "string", "--default", "now")

	// The configuration is the one of the commit, which has no x-b.
	d := s.diff("--since-commit", old, "--until-commit", old)
	if len(d.Changed)+len(d.New)+len(d.Missing) != 0 {
		t.Errorf("%+v", d)
	}
	s.fails("contains no Shall repository", "diff", "--since-commit", plain)
	s.fails("contains no Shall repository", "outdated", "--commit", plain, anchor)
}

// 9d5f32bf-3abb-4659-9828-d50b680dba87:ee1ffe4fe582f42a03abf771be350164c674b72e2013f67eb72ab82f6f9fb9e3
// 162fde69-1b48-4df9-9e89-a86cf326d7a0:890f749322432a38c9094eb2ac6a08122d986ad687eb35859cbf6d70cd1e2a45
func TestOutdatedStatesByKind(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, anchor := s.new("a")
	s.ok("snapshot", "new", "--name", "v1")
	old := strings.TrimSpace(s.git("rev-parse", "HEAD"))
	s.git("branch", "old")
	s.ok("modify", a, "--text", "b", "-m", "m")
	head := strings.TrimSpace(s.git("rev-parse", "HEAD"))
	id := s.snapshotID()

	for _, c := range []struct {
		code int
		args []string
		with map[string]string
	}{
		{ExitFindings, nil, map[string]string{"commit": head}},
		{ExitOK, []string{"--snapshot", "v1"}, map[string]string{"snapshot": id}},
		{ExitOK, []string{"--commit", old}, map[string]string{"commit": old}},
		{ExitOK, []string{"--branch", "old"}, map[string]string{"commit": old}},
	} {
		r := s.json(c.code, append(append([]string{"outdated"}, c.args...), anchor)...)
		if !equalRef(r.Compared, c.with) {
			t.Errorf("%q: compared with %v", c.args, r.Compared)
		}
	}
	s.fails("cannot be combined", "outdated", "--commit", old, "--branch", "old", anchor)
	s.fails("unknown branch", "outdated", "--branch", old, anchor)
	s.fails("unknown branch", "outdated", "--branch", "old~1", anchor)
	s.fails("unknown branch", "outdated", "--branch", "v1", anchor)
	s.fails("unknown snapshot", "outdated", "--snapshot", "old", anchor)
}

// 9f2b2a26-38e2-448e-8005-2efdc9c70f15:3e2b61b7c8f2af00a76e82d577a546d860d8ebfabfbfd6e4d520285b7fea4448
func TestOtherFilesStay(t *testing.T) {
	t.Parallel()
	var cycle [2]string
	tm := newTeam(t, func(a *sandbox) {
		cycle[0], _ = a.new("x")
		cycle[1], _ = a.new("y")
		a.write("README", "readme\n")
		a.write("other", "other\n")
		a.git("add", "README", "other")
		a.git("commit", "-qm", "files")
	})
	dirty := func(s *sandbox) func(string) {
		s.write("README", "staged\n")
		s.git("add", "README")
		s.write("README", "staged and more\n")
		s.write("notes", "untracked\n")
		look := func() string {
			return s.git("status", "--porcelain") + s.git("diff", "--cached") +
				s.read("README") + s.read("notes")
		}
		before := look()
		start := strings.TrimSpace(s.git("rev-parse", "HEAD"))
		return func(what string) {
			t.Helper()
			if after := look(); after != before {
				t.Errorf("%s: other files changed:\n%s", what, after)
			}
			files := s.git("log", "--no-merges", "--name-only", "--format=", start+"..HEAD")
			if strings.Contains(files, "README") || strings.Contains(files, "notes") {
				t.Errorf("%s: committed %q", what, files)
			}
		}
	}
	checkA, checkB := dirty(tm.a), dirty(tm.b)
	c, _ := tm.a.new("c")
	checkA("new")
	if code, _, _ := tm.a.run("modify", c, "--labels", "none", "-m", "m"); code != ExitFailed {
		t.Error("modify did not fail")
	}
	checkA("failing modify")
	tm.a.write(repo.RequirementPath(c), "junk")
	tm.a.ok("recover", "--discard")
	checkA("recover")
	tm.a.sync(ExitOK)
	checkA("sync")

	// A merge of both sides.
	tm.b.new("d")
	tm.b.sync(ExitOK)
	checkB("sync with a merge")

	// A merge that fails: each side closes one half of a cycle.
	tm.a.sync(ExitOK)
	tm.a.ok("link", cycle[0], "refines", cycle[1], "-m", "m")
	tm.b.ok("link", cycle[1], "refines", cycle[0], "-m", "m")
	tm.a.sync(ExitOK)
	code, out, errOut := tm.b.run("sync", "--json")
	var r struct {
		Error struct{ Errors []repo.Finding }
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil || code != ExitFailed ||
		len(r.Error.Errors) == 0 {
		t.Fatalf("sync: %d %v %s%s", code, err, out, errOut)
	}
	checkB("failing merge")
}

// Committed changes of other files come with a merge, but never over
// uncommitted ones. See 9f2b2a26-38e2-448e-8005-2efdc9c70f15:
// 3e2b61b7c8f2af00a76e82d577a546d860d8ebfabfbfd6e4d520285b7fea4448.
func TestMergeKeepsUncommittedOtherFile(t *testing.T) {
	t.Parallel()
	tm := newTeam(t, func(a *sandbox) {
		a.write("README", "readme\n")
		a.git("add", "README")
		a.git("commit", "-qm", "readme")
	})
	tm.b.write("README", "theirs\n")
	tm.b.git("commit", "-qam", "readme")
	tm.b.sync(ExitOK)
	tm.a.new("a")
	tm.a.write("README", "uncommitted\n")
	before := tm.a.frozen()
	tm.a.fails("README", "sync")
	if after := tm.a.frozen(); after != before {
		t.Errorf("changed:\n%s", after)
	}
}
