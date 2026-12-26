package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/hgn/shall/internal/repo"
)

// at returns a sandbox for another directory, used by the same test.
func (s *sandbox) at(dir string) *sandbox {
	return &sandbox{t: s.t, dir: dir, env: map[string]string{}}
}

// team is a bare repository and two copies of it.
type team struct {
	hub  string
	a, b *sandbox
}

func newTeam(t *testing.T, setup ...func(*sandbox)) *team {
	t.Helper()
	a := initialized(t)
	for _, f := range setup {
		f(a)
	}
	hub := filepath.Join(filepath.Dir(a.dir), "hub.git")
	a.git("init", "-q", "--bare", "--initial-branch=other", hub)
	a.ok("sync", hub)
	b := a.at(filepath.Join(filepath.Dir(a.dir), "b"))
	a.at(filepath.Dir(a.dir)).ok("clone", hub, "b")
	return &team{hub, a, b}
}

func (s *sandbox) reset(t *testing.T) { s.t = t }

// frozen is everything a failed exchange must not change.
func (s *sandbox) frozen() string {
	s.t.Helper()
	var b strings.Builder
	b.WriteString(s.git("symbolic-ref", "HEAD") + s.git("rev-parse", "HEAD"))
	b.WriteString(s.git("ls-files", "--stage") + s.git("status", "--porcelain"))
	files := tree(s.t, s.dir)
	for _, name := range slices.Sorted(func(yield func(string) bool) {
		for n := range files {
			if !yield(n) {
				return
			}
		}
	}) {
		fmt.Fprintf(&b, "%s %q\n", name, files[name])
	}
	return b.String()
}

type syncReply struct {
	Commit    *string `json:"commit"`
	Received  int     `json:"received"`
	Sent      int     `json:"sent"`
	Conflicts []struct {
		ID           string
		Mine, Theirs map[string]any
	} `json:"conflicts"`
	Notices    []repo.Finding `json:"notices"`
	SyncNeeded *unsent        `json:"sync-needed"`
}

func (s *sandbox) sync(wantCode int, args ...string) syncReply {
	s.t.Helper()
	code, out, errOut := s.run(append(append([]string{"sync"}, args...), "--json")...)
	if code != wantCode {
		s.t.Fatalf("sync %q: exit %d, want %d\n%s%s", args, code, wantCode, out, errOut)
	}
	var r syncReply
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		s.t.Fatalf("sync: %v in %q", err, out)
	}
	return r
}

func (s *sandbox) field(id, name string) any {
	s.t.Helper()
	req := s.json(ExitOK, "show", id, "--full").Requirement
	if v, ok := req[name]; ok {
		return v
	}
	return req["content"].(map[string]any)[name]
}

// clean expects both copies to be equal and without any finding.
func (tm *team) clean(t *testing.T) {
	t.Helper()
	tm.a.sync(ExitOK)
	tm.b.sync(ExitOK)
	tm.a.sync(ExitOK)
	if a, b := tm.a.git("rev-parse", "HEAD"), tm.b.git("rev-parse", "HEAD"); a != b {
		t.Errorf("heads differ: %s %s", a, b)
	}
	for _, s := range []*sandbox{tm.a, tm.b} {
		s.ok("check")
		errs, notices, r := s.history(ExitOK)
		if errs != nil || slices.Contains(notices, "history-repaired") {
			t.Errorf("history: %v %v %+v", errs, notices, r.Notices)
		}
		if got := s.git("status", "--porcelain"); got != "" {
			t.Errorf("status %q", got)
		}
	}
}

// conflicted returns a team in which both sides changed n requirements.
func conflicted(t *testing.T, n int) (*team, []string) {
	t.Helper()
	var ids []string
	tm := newTeam(t, func(a *sandbox) {
		for i := range n {
			id, _ := a.new(fmt.Sprintf("requirement %d", i))
			ids = append(ids, id)
		}
	})
	for _, id := range ids {
		tm.a.ok("modify", id, "--text", "mine "+id[:4], "-m", "a changes")
		tm.b.ok("modify", id, "--status", "active", "-m", "b changes")
	}
	tm.b.ok("sync")
	return tm, ids
}

