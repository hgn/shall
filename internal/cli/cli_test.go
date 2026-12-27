package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hgn/shall/internal/repo"
)

type sandbox struct {
	t     *testing.T
	dir   string
	env   map[string]string
	stdin string
}

// TestMain isolates Git from the user's configuration and from any repository
// the tests may be run from. It is done once, so that tests can run in parallel.
func TestMain(m *testing.M) {
	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE",
		"GIT_AUTHOR_DATE", "GIT_COMMITTER_DATE"} {
		os.Unsetenv(k)
	}
	// The test binary also serves as shall, for tests with real processes.
	if os.Getenv("SHALL_TEST_MAIN") != "" {
		dir, err := os.Getwd()
		if err != nil {
			panic(err)
		}
		os.Exit(Run(context.Background(), Env{Dir: dir, Stdin: os.Stdin, Stdout: os.Stdout,
			Stderr: os.Stderr, Getenv: os.Getenv}, os.Args[1:]))
	}
	// With -race, every process started by a test would else wait a second
	// before it exits.
	os.Setenv("GORACE", "atexit_sleep_ms=0")
	for _, k := range []string{"GIT_EDITOR", "VISUAL", "EDITOR", "SHALL_AGENT"} {
		os.Unsetenv(k)
	}
	// Everything temporary goes below one directory, also the files that a
	// failing dialog keeps.
	tmp, err := os.MkdirTemp("", "shall-test-")
	if err != nil {
		panic(err)
	}
	os.Setenv("TMPDIR", tmp)
	home := filepath.Join(tmp, "home")
	if err := os.Mkdir(home, 0o777); err != nil {
		panic(err)
	}
	for k, v := range map[string]string{
		"HOME": home, "XDG_CONFIG_HOME": home, "GIT_CONFIG_GLOBAL": os.DevNull,
		"GIT_CONFIG_NOSYSTEM": "1", "GIT_CEILING_DIRECTORIES": os.TempDir(),
		// Sample hooks of a template directory would only cost inodes.
		"GIT_TEMPLATE_DIR": "",
		"GIT_AUTHOR_NAME":  "Test", "GIT_AUTHOR_EMAIL": "test@example.org",
		"GIT_COMMITTER_NAME": "Test", "GIT_COMMITTER_EMAIL": "test@example.org",
	} {
		os.Setenv(k, v)
	}
	code := m.Run()
	os.RemoveAll(tmp)
	os.Exit(code)
}

func newSandbox(t *testing.T) *sandbox {
	t.Helper()
	return &sandbox{t: t, dir: filepath.Join(t.TempDir(), "repo"), env: map[string]string{}}
}

func initialized(t *testing.T) *sandbox {
	t.Helper()
	s := newSandbox(t)
	if err := os.Mkdir(s.dir, 0o777); err != nil {
		t.Fatal(err)
	}
	s.ok("init")
	return s
}

func (s *sandbox) run(args ...string) (code int, stdout, stderr string) {
	s.t.Helper()
	var out, errOut bytes.Buffer
	code = Run(context.Background(), Env{
		Dir: s.dir, Stdin: strings.NewReader(s.stdin), Stdout: &out, Stderr: &errOut,
		Getenv: func(k string) string { return s.env[k] },
	}, args)
	validate(s.t, args, code, out.String())
	return code, out.String(), errOut.String()
}

func (s *sandbox) ok(args ...string) string {
	s.t.Helper()
	code, out, errOut := s.run(args...)
	if code != ExitOK {
		s.t.Fatalf("shall %q: exit %d\n%s%s", args, code, out, errOut)
	}
	return out
}

// fails expects exit code 2, an unchanged repository and the given text.
func (s *sandbox) fails(want string, args ...string) {
	s.t.Helper()
	before := s.git("rev-parse", "HEAD") + s.git("status", "--porcelain")
	code, out, errOut := s.run(args...)
	if code != ExitFailed || !strings.Contains(errOut, want) {
		s.t.Errorf("shall %q: exit %d, want 2 and %q\n%s%s", args, code, want, out, errOut)
	}
	if after := s.git("rev-parse", "HEAD") + s.git("status", "--porcelain"); after != before {
		s.t.Errorf("shall %q changed the repository:\n%s", args, after)
	}
}

