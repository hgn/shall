package cli

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hgn/shall/internal/repo"
)

// tree renders every file below dir except .git, links as links.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.Name() == ".git" {
			if d != nil && d.IsDir() {
				return filepath.SkipDir
			}
			return err
		}
		switch {
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(path)
			files[path] = "-> " + target
			return err
		case d.Type().IsRegular():
			b, err := os.ReadFile(path)
			files[path] = string(b)
			return err
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func same(t *testing.T, what string, got, want map[string]string) {
	t.Helper()
	for path, content := range want {
		if got[path] != content {
			t.Errorf("%s: %s = %q, want %q", what, path, got[path], content)
		}
	}
	for path := range got {
		if _, ok := want[path]; !ok {
			t.Errorf("%s: %s appeared", what, path)
		}
	}
}

// unrelated creates user files outside of the data of Shall, in every state Git
// knows, and returns a function that checks them.
func (s *sandbox) unrelated() func() {
	s.t.Helper()
	s.write("notes.txt", "v1")
	s.write("gone.txt", "g")
	s.write(".gitignore", "*.swp\n")
	s.git("add", "notes.txt", "gone.txt", ".gitignore")
	s.git("commit", "-qm", "unrelated")
	s.write("notes.txt", "modified")
	s.write("staged.txt", "staged")
	s.git("add", "staged.txt")
	s.write("staged.txt", "staged, then modified")
	s.write("untracked.txt", "u")
	s.write("ignored.swp", "i")
	s.write("src/requirements/deep", "same name, other place")
	s.write("src/shall.toml", "same name, other place")
	if err := os.Remove(filepath.Join(s.dir, "gone.txt")); err != nil {
		s.t.Fatal(err)
	}
	return s.watchOutside()
}

// watchOutside returns a check that nothing outside of the data of Shall has
// changed since now.
func (s *sandbox) watchOutside() func() {
	s.t.Helper()
	status := func() string {
		return s.git("status", "--porcelain", "--ignored", "--", ".", ":(exclude,top)shall.toml",
			":(exclude,top)requirements", ":(exclude,top)shall.index",
			":(exclude,top).gitattributes") + s.git("diff", "--cached", "--", "staged.txt")
	}
	outside := func() map[string]string {
		files := tree(s.t, s.dir)
		for path := range files {
			rel, _ := filepath.Rel(s.dir, path)
			if rel == repo.ConfigFile || rel == repo.IndexFile || rel == repo.AttributesFile || strings.HasPrefix(rel, "requirements"+"/") ||
				rel == "requirements" {
				delete(files, path)
			}
		}
		return files
	}
	wantStatus, wantFiles := status(), outside()
	return func() {
		s.t.Helper()
		same(s.t, "outside", outside(), wantFiles)
		if got := status(); got != wantStatus {
			s.t.Errorf("status of unrelated files\n%s\nwant\n%s", got, wantStatus)
		}
	}
}

func TestRecoverUncommitted(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	b, _ := s.new("b")
	check := s.unrelated()
	head := s.git("rev-parse", "HEAD")
	valid := tree(t, filepath.Join(s.dir, "requirements"))
	config := s.read("shall.toml")

	damage := []struct {
		name string
		do   func()
	}{
		{"modified", func() { s.write(repo.RequirementPath(a), "junk") }},
		{"staged", func() {
			s.write(repo.RequirementPath(a), "junk")
			s.git("add", "requirements")
		}},
		{"new file", func() { s.write("requirements/new/file", "n") }},
		{"staged new file", func() {
			s.write("requirements/new", "n")
			s.git("add", "requirements/new")
		}},
		{"ignored file", func() { s.write("requirements/x.swp", "n") }},
		{"index edited", func() { s.write("shall.index", "junk\n") }},
		{"index deleted", func() { os.Remove(filepath.Join(s.dir, "shall.index")) }},
		{"attributes edited", func() { s.write(".gitattributes", "* text\n") }},
		{"deleted", func() { os.RemoveAll(filepath.Join(s.dir, "requirements", b)) }},
		{"config deleted", func() { os.Remove(filepath.Join(s.dir, "shall.toml")) }},
		{"everything removed", func() { s.git("rm", "-rq", "requirements", "shall.toml") }},
		{"assume unchanged", func() {
			s.git("update-index", "--assume-unchanged", repo.RequirementPath(a))
			s.write(repo.RequirementPath(a), "hidden")
		}},
	}
	for _, d := range damage {
		t.Run(d.name, func(t *testing.T) {
			s.t = t
			d.do()
			before := tree(t, s.dir)
			code, _, errOut := s.run("recover")
			if code != ExitFailed || !strings.Contains(errOut, "--discard") {
				t.Fatalf("without --discard: %d %s", code, errOut)
			}
			same(t, "refused recover", tree(t, s.dir), before)

			if d.name == "assume unchanged" {
				s.git("update-index", "--no-assume-unchanged", repo.RequirementPath(a))
			}
			if r := s.json(ExitOK, "recover", "--discard"); r.Commit != nil {
				t.Errorf("a valid HEAD needs no commit: %+v", r)
			}
			same(t, "requirements", tree(t, filepath.Join(s.dir, "requirements")), valid)
			if s.read("shall.toml") != config || s.git("rev-parse", "HEAD") != head {
				t.Error("not restored")
			}
			check()
		})
	}
}

func TestRecoverInvalidCommits(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	s.unrelated()
	good := strings.TrimSpace(s.git("rev-parse", "HEAD"))
	valid := tree(t, filepath.Join(s.dir, "requirements"))
	config := s.read("shall.toml")
	bypass := func(path, content, message string) string {
		s.write(path, content)
		s.git("add", "--", path)
		s.git("commit", "-qm", message, "--", path)
		return strings.TrimSpace(s.git("rev-parse", "HEAD"))
	}
	bad1 := bypass(repo.RequirementPath(a), "junk", "bad one")
	other := bypass("src/code", "x", "touches nothing of ours")
	bad2 := bypass("requirements/stray", "x", "bad two")
	bad3 := bypass("shall.toml", config+"nonsense = 1\n", "bad three")

	check := s.watchOutside()

	// Nothing is lost if the commit cannot be made, not even uncommitted changes.
	s.write("requirements/precious", "uncommitted")
	s.refuseCommits()
	before, headBefore := tree(t, s.dir), s.git("rev-parse", "HEAD")
	status := s.git("status", "--porcelain")
	if code, _, _ := s.run("recover", "--discard"); code != ExitFailed {
		t.Fatalf("exit %d", code)
	}
	same(t, "failed recover", tree(t, s.dir), before)
	if s.git("rev-parse", "HEAD") != headBefore || s.git("status", "--porcelain") != status {
		t.Error("the repository changed")
	}
	os.Remove(filepath.Join(s.dir, ".git/hooks/pre-commit"))
	os.Remove(filepath.Join(s.dir, "requirements/precious"))

	r := s.json(ExitOK, "recover")
	if r.Restored != good || r.Commit == nil {
		t.Fatalf("recover: %+v", r)
	}
	if got := strings.Join(r.TakenBack, " "); got != strings.Join([]string{bad3, bad2, bad1}, " ") ||
		strings.Contains(got, other) {
		t.Errorf("taken back %v", r.TakenBack)
	}
	same(t, "requirements", tree(t, filepath.Join(s.dir, "requirements")), valid)
	if s.read("shall.toml") != config || s.read("src/code") != "x" {
		t.Error("not restored as expected")
	}
	if got := s.git("log", "-1", "--format=%s"); got != "recover\n" {
		t.Errorf("subject %q", got)
	}
	if got := s.git("status", "--porcelain", "--", "shall.toml", "requirements"); got != "" {
		t.Errorf("status %q", got)
	}
	check()
	s.ok("check")
	s.ok("modify", a, "--status", "active", "-m", "m")
}

// Symbolic links must never lead recover to files outside of the repository.
func TestRecoverSymlinks(t *testing.T) {
	t.Parallel()
	for _, path := range []string{
		"requirements", "requirements/ID", "shall.toml", "shall.index", ".gitattributes",
	} {
		for _, committed := range []bool{false, true} {
			t.Run(path+map[bool]string{true: " committed"}[committed], func(t *testing.T) {
				s := initialized(t)
				a, _ := s.new("a")
				config := s.read("shall.toml")
				file := s.read(repo.RequirementPath(a))
				link := filepath.Join(s.dir, strings.Replace(path, "ID", a, 1))

				outside := t.TempDir()
				victim := filepath.Join(outside, "victim")
				// Holds files under the same names as the repository.
				for _, name := range []string{"victim", a + "/requirement.toml", "requirement.toml"} {
					full := filepath.Join(outside, name)
					os.MkdirAll(filepath.Dir(full), 0o777)
					if err := os.WriteFile(full, []byte("precious"), 0o666); err != nil {
						t.Fatal(err)
					}
				}
				want := tree(t, outside)
				target := outside
				if !strings.HasPrefix(path, "requirements") {
					target = victim
				}
				if err := os.RemoveAll(link); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, link); err != nil {
					t.Fatal(err)
				}
				args := []string{"recover", "--discard"}
				if committed {
					s.git("add", "-A")
					s.git("commit", "-qm", "link")
					args = []string{"recover"}
				}
				s.ok(args...)
				same(t, "outside", tree(t, outside), want)
				if s.read("shall.toml") != config || s.read(repo.RequirementPath(a)) != file {
					t.Error("not restored")
				}
				if info, err := os.Lstat(link); err != nil || info.Mode()&fs.ModeSymlink != 0 {
					t.Errorf("still a link: %v", err)
				}
				s.ok("check")
			})
		}
	}
}