func TestSyncClean(t *testing.T) {
	t.Parallel()
	tm := newTeam(t)
	a, b := tm.a, tm.b
	a.new("from a")
	out := a.ok("new", "--text", "more", "-m", "m")
	if !strings.Contains(out, "2 changes not sent, run: shall sync") {
		t.Errorf("reminder: %q", out)
	}
	b.new("from b")
	if r := a.sync(ExitOK); r.Commit != nil || r.Sent != 2 || r.Received != 0 || r.SyncNeeded != nil {
		t.Errorf("first: %+v", r)
	}
	r := b.sync(ExitOK)
	if r.Commit == nil || r.Received != 2 || r.Sent != 2 {
		t.Errorf("merge: %+v", r)
	}
	if got := b.git("log", "-1", "--format=%s"); got != "sync\n" {
		t.Errorf("message %q", got)
	}
	// Only one side has changes now: no merge commit.
	head := b.head()
	if r := a.sync(ExitOK); r.Commit != nil || r.Received != 2 || a.head() != head {
		t.Errorf("fast forward: %+v", r)
	}
	if got := len(a.json(ExitOK, "check").Errors); got != 0 {
		t.Errorf("errors %d", got)
	}
	tm.clean(t)
	if out := a.ok("check"); strings.Contains(out, "sync") {
		t.Errorf("reminder without cause: %q", out)
	}
}

func TestSyncDecisions(t *testing.T) {
	t.Parallel()
	for _, side := range []string{"mine", "theirs"} {
		t.Run(side, func(t *testing.T) {
			t.Parallel()
			tm, ids := conflicted(t, 1)
			a, id := tm.a, ids[0]
			before := a.frozen()
			out := func() string { _, o, _ := a.run("sync"); return o }()
			for _, want := range []string{"conflict: " + id[:4], `mine    text  "mine`,
				`theirs  status  "active"`, "shall sync --theirs " + id[:4]} {
				if !strings.Contains(out, want) {
					t.Errorf("output lacks %q:\n%s", want, out)
				}
			}
			r := a.sync(ExitFindings)
			if len(r.Conflicts) != 1 || r.Conflicts[0].ID != id || r.Commit != nil ||
				r.Conflicts[0].Theirs["status"] != "active" ||
				r.Conflicts[0].Mine["backlinks"] != nil {
				t.Errorf("conflicts: %+v", r)
			}
			if after := a.frozen(); after != before {
				t.Error("a conflict changed the copy")
			}
			// Every other command keeps working.
			a.ok("list")
			a.fails("-m <message> is required", "sync", "--mine", id[:4])
			r = a.sync(ExitOK, "--"+side, id[:4], "-m", "settled")
			if r.Commit == nil || r.Received != 1 || r.Sent != 2 {
				t.Errorf("%+v", r)
			}
			status := a.field(id, "status")
			if want := map[string]string{"mine": "draft", "theirs": "active"}[side]; status != want {
				t.Errorf("status %v", status)
			}
			log := a.json(ExitOK, "show", id, "--log").Requirement["log"].([]any)
			last := log[len(log)-1].(map[string]any)
			if len(log) != 4 || len(last["prev"].([]any)) != 2 || last["message"] != "settled" {
				t.Errorf("log %v", log)
			}
			if got := a.git("log", "-1", "--format=%s %aI"); !strings.HasPrefix(got, "settled ") {
				t.Errorf("commit %q", got)
			}
			tm.clean(t)
		})
	}
}

