package cli

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hgn/shall/internal/repo"
)

// forge changes the message of the first log entry, recomputes every hash after
// it and the index, and commits that with plain Git.
func (s *sandbox) forge(id string) {
	s.t.Helper()
	snap, err := repo.ReadDir(s.dir, repo.Files)
	if err != nil {
		s.t.Fatal(err)
	}
	r, _, _, err := repo.Load(snap, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	req := r.Requirements[id]
	req.Log[0].Message = "forged"
	renamed := map[string]string{}
	for i := range req.Log {
		e := &req.Log[i]
		for j, p := range e.Prev {
			if n, ok := renamed[p]; ok {
				e.Prev[j] = n
			}
		}
		h, err := e.Hash()
		if err != nil {
			s.t.Fatal(err)
		}
		renamed[e.ID], e.ID = h, h
	}
	s.write(repo.RequirementPath(id), string(repo.EncodeRequirement(req)))
	s.write(repo.LogPath(id), string(repo.AppendLog(nil, req.Log...)))
	s.write(repo.IndexFile, string(repo.EncodeIndex(r.Heads())))
	s.git("commit", "-qam", "forge")
}

// history runs check --history and returns the codes and concerned IDs.
func (s *sandbox) history(wantCode int) (errs, notices []string, r reply) {
	s.t.Helper()
	r = s.json(wantCode, "check", "--history")
	for _, f := range r.Errors {
		errs = append(errs, f.Code)
	}
	for _, f := range r.Notices {
		notices = append(notices, f.Code)
	}
	return errs, notices, r
}

func (s *sandbox) head() string {
	s.t.Helper()
	return strings.TrimSpace(s.git("rev-parse", "HEAD"))
}

func TestHistoryForgery(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	s.ok("modify", a, "--status", "active", "-m", "m")
	if errs, notices, _ := s.history(ExitOK); errs != nil || notices != nil {
		t.Fatalf("clean history: %v %v", errs, notices)
	}
	good := s.head()
	s.forge(a)
	s.ok("check")
	errs, _, r := s.history(ExitFindings)
	if !slices.Equal(errs, []string{"history"}) || r.Errors[0].IDs[0] != a ||
		!strings.Contains(r.Errors[0].Message, "lacks") {
		t.Fatalf("%v %+v", errs, r.Errors)
	}

	// A legitimate change on top does not make the forgery the reference.
	s.ok("modify", a, "--rationale", "later", "-m", "m")
	if errs, _, _ := s.history(ExitFindings); !slices.Equal(errs, []string{"history"}) {
		t.Fatalf("after a change: %v", errs)
	}
	// Without --history the repository is fine, so there is nothing to recover.
	if r := s.json(ExitOK, "recover"); r.Commit != nil {
		t.Fatalf("plain recover: %+v", r)
	}

	dry := s.json(ExitOK, "recover", "--history", "--dry-run")
	if dry.Commit != nil || dry.Restored != good || len(dry.TakenBack) != 2 {
		t.Fatalf("dry run: %+v", dry)
	}
	got := s.json(ExitOK, "recover", "--history")
	if got.Commit == nil || got.Restored != good {
		t.Fatalf("recover: %+v", got)
	}
	errs, notices, r := s.history(ExitOK)
	if errs != nil || !slices.Equal(notices, []string{"history-repaired"}) ||
		r.Notices[0].IDs[0] != a || !strings.HasPrefix(r.Notices[0].Message, "2 earlier commits") {
		t.Fatalf("after recover: %v %v %+v", errs, notices, r.Notices)
	}
	if r := s.json(ExitOK, "recover", "--history"); r.Commit != nil {
		t.Errorf("a sound head needs no commit: %+v", r)
	}
}

func TestHistoryOrdinaryRecover(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	s.write(repo.RequirementPath(a), "junk")
	s.git("commit", "-qam", "junk")
	// Nothing is missing, so the error of the file is all there is to say, see
	// nyvjwhxxthrrrvhg:7c6251d7db4ef55b2f1e2009c7ecf80baccc8f9ba8344dd82dd561ad0ae2837b
	errs, _, _ := s.history(ExitFindings)
	if !slices.Equal(errs, []string{"format"}) {
		t.Fatalf("%v", errs)
	}
	s.ok("recover")
	errs, notices, _ := s.history(ExitOK)
	if errs != nil || !slices.Equal(notices, []string{"history-repaired"}) {
		t.Errorf("%v %v", errs, notices)
	}
}

// A repaired commit is named with everything that its errors were about, see
// sjhzhjyxtqsvsspk:a6c391b95c08a7b59e9841c34168d68fe5ff56e1b3b4846960113e736eba8377
// and xhxnnmhwhmhmpthj:7ee35acd437bc42d69e094b13d8f4c1c0db04dbbc0058e1288cde94b7cd501c5
func TestHistoryRepairedNamesTheErrors(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	b, _ := s.new("b")
	s.addTerm("Unit", "u")
	junk := func(path string) {
		s.write(path, s.read(path)+"bogus = 1\n")
		s.git("commit", "-qam", "junk")
		s.git("revert", "--no-edit", "HEAD")
	}
	junk(repo.RequirementPath(b))
	junk(repo.RequirementPath(a))
	junk(repo.RequirementPath(a))
	junk(repo.TermPath("Unit"))
	errs, _, r := s.history(ExitOK)
	if errs != nil || len(r.Notices) != 1 || r.Notices[0].Code != "history-repaired" {
		t.Fatalf("%v %+v", errs, r.Notices)
	}
	n := r.Notices[0]
	if !slices.Equal(n.IDs, sorted(a, b)) || !slices.Equal(n.Terms, []string{"Unit"}) {
		t.Errorf("ids %v, terms %v", n.IDs, n.Terms)
	}
}

func TestHistoryMissingRequirement(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	b, _ := s.new("b")
	// Removed together with its line in the index, which plain check accepts.
	index := s.read(repo.IndexFile)
	var kept []string
	for _, l := range strings.SplitAfter(index, "\n") {
		if !strings.HasPrefix(l, a) {
			kept = append(kept, l)
		}
	}
	s.write(repo.IndexFile, strings.Join(kept, ""))
	if err := os.RemoveAll(filepath.Join(s.dir, "requirements", a)); err != nil {
		t.Fatal(err)
	}
	s.git("commit", "-qam", "delete")
	s.ok("check")
	_, _, r := s.history(ExitFindings)
	if len(r.Errors) != 1 || r.Errors[0].IDs[0] != a ||
		!strings.Contains(r.Errors[0].Message, "is missing") {
		t.Fatalf("%+v", r.Errors)
	}
	s.ok("recover", "--history")
	s.history(ExitOK)
	s.ok("show", a)
	s.ok("show", b)
}

func TestHistoryHandMadeMerge(t *testing.T) {
	t.Parallel()
	t.Run("one side of a requirement dropped", func(t *testing.T) {
		s := initialized(t)
		a, _ := s.new("a")
		s.git("branch", "-M", "main")
		s.git("checkout", "-qb", "side")
		s.ok("modify", a, "--status", "active", "-m", "side")
		s.git("checkout", "-q", "main")
		s.ok("modify", a, "--rationale", "main", "-m", "main")
		s.git("merge", "-q", "-s", "ours", "-m", "by hand", "side")
		s.ok("check")
		_, _, r := s.history(ExitFindings)
		if len(r.Errors) != 1 || r.Errors[0].Code != "history" || r.Errors[0].IDs[0] != a {
			t.Fatalf("%+v", r.Errors)
		}
		// Neither parent holds both, so there is nothing to return to.
		s.fails("have to be merged", "recover", "--history")
		s.fails("have to be merged", "recover", "--history", "--dry-run")
	})
	t.Run("different requirements", func(t *testing.T) {
		s := initialized(t)
		for _, text := range []string{"a", "b", "c"} {
			s.new(text)
		}
		var ids []string
		for _, l := range strings.Split(strings.TrimSpace(s.read(repo.IndexFile)), "\n") {
			ids = append(ids, strings.Fields(l)[0])
		}
		// The changed lines of the index are not adjacent, so Git merges them.
		s.git("branch", "-M", "main")
		s.git("checkout", "-qb", "side")
		s.ok("modify", ids[0], "--status", "active", "-m", "side")
		s.git("checkout", "-q", "main")
		s.ok("modify", ids[2], "--status", "active", "-m", "main")
		s.git("merge", "-q", "-m", "by hand", "side")
		errs, notices, _ := s.history(ExitOK)
		if errs != nil || notices != nil {
			t.Errorf("%v %v", errs, notices)
		}
	})
}

func TestHistoryShallow(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	s.forge(a)
	s.new("b")
	s.new("c")
	clone := filepath.Join(t.TempDir(), "clone")
	s.git("clone", "-q", "--depth", "2", "file://"+s.dir, clone)
	s.dir = clone
	// The forgery lies before the cut and cannot be seen.
	errs, notices, _ := s.history(ExitOK)
	if errs != nil || !slices.Equal(notices, []string{"history-incomplete"}) {
		t.Errorf("%v %v", errs, notices)
	}
	if out := s.ok("recover", "--history"); !strings.Contains(out, "history-incomplete") {
		t.Errorf("recover: %q", out)
	}
}

// Behind the cut lies what made the forged commits unsound.
func TestHistoryShallowAfterRecovery(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	s.forge(a)
	s.new("b")
	s.ok("recover", "--history")
	clone := filepath.Join(t.TempDir(), "clone")
	s.git("clone", "-q", "--depth", "2", "file://"+s.dir, clone)
	s.dir = clone
	head := s.head()
	_, notices, _ := s.history(ExitFindings)
	if !slices.Equal(notices, []string{"history-incomplete"}) {
		t.Errorf("notices %v", notices)
	}
	s.ok("recover", "--history", "--dry-run")
	s.fails("--unshallow", "recover", "--history")
	if s.head() != head {
		t.Error("a commit was made")
	}
}

func TestHistoryBeforeShall(t *testing.T) {
	t.Parallel()
	s := newSandbox(t)
	s.dir = t.TempDir()
	s.git("init", "-q")
	s.write("README.md", "r")
	s.git("add", ".")
	s.git("commit", "-qm", "earlier")
	s.write("shall.toml", "spec-version = \"0.1\"\n")
	s.write("shall.index", "")
	s.write(".gitattributes", "* -text\n")
	s.git("add", ".")
	s.git("commit", "-qm", "shall")
	if errs, notices, _ := s.history(ExitOK); errs != nil || notices != nil {
		t.Errorf("%v %v", errs, notices)
	}
}

func TestHistoryUnreadableRequirement(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	s.write(repo.RequirementPath(a), "junk")
	s.git("commit", "-qam", "junk")
	// The log is not missing, it only cannot be read, see
	// mngysqshypmtzvpg:
	// afb256d8806d5321c4dec8d69393e169402fbb7841810c6d33047a2764677761.
	_, _, r := s.history(ExitFindings)
	for _, f := range r.Errors {
		if strings.Contains(f.Message, "lacks") || strings.Contains(f.Message, "missing with") {
			t.Errorf("an unreadable requirement is not a missing one: %+v", r.Errors)
		}
	}
}

// However long the history is, it is read through one process.
func TestHistoryUsesFewProcesses(t *testing.T) {
	s := initialized(t)
	for range 8 {
		s.new("r")
	}
	trace := filepath.Join(t.TempDir(), "trace")
	t.Setenv("GIT_TRACE", trace)
	var out strings.Builder
	code := Run(context.Background(), Env{Dir: s.dir, Stdout: &out, Stderr: &out,
		Getenv: func(string) string { return "" }}, []string{"check", "--history"})
	t.Setenv("GIT_TRACE", "0")
	data, err := os.ReadFile(trace)
	if code != ExitOK || err != nil {
		t.Fatal(code, out.String(), err)
	}
	if got := strings.Count(string(data), "trace: built-in:"); got < 2 || got > 10 {
		t.Errorf("%d git processes:\n%s", got, data)
	}
}
