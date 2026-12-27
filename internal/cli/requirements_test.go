package cli

// Each test names the anchor of the requirement it holds up.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hgn/shall/internal/gitx"
	"github.com/hgn/shall/internal/repo"
)

// 3aef482e-c619-402a-9b36-2bdc5b0af05d:aeced08ea90ad76e141e6512677c672085e137fe380e2b5dd4152542ac993762
func TestOutdatedUnknownVersionHasCurrent(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, anchor := s.new("a")
	unknown := a + ":" + strings.Repeat("0", 64)
	nobody := "00000000-0000-4000-8000-000000000000:" + strings.Repeat("0", 64)
	r := s.json(ExitFindings, "outdated", unknown, nobody)
	if len(r.Outdated) != 2 {
		t.Fatalf("outdated: %+v", r.Outdated)
	}
	got := r.Outdated[0]
	if got.Anchor != unknown || !slices.Equal(got.Results, []string{"unknown"}) ||
		got.Current != anchor || got.Status != "draft" || got.Messages != nil {
		t.Errorf("unknown version: %+v", got)
	}
	if got := r.Outdated[1]; got.Current != "" || got.Status != "" {
		t.Errorf("unknown requirement: %+v", got)
	}
}

// f4ed3f16-0855-4c2e-8044-86b1be1e0d0c:5226118a454728e8feca16efbfb00ebb3bfaa0eff1cf568ca0cb87cf6a40e0d7
func TestRecoverListsFilesOnly(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	path := repo.RequirementPath(a)
	s.write(path, s.read(path)+"# mine\n")
	s.write("requirements/x", "x")
	code, out, errOut := s.run("recover", "--discard", "--json")
	var r struct{ Discarded []string }
	if err := json.Unmarshal([]byte(out), &r); code != ExitOK || err != nil {
		t.Fatalf("recover: %d %v %s%s", code, err, out, errOut)
	}
	want := []string{path, "requirements/x"}
	slices.Sort(want)
	if !slices.Equal(r.Discarded, want) {
		t.Errorf("discarded %q, want %q", r.Discarded, want)
	}
}

// 3d793ffc-e769-4d7d-bc18-4d35794890b9:e521a672e96228a89f01221986da2493fb772501312beb342e21b83c391de0ea
func TestRemovingUndeclaredFails(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	s.ok("group", "add", "gui")
	for _, args := range [][]string{
		{"group", "remove", "audio"},
		{"group", "remove", "gui:left"},
		{"label", "remove", "llr"},
		{"field", "remove", "x-none"},
		{"remote", "remove", "upstream"},
	} {
		s.fails("is not declared", args...)
	}
}

// 8bf1132e-7b5b-4c67-a6bf-811bac17c7f6:25e5dad0276a98b03901e74954d41fa7827d88b14918aabf5388ccc70d8b436f
func TestLabelGivenTwice(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	s.ok("label", "add", "llr")
	a, _ := s.new("a")
	s.fails("given twice", "list", "--labels", "llr,llr")
	s.fails("given twice", "new", "--text", "b", "--labels", "llr, llr", "-m", "m")
	s.fails("given twice", "modify", a, "--labels", "llr,llr", "-m", "m")
}

// 5e657f5b-ce78-4418-b224-18eecc9f5ff8:870e8560f4366ac28aaf2384402e270ebf8960eda00203c63f123f3531bf21b5
func TestAuthorDateFromEnvironment(t *testing.T) {
	// Not parallel: Git reads the variable from the environment of the process.
	t.Setenv("GIT_AUTHOR_DATE", "2001-02-03T04:05:06+01:00")
	s := initialized(t)
	a, _ := s.new("a")
	s.ok("label", "add", "llr")
	s.ok("snapshot", "new", "--name", "v1", "-m", "m")
	for _, date := range strings.Fields(s.git("log", "--format=%aI")) {
		if date != "2001-02-03T04:05:06+01:00" {
			t.Errorf("author date %s", date)
		}
	}
	if !strings.Contains(s.read(repo.LogPath(a)), "date = 2001-02-03T03:05:06Z") {
		t.Error(s.read(repo.LogPath(a)))
	}
}