func TestSyncSeveralConflicts(t *testing.T) {
	t.Parallel()
	tm, ids := conflicted(t, 2)
	a := tm.a
	before := a.frozen()
	r := a.sync(ExitFindings, "--mine", ids[0], "-m", "m")
	if len(r.Conflicts) != 2 {
		t.Errorf("%+v", r)
	}
	a.fails("there is no conflict", "sync", "--mine", "ffff", "-m", "m")
	a.fails("named twice", "sync", "--mine", ids[0], "--theirs", ids[0][:6], "-m", "m")
	a.fails("exactly one", "sync", "--mine", ids[0], "--theirs", ids[1], "--text", "x", "-m", "m")
	a.fails("exactly one conflict, there are 2", "sync", "--mine", ids[0], "--text", "x",
		"-m", "m")
	if a.frozen() != before {
		t.Error("changed")
	}
	a.sync(ExitOK, "--mine", ids[0], "--theirs", ids[1], "-m", "both")
	if got := a.field(ids[1], "status"); got != "active" {
		t.Errorf("status %v", got)
	}
	tm.clean(t)
}

func TestSyncFieldOptions(t *testing.T) {
	t.Parallel()
	tm, ids := conflicted(t, 1)
	a := tm.a
	a.sync(ExitFindings)
	a.fails("unknown status", "sync", "--mine", ids[0], "--status", "done", "-m", "m")
	a.fails("result of the merge would be invalid", "sync", "--mine", ids[0], "--labels", "no",
		"-m", "m")
	a.stdin = "combined\n"
	a.sync(ExitOK, "--mine", ids[0], "--text", "-", "--status", "active", "-m", "both")
	if text, status := a.field(ids[0], "text"), a.field(ids[0], "status"); text != "combined" ||
		status != "active" {
		t.Errorf("%v %v", text, status)
	}
	tm.clean(t)
}

func TestSyncStaleDecision(t *testing.T) {
	t.Parallel()
	tm, ids := conflicted(t, 1)
	a, b := tm.a, tm.b
	a.sync(ExitFindings)
	b.ok("modify", ids[0], "--text", "newer", "-m", "m")
	b.ok("sync")
	before := a.frozen()
	r := a.sync(ExitFindings, "--mine", ids[0], "-m", "m")
	if len(r.Conflicts) != 1 || r.Commit != nil || a.frozen() != before {
		t.Fatalf("%+v", r)
	}
	a.sync(ExitOK, "--mine", ids[0], "-m", "m")
	tm.clean(t)
}

// racer makes the origin change between the fetch and the push of s, once.
func (s *sandbox) racer(command string) {
	s.t.Helper()
	hook := filepath.Join(s.dir, ".git/hooks/pre-push")
	marker := filepath.Join(s.dir, ".git/raced")
	script := fmt.Sprintf("#!/bin/sh\n[ -e %q ] && exit 0\ntouch %q\n"+
		"unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE\n%s >/dev/null 2>&1\nexit 0\n",
		marker, marker, command)
	if err := os.WriteFile(hook, []byte(script), 0o777); err != nil {
		s.t.Fatal(err)
	}
}

func TestSyncPushRace(t *testing.T) {
	t.Parallel()
	tm := newTeam(t)
	a, b := tm.a, tm.b
	a.new("a")
	b.new("b")
	a.racer(fmt.Sprintf("git -C %q push %q main:main || git -C %q push %q master:master",
		b.dir, tm.hub, b.dir, tm.hub))
	r := a.sync(ExitOK)
	if r.Commit == nil || r.Received != 1 || r.Sent != 2 {
		t.Errorf("%+v", r)
	}
	if got := len(a.json(ExitOK, "check").Errors); got != 0 || len(tree(t, a.dir)) == 0 {
		t.Error("invalid")
	}
	// The first attempt left no trace in the history.
	if got := strings.TrimSpace(a.git("rev-list", "--count", "--merges", "HEAD")); got != "1" {
		t.Errorf("%s merges", got)
	}
	tm.clean(t)
}