type reply struct {
	Commit      *string               `json:"commit"`
	Changed     []change              `json:"changed"`
	Notices     []repo.Finding        `json:"notices"`
	Errors      []repo.Finding        `json:"errors"`
	Requirement map[string]any        `json:"requirement"`
	Outdated    []outdatedView        `json:"outdated"`
	Current     any                   `json:"current"`
	Compared    map[string]string     `json:"compared-with"`
	Fields      map[string]repo.Field `json:"fields"`
	Attachment  map[string]any        `json:"attachment"`
	Restored    string                `json:"restored"`
	TakenBack   []string              `json:"taken-back"`
	Error       *struct {
		Message string
		Errors  []repo.Finding
	} `json:"error"`
}

func (s *sandbox) json(wantCode int, args ...string) reply {
	s.t.Helper()
	code, out, errOut := s.run(append(args, "--json")...)
	if code != wantCode {
		s.t.Fatalf("shall %q: exit %d, want %d\n%s%s", args, code, wantCode, out, errOut)
	}
	var r reply
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		s.t.Fatalf("shall %q: %v in %q", args, err, out)
	}
	return r
}

func (s *sandbox) new(text string, more ...string) (id, anchor string) {
	s.t.Helper()
	r := s.json(ExitOK, append([]string{"new", "--text", text, "-m", "add"}, more...)...)
	return r.Changed[0].ID, r.Changed[0].ID + ":" + r.Changed[0].To
}