// 777a5caa-4e5a-4d5b-a7fc-f65d65427067:156123d2e8a7227363d02780e0a71fb9c3f02ef0b3ee40d5d78bd99c9402a0e4
func TestReminderOnNewBranch(t *testing.T) {
	t.Parallel()
	tm := newTeam(t, func(a *sandbox) { a.new("a") })
	tm.a.ok("plumbing", "branch", "topic")
	if out := tm.a.ok("check"); strings.Contains(out, "not sent") {
		t.Errorf("nothing is unsent: %q", out)
	}
	// A branch that the origin has takes over what another one sent there.
	tm.a.ok("sync")
	main := strings.TrimSpace(tm.b.git("symbolic-ref", "--short", "HEAD"))
	tm.a.ok("plumbing", "branch", main)
	tm.a.new("b")
	tm.a.ok("sync")
	tm.a.ok("plumbing", "branch", "topic")
	tm.a.git("merge", "-q", "--ff-only", main)
	if out := tm.a.ok("check"); strings.Contains(out, "not sent") {
		t.Errorf("the commit is in a branch of the origin: %q", out)
	}
	tm.a.new("c")
	if out := tm.a.ok("check"); !strings.Contains(out, "1 change not sent") {
		t.Errorf("one commit is unsent: %q", out)
	}
}

// cdd5a1b7-337d-4148-b01b-5e595fedce26:a1d8566c421544cd4e1f16a9216604fba5cac60bbfd7ec2b74c18d6ab71a99e6
func TestOnlyWritingAndCheckRemind(t *testing.T) {
	t.Parallel()
	tm := newTeam(t, func(a *sandbox) { a.new("a") })
	a, _ := tm.a.new("b")
	for _, args := range [][]string{
		{"list"}, {"show", a}, {"group"}, {"label"}, {"field"}, {"remote"},
		{"snapshot"}, {"plumbing", "branch"},
	} {
		if out := tm.a.ok(args...); strings.Contains(out, "not sent") {
			t.Errorf("%v reminds: %q", args, out)
		}
	}
	if out := tm.a.ok("check"); !strings.Contains(out, "not sent") {
		t.Errorf("check: %q", out)
	}
}

// 6d2db5f9-73fb-42df-8d8c-f0243a8c1c33:0226d63983b32781029d3c9a1196327d718e726f90e663b55d602e86285b02a0
func TestOmittedVersionsAtSnapshot(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	s.ok("snapshot", "new", "--name", "v1", "-m", "m")
	s.ok("modify", a, "--text", "changed", "-m", "m")
	s.ok("snapshot", "new", "--name", "v2", "-m", "m")
	for name, want := range map[string]bool{"v1": false, "v2": true} {
		got := s.json(ExitOK, "show", a, "--snapshot", name).Requirement["omitted"].([]any)
		if slices.Contains(got, any("versions")) != want {
			t.Errorf("%s: omitted %v", name, got)
		}
	}
}

// b69b853f-5fe9-4a0d-b840-cd2b8d0d45a1:642717f8f2f3fec2ed89a51f06620ca046e9412fdb515332e578f77ebfc4b22f
func TestNoHooksInSubmodule(t *testing.T) {
	t.Parallel()
	outer := initialized(t)
	outer.new("a")
	super := outer.at(filepath.Join(filepath.Dir(outer.dir), "super"))
	outer.at(filepath.Dir(outer.dir)).git("init", "-q", super.dir)
	super.git("-c", "protocol.file.allow=always", "submodule", "add", "-q", outer.dir, "req")
	sub := super.at(filepath.Join(super.dir, "req"))
	git := gitx.Repo{Dir: sub.dir}
	skipped, err := git.InstallHooks(context.Background())
	if err != nil || len(skipped) != 1 || !strings.Contains(skipped[0], "submodule") {
		t.Fatalf("hooks: %v %v", skipped, err)
	}
	dir, err := git.CommonDir(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "hooks", "pre-commit")); err == nil {
		t.Error("a hook was installed")
	}
}