func TestSyncPushRefused(t *testing.T) {
	t.Parallel()
	tm := newTeam(t)
	a, b := tm.a, tm.b
	a.new("a")
	b.new("b")
	b.ok("sync")
	hook := filepath.Join(tm.hub, "hooks/pre-receive")
	os.MkdirAll(filepath.Dir(hook), 0o777)
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexit 1\n"), 0o777); err != nil {
		t.Fatal(err)
	}
	code, _, errOut := a.run("sync")
	if code != ExitFailed || !strings.Contains(errOut, "merged, but not sent") {
		t.Fatalf("exit %d %s", code, errOut)
	}
	if out := a.ok("check"); !strings.Contains(out, "2 changes not sent") {
		t.Errorf("the merge is kept: %q", out)
	}
	os.Remove(hook)
	if r := a.sync(ExitOK); r.Sent != 2 {
		t.Errorf("%+v", r)
	}
}

func TestSyncInvalidResult(t *testing.T) {
	t.Parallel()
	var x, y string
	tm := newTeam(t, func(a *sandbox) {
		x, _ = a.new("x")
		y, _ = a.new("y")
	})
	a, b := tm.a, tm.b
	a.ok("link", x, "refines", y, "-m", "m")
	b.ok("link", y, "refines", x, "-m", "m")
	b.ok("sync")
	before := a.frozen()
	code, _, errOut := a.run("sync")
	if code != ExitFailed || !strings.Contains(errOut, "link-cycle") {
		t.Fatalf("exit %d %s", code, errOut)
	}
	if a.frozen() != before {
		t.Error("changed")
	}
}

func TestSyncDeclarations(t *testing.T) {
	t.Parallel()
	tm := newTeam(t, func(a *sandbox) {
		a.ok("label", "add", "hlr")
		a.ok("group", "add", "gui:left")
		a.ok("field", "add", "x-n", "--type", "integer", "--default", "0")
	})
	a, b := tm.a, tm.b
	// Removed on one side, used on the other.
	a.ok("label", "remove", "hlr")
	a.ok("group", "remove", "gui:left")
	a.ok("field", "remove", "x-n")
	a.ok("label", "add", "from-a")
	id, _ := b.new("uses them", "--labels", "hlr", "--group", "gui:left", "--x-n", "3")
	b.ok("label", "add", "from-b")
	b.ok("sync")
	a.ok("sync")
	for _, want := range []string{"hlr", "from-a", "from-b"} {
		if out := a.ok("label"); !strings.Contains(out, want) {
			t.Errorf("labels %q lack %s", out, want)
		}
	}
	if got := a.field(id, "x-n"); got != float64(3) {
		t.Errorf("x-n %v", got)
	}
	tm.clean(t)

	// Declared differently on both sides.
	a.ok("field", "add", "x-t", "--type", "string", "--default", "a")
	b.ok("field", "add", "x-t", "--type", "string", "--default", "b")
	b.ok("sync")
	before := a.frozen()
	code, _, errOut := a.run("sync")
	if code != ExitFailed || !strings.Contains(errOut, "field x-t is declared differently") {
		t.Fatalf("exit %d %s", code, errOut)
	}
	if a.frozen() != before {
		t.Error("changed")
	}
}

func TestSyncOtherFiles(t *testing.T) {
	t.Parallel()
	tm := newTeam(t)
	a, b := tm.a, tm.b
	for _, s := range []*sandbox{a, b} {
		s.write("README.md", s.dir)
		s.git("add", "README.md")
		s.git("commit", "-qm", "readme")
	}
	b.ok("sync")
	before := a.frozen()
	code, _, errOut := a.run("sync")
	if code != ExitFailed || !strings.Contains(errOut, "README.md") || a.frozen() != before {
		t.Fatalf("exit %d %s", code, errOut)
	}
}