func (s *sandbox) git(args ...string) string {
	s.t.Helper()
	// The tests change repositories behind the back of shall on purpose, which
	// the hooks would stop.
	out, err := exec.Command("git", append([]string{"-C", s.dir, "-c",
		"core.hooksPath=/dev/null"}, args...)...).CombinedOutput()
	if err != nil {
		s.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func (s *sandbox) commits() int {
	s.t.Helper()
	return strings.Count(s.git("log", "--format=%H"), "\n")
}

func (s *sandbox) write(path, content string) {
	s.t.Helper()
	full := filepath.Join(s.dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o777); err != nil {
		s.t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o666); err != nil {
		s.t.Fatal(err)
	}
}

func (s *sandbox) read(path string) string {
	s.t.Helper()
	b, err := os.ReadFile(filepath.Join(s.dir, path))
	if err != nil {
		s.t.Fatal(err)
	}
	return string(b)
}

func TestThermostat(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	frost, frostAnchor := s.new("Below 5 °C room temperature the heating turns on.")
	sensor, sensorAnchor := s.new("The sensor is accurate to 1 °C.")

	if out := s.ok("link", frost, "depends-on", sensor, "-m", "relies"); out != "" {
		t.Errorf("link printed %q", out)
	}
	// Drafts are not reported.
	if r := s.json(ExitOK, "outdated", frostAnchor, sensorAnchor); r.Current != 2.0 {
		t.Fatalf("outdated drafts: %+v", r)
	}
	r := s.json(ExitOK, "modify", frost,
		"--text", "Below 6 °C room temperature the heating turns on.", "--status=active",
		"-m", "margin")
	if len(r.Changed) != 1 || r.Changed[0].Status != "active" || len(r.Notices) != 0 {
		t.Fatalf("modify: %+v", r)
	}
	r = s.json(ExitOK, "modify", sensor, "--text", "The sensor is accurate to 2 °C.",
		"-m", "Cheaper part")
	if len(r.Notices) != 1 || r.Notices[0].Code != "affected" || r.Notices[0].IDs[0] != frost {
		t.Fatalf("notices: %+v", r.Notices)
	}
	// Adding a link that exists is no change.
	if r := s.json(ExitOK, "link", frost, "depends-on", sensor, "-m", "checked"); r.Commit != nil {
		t.Fatalf("link again: %+v", r)
	}
	if r := s.json(ExitOK, "check"); len(r.Errors) != 0 || len(r.Notices) != 0 {
		t.Fatalf("check: %+v", r)
	}
	if got := s.commits(); got != 6 {
		t.Errorf("%d commits, want one per write command", got)
	}
	if got := s.git("log", "-1", "--format=%s"); got != "Cheaper part\n" {
		t.Errorf("commit subject %q", got)
	}

	s.ok("modify", sensor, "--status", "retired", "-m", "gone")
	r = s.json(ExitFindings, "outdated", frostAnchor, sensorAnchor[:45])
	if len(r.Outdated) != 2 || r.Current != 0.0 || len(r.Compared["commit"]) != 40 /* sha1 */ {
		t.Fatalf("outdated: %+v", r)
	}
	if got := strings.Join(r.Outdated[0].Results, ","); got != "changed" {
		t.Errorf("frost: %s", got)
	}
	if got := strings.Join(*r.Outdated[0].Messages, ","); got != "margin" {
		t.Errorf("messages: %s", got)
	}
	if got := strings.Join(r.Outdated[1].Results, ","); got != "changed,ended" {
		t.Errorf("sensor: %s", got)
	}
	s.stdin = frostAnchor + "\n" + sensorAnchor + "\n"
	if out := s.ok("outdated", "--commit", strings.TrimSpace(s.git("rev-parse", "HEAD~3")), "-"); !strings.Contains(out, "2 of 2") {
		t.Errorf("outdated -: %q", out)
	}
	s.git("branch", "old", "HEAD~3")
	r = s.json(ExitFindings, "outdated", "--branch", "old", "ffffffff:ffff")
	if got := r.Outdated[0]; got.Results[0] != "unknown" || got.Anchor != "ffffffff:ffff" {
		t.Errorf("unknown: %+v", got)
	}
	s.fails("bare ID", "outdated", frost)

	old := s.json(ExitOK, "show", frostAnchor)
	if old.Current != false || !strings.Contains(
		old.Requirement["content"].(map[string]any)["text"].(string), "5 °C") {
		t.Errorf("show of an old anchor: %+v", old)
	}
	if r := s.json(ExitOK, "show", frost); r.Current != true {
		t.Errorf("current: %v", r.Current)
	}
	out := s.ok("show", sensor, "--log", "--versions")
	for _, want := range []string{"backlink: depends-on by " + frost[:8] + "\n", "Cheaper part", "1 °C"} {
		if !strings.Contains(out, want) {
			t.Errorf("show lacks %q:\n%s", want, out)
		}
	}
	if out := s.ok("diff", sensorAnchor, sensor); !strings.Contains(out, "- The sensor") ||
		!strings.Contains(out, "+ The sensor") {
		t.Errorf("diff:\n%s", out)
	}
}

func TestFailuresLeaveNoTrace(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, aAnchor := s.new("a")
	b, _ := s.new("b")
	c, _ := s.new("c")
	s.ok("link", a, "refines", b, "-m", "m")
	s.ok("link", b, "depends-on", c, "-m", "m")
	s.ok("modify", a, "--text", "a2", "-m", "m")

	s.fails("undeclared", "modify", a, "--labels", "hlr", "-m", "m")
	s.fails("undeclared", "modify", a, "--group", "gui", "-m", "m")
	s.fails("undeclared", "modify", a, "--x-team", "v", "-m", "m")
	s.fails("link-cycle", "link", c, "replaces", a, "-m", "m")
	s.fails("link-cycle", "link", a, "replaces", a, "-m", "m")
	s.fails("stale anchor", "modify", aAnchor[:45], "--status", "active", "-m", "m")
	s.fails("stale anchor", "link", aAnchor, "refines", c, "-m", "m")
	s.fails("stale anchor", "detach", aAnchor, "x", "-m", "m")
	s.fails("is an anchor", "link", c, "refines", aAnchor, "-m", "m")
	s.fails("is an anchor", "unlink", a, "refines", b+":0000", "-m", "m")
	s.fails("unknown requirement ID", "show", "zzzz")
	s.fails("too short", "show", a[:3])
	s.fails("unknown version", "show", a+":0000000")
	s.fails("is required", "modify", a, "--status", "active")
	s.fails("unknown status", "modify", a, "--status", "done", "-m", "m")
	s.fails("needs a value", "modify", a, "-m", "m", "--rationale")
	s.fails("only allowed together", "modify", a, "--formal", "x", "-m", "m")
	s.fails("only allowed together", "modify", a, "--formal", "", "--formal-language", "l",
		"-m", "m")
	s.fails("must not be empty", "modify", a, "--text", "  ", "-m", "m")
	s.fails("control character", "modify", a, "--rationale", "\x1b[31m", "-m", "m")
	s.fails("unknown option", "modify", a, "--id", "x", "-m", "m")
	s.fails("given twice", "modify", a, "--status", "active", "--status=draft", "-m", "m")
	s.fails("given twice", "show", a, "--log", "--log")
	s.fails("given twice", "modify", a, "-m", "m", "--message", "m")
	// The forms of the first prototype are gone.
	s.fails("usage:", "modify", a, "status", "active", "-m", "m")
	s.fails("usage:", "new", "--text", "t", "status", "active", "-m", "m")
	s.fails("unknown option", "list", "--label", "hlr")
	s.fails("not an option", "list", "--status", "active")
	s.stdin = "x"
	s.fails("only be read once", "modify", a, "--rationale", "-", "-m", "-")
	// Gone with shall sync, at least at the top level.
	for _, name := range []string{"apply", "branch", "merge", "resolve", "fetch", "push", "update"} {
		s.fails("unknown command", name)
	}
	if r := s.json(ExitFailed, "frobnicate"); r.Error == nil {
		t.Error("no error object")
	}
	r := s.json(ExitFailed, "link", c, "replaces", a, "-m", "m")
	if r.Error == nil || r.Error.Errors[0].Code != "link-cycle" || len(r.Error.Errors[0].IDs) != 3 {
		t.Errorf("error object: %+v", r.Error)
	}
}

func TestParallelWrites(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if code, out, errOut := s.run("new", "--text", "t", "-m", "m"); code != ExitOK {
				t.Errorf("exit %d: %s%s", code, out, errOut)
			}
		})
	}
	wg.Wait()
	if got := s.commits(); got != 5 {
		t.Errorf("%d commits, want 5", got)
	}
}