func TestRecoverRefuses(t *testing.T) {
	t.Parallel()
	t.Run("repository that is not Shall", func(t *testing.T) {
		s := newSandbox(t)
		s.dir = t.TempDir()
		s.git("init", "-q")
		s.write("requirements/mine", "1")
		s.git("add", ".")
		s.git("commit", "-qm", "code")
		s.write("requirements/mine", "2")
		s.write("requirements/more", "3")
		before := tree(t, s.dir)
		s.fails("no commit holds a valid", "recover", "--discard")
		same(t, "unrelated repository", tree(t, s.dir), before)
	})
	t.Run("unknown spec-version", func(t *testing.T) {
		s := initialized(t)
		good := strings.TrimSpace(s.git("rev-parse", "HEAD"))
		config := s.read("shall.toml")
		s.write("shall.toml", "spec-version = \"9\"\n")
		s.fails("--discard", "recover")
		s.git("commit", "-qam", "future")
		s.fails("unknown spec-version", "list")
		// An old tool must not take back the work of a newer one.
		s.fails("unknown spec-version", "recover")
		s.fails("unknown spec-version", "recover", "--history", "--discard")
		// An earlier commit of an unknown version is skipped.
		s.write("shall.toml", config+"junk\n")
		s.git("commit", "-qam", "back, but broken")
		if r := s.json(ExitOK, "recover"); r.Restored != good || r.Commit == nil {
			t.Errorf("%+v", r)
		}
		if s.read("shall.toml") != config {
			t.Error("not restored")
		}
	})
	t.Run("nested repository is kept and named", func(t *testing.T) {
		s := initialized(t)
		s.new("a")
		s.write("requirements/nested/file", "mine")
		if out := s.git("init", "-q", "requirements/nested"); out != "" {
			t.Log(out)
		}
		code, _, errOut := s.run("recover", "--discard")
		if code != ExitFailed || !strings.Contains(errOut, "requirements/nested") {
			t.Errorf("%d %s", code, errOut)
		}
		if s.read("requirements/nested/file") != "mine" {
			t.Error("the nested repository was touched")
		}
	})
	t.Run("partner does not count", func(t *testing.T) {
		s := initialized(t)
		s.write("shall.toml", s.read("shall.toml")+
			"\n[[remote]]\nname = \"r\"\nurl = \"u\"\ncommit = \"abcd\"\n")
		s.git("commit", "-qam", "partner")
		if r := s.json(ExitOK, "recover"); r.Commit != nil {
			t.Errorf("%+v", r)
		}
	})
}