func TestSyncDirtyFiles(t *testing.T) {
	t.Parallel()
	tm := newTeam(t)
	a, b := tm.a, tm.b
	b.write("notes", "from b")
	b.git("add", "notes")
	b.git("commit", "-qm", "notes")
	b.ok("sync")
	a.write("notes", "mine, not committed")
	a.new("a")
	before := a.frozen()
	code, _, errOut := a.run("sync")
	if code != ExitFailed || !strings.Contains(errOut, "in the way") || a.frozen() != before {
		t.Fatalf("exit %d %s", code, errOut)
	}
	a.write("shall.index", "junk")
	a.fails("uncommitted changes", "sync")
}

func TestSyncRewrittenOrigin(t *testing.T) {
	t.Parallel()
	tm := newTeam(t)
	a, b := tm.a, tm.b
	a.new("one")
	a.ok("sync")
	b.ok("sync")
	branch := strings.TrimSpace(a.git("branch", "--show-current"))
	a.git("push", "-qf", tm.hub, "HEAD~1:"+branch)
	b.new("local")
	before := b.frozen()
	for range 2 {
		b.fails("was rewritten", "sync")
	}
	b.fails("was rewritten", "plumbing", "fetch")
	// A plain git fetch does not hide it.
	b.git("fetch", "-q", "origin")
	b.fails("was rewritten", "sync")
	if b.frozen() != before {
		t.Error("changed")
	}
	b.fails("not an option", "plumbing", "fetch", "--accept-rewritten")
	if _, _, errOut := b.run("sync"); strings.Contains(errOut, "--") {
		t.Errorf("there is no way to accept it: %s", errOut)
	}
}

func TestSyncOrigins(t *testing.T) {
	t.Parallel()
	tm := newTeam(t)
	s := tm.a.at(filepath.Join(filepath.Dir(tm.a.dir), "c"))
	os.Mkdir(s.dir, 0o777)
	// The same message in the same second would give the same first commit.
	s.ok("init", "-m", "another one")
	s.fails("there is no origin", "sync")
	s.new("unrelated")
	before := s.frozen()
	s.fails("no commit in common", "sync", tm.hub)
	s.fails("fetch from", "sync", filepath.Join(s.dir, "nothing"))
	if s.frozen() != before {
		t.Error("changed")
	}
	if got := s.git("config", "--default", "", "--get", "remote.origin.url"); got != "\n" {
		t.Errorf("origin set after a failure: %q", got)
	}
	// Another address replaces the origin once it worked.
	other := filepath.Join(filepath.Dir(tm.a.dir), "second.git")
	tm.a.git("init", "-q", "--bare", other)
	tm.a.fails("fetch from", "sync", "../nowhere")
	tm.a.ok("sync", "../second.git")
	if got := strings.TrimSpace(tm.a.git("config", "remote.origin.url")); got != other {
		t.Errorf("origin %q", got)
	}
}

func TestParallelProcesses(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	other := filepath.Join(filepath.Dir(s.dir), "tree")
	s.ok("plumbing", "branch", "side", "--worktree", other)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Go(func() {
			cmd := exec.CommandContext(context.Background(), self, "new", "--text", "t", "-m", "m")
			cmd.Dir = []string{s.dir, other}[i%3/2]
			cmd.Env = append(os.Environ(), "SHALL_TEST_MAIN=1")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("%v: %s", err, out)
			}
		})
	}
	wg.Wait()
	n := len(s.json(ExitOK, "check").Errors)
	side := s.at(other)
	if got := s.commits() + side.commits(); n != 0 || got != 14 {
		t.Errorf("%d errors, %d commits", n, got)
	}
}