func TestDirtyAndPending(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")

	// Only shall.toml and requirements/ count, and nothing else is committed.
	s.write("README.md", "r")
	s.write("tracked", "1")
	s.git("add", "tracked")
	s.git("commit", "-qm", "tracked")
	s.write("tracked", "2")
	s.write("staged", "s")
	s.git("add", "staged")
	s.ok("modify", a, "--status", "active", "-m", "m")
	if got := s.git("status", "--porcelain"); got != "A  staged\n M tracked\n?? README.md\n" {
		t.Errorf("status %q", got)
	}
	if got := s.git("show", "--name-only", "--format=", "HEAD"); strings.Contains(got, "staged") {
		t.Errorf("committed %q", got)
	}

	s.write("requirements/stray", "x")
	s.fails("uncommitted changes", "modify", a, "--status", "draft", "-m", "m")
	os.Remove(filepath.Join(s.dir, "requirements/stray"))

	s.write(".git/MERGE_HEAD", s.git("rev-parse", "HEAD"))
	s.fails("pending", "modify", a, "--status", "draft", "-m", "m")
	s.fails("pending", "recover")
}

func (s *sandbox) refuseCommits() {
	s.t.Helper()
	s.write(".git/hooks/pre-commit", "#!/bin/sh\nexit 1\n")
	if err := os.Chmod(filepath.Join(s.dir, ".git/hooks/pre-commit"), 0o755); err != nil {
		s.t.Fatal(err)
	}
}

func TestFailedCommitIsRolledBack(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	s.write("mockup.png", "png")
	s.refuseCommits()
	// Changes a file, adds one in a new directory, and adds a whole requirement.
	s.fails("git commit", "modify", a, "--text", "b", "-m", "m")
	s.fails("git commit", "attach", a, "mockup.png", "--description", "d", "-m", "m")
	s.fails("git commit", "new", "--text", "c", "-m", "m")
	entries, err := os.ReadDir(filepath.Join(s.dir, "requirements", a))
	if err != nil || len(entries) != 2 {
		t.Errorf("leftovers: %v %v", entries, err)
	}
}

func TestNothingToChange(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	b, _ := s.new("b")
	s.ok("link", a, "refines", b, "-m", "m")
	s.ok("label", "add", "hlr")
	head := s.git("rev-parse", "HEAD")
	for _, args := range [][]string{
		{"modify", a, "--text", " a ", "--status", "draft", "--formal", "", "-m", "m"},
		{"link", a, "refines", b, "-m", "m"},
		{"label", "add", "hlr"},
		{"init"},
		{"recover"},
	} {
		code, out, errOut := s.run(append(args, "--json")...)
		if code != ExitOK || !strings.Contains(out, `"commit":null`) {
			t.Errorf("%v: %d %s%s", args, code, out, errOut)
		}
	}
	s.fails("there is no refines link", "unlink", b, "refines", a, "-m", "m")
	s.fails("there is no attachment", "detach", a, "nothing", "-m", "m")
	if s.git("rev-parse", "HEAD") != head {
		t.Error("a commit was made")
	}
}