// 450e9791-e64a-4fb6-a0eb-a1f92e332a52:afb256d8806d5321c4dec8d69393e169402fbb7841810c6d33047a2764677761
func TestOneFindingPerCause(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	s.ok("modify", a, "--text", "b", "-m", "m")
	s.ok("modify", a, "--text", "c", "-m", "m")
	b, _ := s.new("b")
	s.ok("link", b, "refines", a, "-m", "m")
	s.ok("snapshot", "new", "--name", "v1", "-m", "m")

	versions, _ := filepath.Glob(filepath.Join(s.dir, repo.RequirementsDir, a, "versions", "*"))
	snapshots, _ := filepath.Glob(filepath.Join(s.dir, repo.SnapshotsDir, "*"))
	version, _ := filepath.Rel(s.dir, versions[0])
	log := repo.LogPath(a)
	tests := map[string]struct {
		damage func()
		want   []string // of check, and of check --history
		past   []string
	}{
		"version file changed": {
			func() { s.write(version, strings.Replace(s.read(version), `"`, `"x`, 1)) },
			[]string{"version-hash"}, []string{"version-hash"},
		},
		"log entries swapped": {
			func() {
				e := strings.Split(s.read(log), "[[entry]]\n")
				s.write(log, "[[entry]]\n"+strings.TrimRight(e[2], "\n")+"\n\n[[entry]]\n"+
					strings.TrimRight(e[1], "\n")+"\n\n[[entry]]\n"+e[3])
			},
			[]string{"log-structure"}, []string{"log-structure"},
		},
		"requirement unreadable": {
			func() { s.write(repo.RequirementPath(a), "junk") },
			[]string{"format"}, []string{"format"},
		},
		"index unsorted": {
			func() {
				l := strings.SplitAfter(s.read(repo.IndexFile), "\n")
				s.write(repo.IndexFile, l[1]+l[0])
			},
			[]string{"index"}, []string{"index"},
		},
		"snapshot directory renamed": {
			func() {
				if err := os.Rename(snapshots[0], snapshots[0]+"0"); err != nil {
					t.Fatal(err)
				}
			},
			[]string{"snapshot-hash"}, []string{"snapshot-hash"},
		},
		// The snapshot names it too, which only follows from that.
		"requirement directory removed": {
			func() {
				if err := os.RemoveAll(filepath.Join(s.dir, repo.RequirementsDir, a)); err != nil {
					t.Fatal(err)
				}
			},
			[]string{"index", "link-target"}, []string{"history", "index", "link-target"},
		},
		"only the snapshot misses a requirement": {
			func() {
				for _, id := range []string{a, b} {
					if err := os.RemoveAll(filepath.Join(s.dir, repo.RequirementsDir, id)); err != nil {
						t.Fatal(err)
					}
				}
				s.write(repo.IndexFile, "")
			},
			[]string{"snapshot-ref", "snapshot-ref"},
			[]string{"history", "history", "snapshot-ref", "snapshot-ref"},
		},
	}
	codes := func(errs []repo.Finding) (out []string) {
		for _, f := range errs {
			out = append(out, f.Code)
		}
		slices.Sort(out)
		return out
	}
	good := strings.TrimSpace(s.git("rev-parse", "HEAD"))
	// The cases share the repository, one after the other.
	for name, tt := range tests {
		tt.damage()
		if got := codes(s.json(ExitFindings, "check").Errors); !slices.Equal(got, tt.want) {
			t.Errorf("%s: %v, want %v", name, got, tt.want)
		}
		s.git("add", "-A")
		s.git("commit", "-qm", name)
		if got := codes(s.json(ExitFindings, "check", "--history").Errors); !slices.Equal(got, tt.past) {
			t.Errorf("%s with history: %v, want %v", name, got, tt.past)
		}
		s.git("reset", "-q", "--hard", good)
	}
}

// 00813cea-b293-46dd-ace9-b7649469d310:bea6eff5c705483bc34343853e2ad5c34afd412e61b4e5d67aad82fc0bba561d
func TestUndeclaredParentIsFormat(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	s.ok("group", "add", "gui:left")
	// A requirement in the missing group adds nothing.
	s.new("a", "--group", "gui")
	s.write(repo.ConfigFile, strings.Replace(s.read(repo.ConfigFile), `["gui"], `, "", 1))
	r := s.json(ExitFindings, "check")
	if len(r.Errors) != 1 || r.Errors[0].Code != "format" {
		t.Errorf("check: %+v", r.Errors)
	}
}