func TestHooks(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	plain := func(args ...string) error {
		return exec.Command("git", append([]string{"-C", s.dir}, args...)...).Run()
	}
	s.new("a") // shall's own commits pass
	s.write("README", "r")
	if plain("add", "README") != nil || plain("commit", "-qm", "readme") != nil {
		t.Error("a commit that leaves the requirements alone is rejected")
	}
	s.write("shall.toml", s.read("shall.toml")+"\n")
	if plain("commit", "-qam", "by hand") == nil {
		t.Error("a commit by hand passed")
	}
	plain("checkout", "-q", "shall.toml")
	plain("reset", "-q", "--hard")
	s.git("checkout", "-qb", "side")
	s.new("b")
	s.git("checkout", "-q", "-")
	s.new("c")
	head := s.head()
	if plain("merge", "-q", "--no-edit", "side") == nil || s.head() != head {
		t.Error("a merge by hand passed")
	}

	t.Run("existing hooks are kept", func(t *testing.T) {
		s := newSandbox(t)
		os.MkdirAll(s.dir, 0o777)
		s.git("init", "-q")
		hook := filepath.Join(s.dir, ".git/hooks/pre-commit")
		os.MkdirAll(filepath.Dir(hook), 0o777)
		os.WriteFile(hook, []byte("#!/bin/sh\nexit 0\n"), 0o777)
		code, _, errOut := s.run("init")
		if code != ExitOK || !strings.Contains(errOut, "existing pre-commit hook is kept") {
			t.Fatalf("exit %d %s", code, errOut)
		}
		if got := s.read(".git/hooks/pre-commit"); got != "#!/bin/sh\nexit 0\n" {
			t.Errorf("hook %q", got)
		}
	})
}

// typist answers the questions of a terminal. before runs when the answer is
// asked for.
type typist struct {
	answers []string
	before  map[int]func()
	given   int
	rest    []byte
}

func (ty *typist) Read(p []byte) (int, error) {
	if len(ty.rest) == 0 {
		if ty.given == len(ty.answers) {
			return 0, io.EOF
		}
		if f := ty.before[ty.given]; f != nil {
			f()
		}
		ty.rest = []byte(ty.answers[ty.given] + "\n")
		ty.given++
	}
	p[0], ty.rest = ty.rest[0], ty.rest[1:]
	return 1, nil
}

func (s *sandbox) terminal(ty *typist, args ...string) (code int, out string) {
	s.t.Helper()
	var b strings.Builder
	code = Run(context.Background(), Env{
		Dir: s.dir, Stdin: ty, Stdout: &b, Stderr: &b, Terminal: true, StdinTerminal: true,
		Getenv: func(k string) string { return s.env[k] },
	}, append([]string{"sync"}, args...))
	return code, b.String()
}

// editor sets the editor of the repository to a shell script, which finds the
// file in $f and the number of the call in $n.
func (s *sandbox) editor(script string) {
	s.t.Helper()
	path := filepath.Join(s.dir, ".git/editor")
	count := path + ".count"
	full := fmt.Sprintf("#!/bin/sh\nf=$1\necho x >>%q\nn=$(wc -l <%q)\n%s\n", count, count, script)
	if err := os.WriteFile(path, []byte(full), 0o777); err != nil {
		s.t.Fatal(err)
	}
	s.git("config", "core.editor", path)
}

const takeTheirs = `sed -i '/^<<<<<<< mine$/,/^=======$/d; /^>>>>>>> theirs$/d' "$f"`
const takeBoth = `sed -i '/^<<<<<<< mine$/d; /^=======$/d; /^>>>>>>> theirs$/d' "$f"`