func TestDeclarations(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	s.ok("group", "add", "gui:left")
	if got := s.git("log", "-1", "--format=%s"); got != "group add gui:left\n" {
		t.Errorf("default message %q", got)
	}
	s.ok("label", "add", "llr")
	s.ok("label", "add", "adr")
	s.ok("field", "add", "x-team", "--type", "string", "--default", "")
	if got := s.git("log", "-1", "--format=%s"); got !=
		"field add x-team --type string --default \"\"\n" {
		t.Errorf("default message %q", got)
	}
	a, _ := s.new("a", "--group", "gui:left", "--labels", "llr, adr")

	if out := s.ok("group"); out != "gui\ngui:left\n" {
		t.Errorf("group: %q", out)
	}
	s.fails("still needed", "group", "remove", "gui:left")
	s.fails("still needed", "group", "remove", "gui")
	s.fails("still needed", "label", "remove", "adr")
	s.fails("custom fields start with", "field", "add", "team", "--type", "string",
		"--default", "")
	s.fails("not an integer", "field", "add", "x-n", "--type", "integer", "--default", "1.5")

	for _, args := range [][]string{
		{"list", "--group", "gui"}, {"list", "--labels", "adr,llr"},
	} {
		if out := s.ok(args...); !strings.Contains(out, a[:4]) {
			t.Errorf("%v: %q", args, out)
		}
	}
	s.fails("not declared", "list", "--labels", "adr,nope")
	s.fails("not declared", "list", "--group", "nope")
	s.ok("modify", a, "--group", "", "--labels", "", "-m", "m")
	if out := s.ok("list", "--group", "gui"); !strings.HasSuffix(out, "\n0 requirements\n") {
		t.Errorf("list: %q", out)
	}
	// Old log entries do not keep a group or label alive.
	s.ok("group", "remove", "gui:left")
	s.ok("label", "remove", "adr")
	s.ok("check")
}

func TestFieldDeclaredLater(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, anchor := s.new("a")
	s.ok("field", "add", "x-safety", "--type", "boolean", "--default", "false", "--content")
	s.ok("field", "add", "x-rank", "--type", "integer", "--default", "-1")
	got := s.json(ExitOK, "show", a, "--full").Requirement
	if a+":"+got["version"].(string) != anchor || got["x-rank"] != -1.0 {
		t.Errorf("declaring fields changed the requirement: %v", got)
	}
	// Writing the default into a requirement that lacks the field is no change.
	if r := s.json(ExitOK, "modify", a, "--x-safety", "false", "--x-rank=-1",
		"-m", "m"); r.Commit != nil {
		t.Errorf("committed: %+v", r)
	}
	r := s.json(ExitOK, "modify", a, "--x-safety", "true", "--x-rank", "-5", "-m", "m")
	if r.Changed[0].To == *r.Changed[0].From {
		t.Error("a content field did not change the version")
	}
	s.ok("check")
}

func TestRetiredField(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	s.ok("field", "add", "x-unused", "--type", "string", "--default", "")
	s.ok("field", "remove", "x-unused")
	s.ok("field", "add", "x-team", "--type", "string", "--default", "")
	s.ok("field", "add", "x-safety", "--type", "boolean", "--default", "false", "--content")
	a, _ := s.new("a", "--x-team", "net", "--x-safety", "true")

	s.ok("field", "remove", "x-team")
	s.ok("field", "remove", "x-safety")
	fields := s.json(ExitOK, "field").Fields
	if len(fields) != 2 || !fields["x-team"].Retired || !fields["x-safety"].Retired {
		t.Fatalf("fields %+v", fields)
	}
	s.fails("is retired", "modify", a, "--x-team", "v", "-m", "m")
	s.fails("is retired", "new", "--text", "b", "--x-safety", "true", "-m", "m")
	got := s.json(ExitOK, "show", a).Requirement
	if _, ok := got["x-team"]; ok || got["content"].(map[string]any)["x-safety"] != true {
		t.Errorf("show: %v", got)
	}
	// Existing values stay, a new requirement gets none.
	s.ok("modify", a, "--status", "active", "-m", "m")
	b, _ := s.new("b")
	if file := s.read(repo.RequirementPath(b)); strings.Contains(file, "x-") {
		t.Errorf("new requirement has retired fields:\n%s", file)
	}
	s.ok("check")

	s.fails("another type or place", "field", "add", "x-team", "--type", "boolean",
		"--default", "true")
	s.fails("another type or place", "field", "add", "x-safety", "--type", "boolean",
		"--default", "false")
	s.fails("with the default", "field", "add", "x-team", "--type", "string", "--default", "none")
	s.ok("field", "add", "x-team", "--type", "string", "--default", "")
	if got := s.json(ExitOK, "show", a, "--full").Requirement["x-team"]; got != "net" {
		t.Errorf("revived value %v", got)
	}
	if got := s.json(ExitOK, "show", b, "--full").Requirement["x-team"]; got != "" {
		t.Errorf("revived default %v", got)
	}
	s.ok("modify", b, "--x-team", "v", "-m", "m")
	s.fails("with the default", "field", "add", "x-team", "--type", "string", "--default", "x")
}