// The damage that only the index reveals.
func TestRecoverWhatTheIndexReveals(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	before, history := s.read(repo.RequirementPath(a)), s.read(repo.LogPath(a))
	s.ok("modify", a, "--status", "active", "-m", "m")
	s.new("b")
	good := strings.TrimSpace(s.git("rev-parse", "HEAD"))
	valid := tree(t, s.dir)

	damage := map[string]func(){
		"requirement deleted": func() { os.RemoveAll(filepath.Join(s.dir, "requirements", a)) },
		"log cut off": func() {
			s.write(repo.RequirementPath(a), before)
			s.write(repo.LogPath(a), history)
		},
		"index edited": func() {
			lines := strings.SplitAfter(s.read("shall.index"), "\n")
			s.write("shall.index", lines[0])
		},
	}
	for name, do := range damage {
		t.Run(name, func(t *testing.T) {
			s.t = t
			do()
			s.git("add", "-A")
			s.git("commit", "-qm", name)
			bad := strings.TrimSpace(s.git("rev-parse", "HEAD"))
			r := s.json(ExitFindings, "check")
			for _, f := range r.Errors {
				if f.Code != "index" {
					t.Errorf("finding %+v", f)
				}
			}
			s.fails("index", "new", "--text", "c", "-m", "m")

			// A dry run changes nothing and says the same.
			status := s.git("rev-parse", "HEAD") + s.git("status", "--porcelain")
			files := tree(t, s.dir)
			dry := s.json(ExitOK, "recover", "--dry-run")
			if dry.Commit != nil || len(dry.TakenBack) != 1 || dry.TakenBack[0] != bad {
				t.Errorf("dry run %+v", dry)
			}
			same(t, "dry run", tree(t, s.dir), files)
			if s.git("rev-parse", "HEAD")+s.git("status", "--porcelain") != status {
				t.Error("the dry run changed the repository")
			}
			got := s.json(ExitOK, "recover")
			if got.Commit == nil || got.Restored != dry.Restored || got.TakenBack[0] != bad {
				t.Errorf("recover %+v", got)
			}
			same(t, name, tree(t, s.dir), valid)
			s.ok("check")
		})
		if got := s.git("diff", good, "HEAD"); got != "" {
			t.Errorf("%s: %s", name, got)
		}
	}
}

func TestRecoverDryRunKeepsUncommitted(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	s.write("requirements/x", "x")
	s.write("shall.index", "junk")
	before := tree(t, s.dir)
	s.fails("--discard", "recover", "--dry-run")
	out := s.ok("recover", "--dry-run", "--discard")
	if !strings.Contains(out, "would be discarded: ?? requirements/x") {
		t.Errorf("output %q", out)
	}
	same(t, "dry run", tree(t, s.dir), before)
}