func TestTerminal(t *testing.T) {
	t.Parallel()
	t.Run("mine and theirs", func(t *testing.T) {
		t.Parallel()
		tm, ids := conflicted(t, 2)
		code, out := tm.a.terminal(&typist{answers: []string{"x", "m", "", "first", "t", "second"}})
		if code != ExitOK || !strings.Contains(out, "conflict 2 of 2") ||
			strings.Count(out, "why? ") != 3 || !strings.Contains(out, "received 2, sent 3") {
			t.Fatalf("exit %d\n%s", code, out)
		}
		slices.Sort(ids)
		if a, b := tm.a.field(ids[0], "status"), tm.a.field(ids[1], "status"); a != "draft" ||
			b != "active" {
			t.Errorf("%v %v", a, b)
		}
		if got := tm.a.git("log", "-1", "--format=%B"); got != "first\nsecond\n\n" &&
			got != "first\nsecond\n" {
			t.Errorf("message %q", got)
		}
		tm.clean(t)
	})
	for name, answers := range map[string][]string{
		"quit":               {"q"},
		"quit at the second": {"m", "why", "q"},
		"end of input":       {"t"},
		"nothing to read":    {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tm, _ := conflicted(t, 2)
			before := tm.a.frozen()
			hub := tm.a.git("ls-remote", tm.hub)
			code, out := tm.a.terminal(&typist{answers: answers})
			if code != ExitFindings || !strings.Contains(out, "nothing changed") {
				t.Fatalf("exit %d\n%s", code, out)
			}
			if tm.a.frozen() != before || tm.a.git("ls-remote", tm.hub) != hub {
				t.Error("changed")
			}
		})
	}
	t.Run("message from -m", func(t *testing.T) {
		t.Parallel()
		tm, _ := conflicted(t, 1)
		code, out := tm.a.terminal(&typist{answers: []string{"m"}}, "-m", "given")
		if code != ExitOK || strings.Contains(out, "why?") {
			t.Fatalf("exit %d\n%s", code, out)
		}
	})
	t.Run("nobody to ask", func(t *testing.T) {
		t.Parallel()
		tm, _ := conflicted(t, 1)
		a := tm.a
		unasked := func(code int, out string) {
			t.Helper()
			if code != ExitFindings || strings.Contains(out, "[m]ine") ||
				!strings.Contains(out, "conflicts") && !strings.Contains(out, "decide with") {
				t.Errorf("exit %d\n%s", code, out)
			}
		}
		a.env["SHALL_AGENT"] = "bot"
		unasked(a.terminal(&typist{answers: []string{"m", "w"}}))
		delete(a.env, "SHALL_AGENT")
		unasked(a.terminal(&typist{answers: []string{"m", "w"}}, "--json"))
		code, out, _ := a.run("sync") // no terminal
		unasked(code, out)
	})
	t.Run("changed while waiting", func(t *testing.T) {
		t.Parallel()
		tm, ids := conflicted(t, 1)
		a := tm.a
		var head string
		code, out := a.terminal(&typist{answers: []string{"m", "why"}, before: map[int]func(){
			1: func() {
				// The lock is not held while waiting.
				a.ok("modify", ids[0], "--rationale", "meanwhile", "-m", "m")
				head = a.head()
			}}})
		if code != ExitFailed || !strings.Contains(out, "changed while you were deciding") ||
			a.head() != head {
			t.Fatalf("exit %d\n%s", code, out)
		}
	})
	t.Run("other change while waiting", func(t *testing.T) {
		t.Parallel()
		tm, _ := conflicted(t, 1)
		a := tm.a
		code, out := a.terminal(&typist{answers: []string{"m", "why"}, before: map[int]func(){
			1: func() { a.new("meanwhile") }}})
		if code != ExitOK {
			t.Fatalf("exit %d\n%s", code, out)
		}
		tm.clean(t)
	})
}