func TestStdinAuthorAndAgent(t *testing.T) {
	s := initialized(t)
	s.env["SHALL_AGENT"] = "claude-code"
	t.Setenv("GIT_AUTHOR_DATE", "2026-12-25T19:00:00+01:00")
	s.stdin = "  line one\r\nline \"two\"\n\n"
	a, _ := s.new("-")
	got := s.json(ExitOK, "show", a, "--log").Requirement
	if text := got["content"].(map[string]any)["text"]; text != "line one\nline \"two\"" {
		t.Errorf("text %q", text)
	}
	entry := got["log"].([]any)[0].(map[string]any)
	if entry["agent"] != "claude-code" || entry["author"] != "Test <test@example.org>" ||
		entry["date"] != time.Date(2026, 12, 25, 18, 0, 0, 0, time.UTC).Format(repo.DateFormat) {
		t.Errorf("entry %v", entry)
	}
}

func TestTamperedLog(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	path := repo.LogPath(a)
	s.write(path, strings.Replace(s.read(path), `message = "add"`, `message = "forged"`, 1))
	r := s.json(ExitFindings, "check")
	if len(r.Errors) != 1 || r.Errors[0].Code != "log-hash" || r.Errors[0].IDs[0] != a {
		t.Fatalf("check: %+v", r.Errors)
	}
	s.git("commit", "-qam", "bypass")
	s.fails("log-hash", "modify", a, "--status", "active", "-m", "m")

	// A hand edit of a field must not be legalized by the next modify.
	s.git("revert", "--no-edit", "HEAD")
	path = repo.RequirementPath(a)
	s.write(path, strings.Replace(s.read(path), `status = "draft"`, `status = "active"`, 1))
	s.git("commit", "-qam", "bypass")
	s.fails("log-replay", "modify", a, "--status", "retired", "-m", "m")
}

func TestPartnerIsNotIgnored(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	s.write("shall.toml", s.read("shall.toml")+
		"\n[[remote]]\nname = \"r\"\nurl = \"u\"\ncommit = \"abcd\"\n")
	s.git("commit", "-qam", "partner")
	if r := s.json(ExitFindings, "check"); r.Errors[0].Code != "remote-missing" {
		t.Errorf("check: %+v", r.Errors)
	}
	if r := s.json(ExitOK, "show", a); len(r.Errors) != 1 || r.Errors[0].Code != "remote-missing" {
		t.Errorf("show: %+v", r.Errors)
	}
	// Writing is possible, the missing partner is only reported.
	r := s.json(ExitOK, "modify", a, "--status", "active", "-m", "m")
	if r.Commit == nil || len(r.Errors) != 1 || r.Errors[0].Code != "remote-missing" {
		t.Errorf("modify: %+v", r)
	}
	// A link that cannot be resolved because of it is refused.
	const unknown = "0123abcd-0000-4000-8000-000000000000"
	s.fails("missing", "link", a, "refines", unknown, "-m", "m")
	s.stdin = "link " + a + " refines " + unknown + "\n"
	s.fails("missing", "plumbing", "apply", "-m", "m")
}

func TestUnknownSpecVersion(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	s.write("shall.toml", "spec-version = \"9\"\n")
	s.git("commit", "-qam", "future")
	s.fails("unknown spec-version", "list")
	s.fails("unknown spec-version", "check")
}