// db15bba6-fb00-4691-89f7-c7be9137a32a:6b1c08de121c0dfd3b88e08008f727ca191f933302c2c35d2631448c1088fd58
func TestEmptyListsAreLeftOut(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"attachment", "link"} {
		s := initialized(t)
		a, _ := s.new("a")
		path := repo.RequirementPath(a)
		if got := s.read(path); strings.Contains(got, key) {
			t.Errorf("%s written: %s", key, got)
		}
		s.write(path, strings.Replace(s.read(path), "\n[content]", "\n"+key+" = []\n\n[content]", 1))
		r := s.json(ExitFindings, "check")
		if len(r.Errors) != 1 || r.Errors[0].Code != "format" {
			t.Errorf("%s: %+v", key, r.Errors)
		}
	}
}

// 5eb2c1dd-a188-48b1-b00c-d616b71b08ba:7c6251d7db4ef55b2f1e2009c7ecf80baccc8f9ba8344dd82dd561ad0ae2837b
func TestInvalidCommitWithRepairedWorkingTree(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	path := repo.RequirementPath(a)
	good := s.read(path)
	s.write(path, "junk")
	s.git("commit", "-qam", "junk")
	s.write(path, good)
	r := s.json(ExitFindings, "check", "--history")
	if len(r.Errors) != 1 || r.Errors[0].Code != "format" {
		t.Errorf("the current commit is not sound: %+v", r.Errors)
	}
}

// 390be0ce-b420-4807-b6b8-dcbd7b8d0cd5:e5c08b2f13ed1596041c1a38205bfb6bd98b060208b173bfcb52e69250627b3a
func TestOmittedAndFindingIDsAreSorted(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	s.ok("field", "add", "x-a", "--type", "string", "--default", "")
	a, _ := s.new("a", "--x-a", "v", "--rationale", "r")
	s.ok("modify", a, "--text", "a2", "-m", "m")
	omitted := s.json(ExitOK, "show", a).Requirement["omitted"].([]any)
	var names []string
	for _, n := range omitted {
		names = append(names, n.(string))
	}
	if len(names) < 3 || !slices.IsSorted(names) {
		t.Errorf("omitted %q", names)
	}
	ids := []string{a}
	for range 3 {
		b, _ := s.new("b")
		s.ok("link", ids[len(ids)-1], "refines", b, "-m", "m")
		ids = append(ids, b)
	}
	r := s.json(ExitFailed, "link", ids[len(ids)-1], "refines", a, "-m", "m")
	if r.Error == nil || len(r.Error.Errors) != 1 || len(r.Error.Errors[0].IDs) != len(ids) ||
		!slices.IsSorted(r.Error.Errors[0].IDs) {
		t.Errorf("cycle: %+v", r.Error)
	}
}

// 9a8a674a-3924-41b0-95f6-f0161df27a12:13885ae64716e7089146670e5036ca6bccac3abf9685cfc403c6b20dbcc5e99a
func TestInvalidInputHasNoFindings(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	s.ok("label", "add", "llr")
	s.ok("modify", a, "--labels", "llr", "-m", "m")
	fails := func(findings bool, args ...string) {
		t.Helper()
		r := s.json(ExitFailed, args...)
		if r.Error == nil || r.Error.Message == "" || (len(r.Error.Errors) > 0) != findings {
			t.Errorf("%q: findings wanted %v, got %+v", args, findings, r.Error)
		}
	}
	for _, args := range [][]string{
		{"new", "--text", "", "-m", "m"},
		{"new", "--text", "  ", "-m", "m"},
		{"modify", a, "--text", "", "-m", "m"},
		{"new", "--text", "b", "--formal", "x", "-m", "m"},
		{"new", "--text", "b", "--formal-language", "cel", "-m", "m"},
		{"modify", a, "--formal", "x", "--formal-language", "", "-m", "m"},
		{"modify", a, "--formal", "", "--formal-language", "cel", "-m", "m"},
		{"modify", a, "--labels", "Not A Label", "-m", "m"},
		{"modify", a, "--group", "a::b", "-m", "m"},
	} {
		fails(false, args...)
	}
	// Valid input that this repository cannot take.
	fails(true, "modify", a, "--formal", "x", "-m", "m")
	fails(true, "modify", a, "--labels", "hlr", "-m", "m")
	fails(true, "label", "remove", "llr")
	s.stdin = "new --text ''\n"
	fails(false, "plumbing", "apply", "-m", "m")
}