func TestEditor(t *testing.T) {
	t.Parallel()
	// Both sides change text and status, so that there is something to combine.
	edit := func(t *testing.T, script string, answers ...string) (*team, string, int, string) {
		t.Helper()
		tm, ids := conflicted(t, 1)
		tm.a.editor(script)
		code, out := tm.a.terminal(&typist{answers: answers})
		return tm, ids[0], code, out
	}
	t.Run("combination", func(t *testing.T) {
		t.Parallel()
		tm, id, code, out := edit(t, `cp "$f" "$0.seen"
sed -i '/^=== shall: text$/,/^>>>>>>> theirs$/c\=== shall: text\ncombined text' "$f"
`+takeTheirs, "e", "both")
		if code != ExitOK {
			t.Fatalf("exit %d\n%s", code, out)
		}
		seen := tm.a.read(".git/editor.seen")
		for _, want := range []string{"=== shall: text\n<<<<<<< mine\nmine ",
			"=== shall: status\n<<<<<<< mine\ndraft\n=======\nactive\n>>>>>>> theirs\n"} {
			if !strings.Contains(seen, want) {
				t.Errorf("file lacks %q:\n%s", want, seen)
			}
		}
		if text, status := tm.a.field(id, "text"), tm.a.field(id, "status"); text !=
			"combined text" || status != "active" {
			t.Errorf("%v %v", text, status)
		}
		tm.clean(t)
	})
	for name, first := range map[string]string{
		"marker left":   `:`,
		"editor fails":  `echo typed >>"$f"; exit 1`,
		"invalid value": takeBoth, // two lines are no status
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			second := takeTheirs
			if name == "invalid value" {
				second = `sed -i '/^draft$/d' "$f"; sed -i '/^=== shall: text$/{n;d}' "$f"`
			}
			if name == "editor fails" {
				second = `grep -q typed "$f" || exit 1; sed -i '/^typed$/d' "$f"; ` + takeTheirs
			}
			tm, id, code, out := edit(t,
				fmt.Sprintf("if [ $n = 1 ]; then %s; else %s; fi", first, second), "e", "e", "why")
			if code != ExitOK || strings.Count(out, "[m]ine") != 2 {
				t.Fatalf("exit %d\n%s", code, out)
			}
			if status := tm.a.field(id, "status"); status != "active" {
				t.Errorf("status %v", status)
			}
		})
	}
	t.Run("the file is kept after giving up", func(t *testing.T) {
		t.Parallel()
		tm, _ := conflicted(t, 1)
		tm.a.editor(`echo my-work >>"$f"`)
		before := tm.a.frozen()
		code, out := tm.a.terminal(&typist{answers: []string{"e", "q"}})
		_, path, ok := strings.Cut(out, "your edited text is kept in ")
		if code != ExitFindings || !ok || tm.a.frozen() != before {
			t.Fatalf("exit %d\n%s", code, out)
		}
		path, _, _ = strings.Cut(path, "\n")
		defer os.Remove(path)
		data, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(data), "my-work") ||
			strings.HasPrefix(path, tm.a.dir) {
			t.Errorf("%s: %v", path, err)
		}
	})
	t.Run("links and attachments", func(t *testing.T) {
		t.Parallel()
		var id, x, y string
		tm := newTeam(t, func(a *sandbox) {
			id, _ = a.new("r")
			x, _ = a.new("x")
			y, _ = a.new("y")
		})
		a, b := tm.a, tm.b
		a.write("../a.txt", "from a")
		b.write("../b.txt", "from b")
		a.ok("link", id, "refines", x, "-m", "m")
		a.ok("attach", id, "../a.txt", "--description", "of a", "-m", "m")
		b.ok("link", id, "depends-on", y, "-m", "m")
		b.ok("attach", id, "../b.txt", "--content", "--description", "of b", "-m", "m")
		b.ok("sync")
		// Keep both links, drop the attachment of a.
		a.editor(takeBoth + `; sed -i '/^a text/d; /^=== shall: text$/b' "$f"`)
		code, out := a.terminal(&typist{answers: []string{"e", "combined"}})
		if code != ExitOK {
			t.Fatalf("exit %d\n%s", code, out)
		}
		req := a.json(ExitOK, "show", id).Requirement
		if got := req["links"].([]any); len(got) != 2 {
			t.Errorf("links %v", got)
		}
		if got := req["attachment"].([]any); len(got) != 0 {
			t.Errorf("illustrations %v", got)
		}
		if got := req["content"].(map[string]any)["attachment"].([]any); len(got) != 1 {
			t.Errorf("binding %v", got)
		}
		tm.clean(t)
	})
}