func TestAmbiguousPrefix(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	ids := []string{"abcd0000-0000-4000-8000-000000000001", "abcd0000-0000-4000-8000-000000000002"}
	heads := map[string]string{}
	for _, id := range ids {
		r := &repo.Requirement{ID: id, Status: "draft", Group: []string{}, Labels: []string{},
			Content: map[string]any{"text": "t"}}
		r.Log = []repo.Entry{{Prev: []string{}, Version: r.Version(), Message: "m",
			Author: "A <a@example.org>", Date: time.Unix(0, 0).UTC(),
			Set: map[string]any{"status": "draft", "group": []any{}, "labels": []any{},
				"rationale": ""}}}
		r.Log[0].ID, _ = r.Log[0].Hash()
		s.write(repo.RequirementPath(id), string(repo.EncodeRequirement(r)))
		s.write(repo.LogPath(id), string(repo.AppendLog(nil, r.Log...)))
		heads[id] = r.Log[0].ID
	}
	s.write(repo.IndexFile, string(repo.EncodeIndex(heads)))
	s.git("add", ".")
	s.git("commit", "-qm", "two")
	s.fails("ambiguous requirement ID \"abcd\"", "show", "abcd")
	s.fails(ids[1], "outdated", "abcd0000:0000")
	if out := s.ok("list"); !strings.Contains(out, ids[0]+":") {
		t.Errorf("short IDs are not unique: %q", out)
	}
}

func TestInit(t *testing.T) {
	s := newSandbox(t)
	tmp := filepath.Dir(s.dir)
	s.dir = tmp
	s.ok("init", "a/b")
	s.dir = filepath.Join(tmp, "a/b")
	terms, err := repo.DefaultTerms()
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, term := range terms {
		paths = append(paths, repo.TermPath(term.Term)+"\n")
	}
	slices.Sort(paths)
	want := ".gitattributes\nshall.index\nshall.toml\n" + strings.Join(paths, "")
	if got := s.git("ls-files"); got != want {
		t.Errorf("files %q", got)
	}
	if got := s.read(".gitattributes"); got != "* -text\n" {
		t.Errorf(".gitattributes %q", got)
	}
	// Inside a Shall repository nothing happens, not even a directory.
	s.ok("init", "sub")
	if _, err := os.Stat(filepath.Join(s.dir, "sub")); err == nil {
		t.Error("a directory was made")
	}

	repository := func(t *testing.T) {
		t.Helper()
		s.dir = t.TempDir()
		s.git("init", "-q")
	}
	t.Run("repository with commits", func(t *testing.T) {
		repository(t)
		s.write("main.go", "x")
		s.git("add", ".")
		s.git("commit", "-qm", "code")
		s.fails("repository of its own", "init")
		s.fails("repository of its own", "init", "requirements-repo")
	})
	t.Run("repository without commits", func(t *testing.T) {
		repository(t)
		s.write("staged", "x")
		s.git("add", "staged")
		s.ok("init")
		if got := s.git("ls-tree", "--name-only", "HEAD"); got != ".gitattributes\nshall.index\nshall.toml\nterms\n" {
			t.Errorf("committed %q", got)
		}
		if got := s.git("status", "--porcelain"); got != "A  staged\n" {
			t.Errorf("status %q", got)
		}
	})
	t.Run("own attributes are extended", func(t *testing.T) {
		repository(t)
		s.write(".gitattributes", "*.png binary")
		s.ok("init")
		if got := s.read(".gitattributes"); got != "*.png binary\n* -text\n" {
			t.Errorf("attributes %q", got)
		}
		if got := s.git("status", "--porcelain"); got != "" {
			t.Errorf("status %q", got)
		}
	})
	t.Run("conflicting attributes", func(t *testing.T) {
		repository(t)
		s.write(".gitattributes", "* text=auto\n")
		if code, _, errOut := s.run("init"); code != ExitFailed ||
			!strings.Contains(errOut, "gitattributes") {
			t.Fatalf("exit %d %s", code, errOut)
		}
		if got := s.read(".gitattributes"); got != "* text=auto\n" {
			t.Errorf("rewritten: %q", got)
		}
	})
	t.Run("failed commit keeps staged attributes", func(t *testing.T) {
		repository(t)
		s.write(".gitattributes", "*.png binary\n")
		s.git("add", ".gitattributes")
		s.write(".gitattributes", "*.png binary\n*.jpg binary\n")
		s.write(".git/hooks/pre-commit", "#!/bin/sh\nexit 1\n")
		os.Chmod(filepath.Join(s.dir, ".git/hooks/pre-commit"), 0o755)
		if code, _, _ := s.run("init"); code != ExitFailed {
			t.Fatalf("exit %d", code)
		}
		if got := s.git("show", ":.gitattributes"); got != "*.png binary\n" {
			t.Errorf("index %q", got)
		}
		if got := s.read(".gitattributes"); got != "*.png binary\n*.jpg binary\n" {
			t.Errorf("file %q", got)
		}
		if got := s.git("status", "--porcelain"); got != "AM .gitattributes\n" {
			t.Errorf("status %q", got)
		}
	})
	t.Run("no identity", func(t *testing.T) {
		t.Setenv("GIT_AUTHOR_NAME", "")
		s.dir = t.TempDir()
		if code, _, _ := s.run("init", "new"); code != ExitFailed {
			t.Fatalf("exit %d", code)
		}
		if entries, _ := os.ReadDir(s.dir); len(entries) != 0 {
			t.Errorf("leftovers: %v", entries)
		}
	})
}

func TestUsage(t *testing.T) {
	t.Parallel()
	s := newSandbox(t)
	s.dir = filepath.Dir(s.dir)
	for _, args := range [][]string{{"--help"}, {"new", "-h"}} {
		if out := s.ok(args...); !strings.Contains(out, "usage:") {
			t.Errorf("%v: %q", args, out)
		}
	}
	if code, _, errOut := s.run(); code != ExitFailed || !strings.Contains(errOut, "usage:") {
		t.Errorf("no arguments: %d", code)
	}
	if code, _, errOut := s.run("list"); code != ExitFailed ||
		!strings.Contains(errOut, "not a Shall repository") {
		t.Errorf("outside: %d %q", code, errOut)
	}
}

func TestObjectFormats(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			s := newSandbox(t)
			// Neither the configuration nor the environment decides.
			other := map[string]string{"sha1": "sha256", "sha256": "sha1"}[format]
			global := filepath.Join(filepath.Dir(s.dir), "gitconfig")
			if err := os.WriteFile(global,
				[]byte("[init]\n\tdefaultObjectFormat = "+other+"\n"), 0o666); err != nil {
				t.Fatal(err)
			}
			t.Setenv("GIT_CONFIG_GLOBAL", global)
			t.Setenv("GIT_DEFAULT_HASH", other)
			if format == "sha1" {
				s.ok("init", s.dir)
			} else {
				s.ok("init", s.dir, "--object-format", format)
			}
			if got := s.git("rev-parse", "--show-object-format"); got != format+"\n" {
				t.Fatalf("object format %q", got)
			}
			s.fails("cannot be changed", "init", "--object-format", other)
			s.ok("init")

			// Everything that handles commit or blob IDs.
			length := map[string]int{"sha1": 40, "sha256": 64}[format]
			a, anchor := s.new("a")
			s.write("p.png", picture)
			s.ok("attach", a, "p.png", "--content", "--description", "d", "-m", "m")
			head := strings.TrimSpace(s.git("rev-parse", "HEAD"))
			r := s.json(ExitFindings, "outdated", anchor)
			if r.Compared["commit"] != head || len(head) != length {
				t.Errorf("compared with %q", r.Compared)
			}
			before := strings.TrimSpace(s.git("rev-parse", "HEAD~1"))
			s.ok("outdated", "--commit", before[:8], anchor)

			if err := os.RemoveAll(filepath.Join(s.dir, "requirements", a)); err != nil {
				t.Fatal(err)
			}
			s.git("commit", "-qam", "plain git")
			got := s.json(ExitOK, "recover")
			if got.Restored != head || got.Commit == nil || len(*got.Commit) != length {
				t.Errorf("recover: %+v", got)
			}
			s.ok("check")
			// Reading trees depends on the length of the IDs.
			s.history(ExitOK)
		})
	}
}

func TestVersion(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	// The version of the program is that of the build, which a test lacks.
	out := s.ok("--version")
	if !regexp.MustCompile(`^shall \S+\nspec-version ` + regexp.QuoteMeta(repo.SpecVersion) +
		`\n$`).MatchString(out) {
		t.Errorf("--version: %q", out)
	}
	if r := s.json(ExitFailed, "--version"); r.Error.Message != "shall --version prints text only" {
		t.Errorf("--json: %q", r.Error.Message)
	}
	s.fails("not an option of shall list", "list", "--version")
}
