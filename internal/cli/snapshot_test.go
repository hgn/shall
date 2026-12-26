package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hgn/shall/internal/repo"
)

type diffReply struct {
	From     *string       `json:"from"`
	To       *string       `json:"to"`
	New      []string      `json:"new"`
	Missing  []string      `json:"missing"`
	Changed  []changedView `json:"changed"`
	Affected []struct {
		ID    string     `json:"id"`
		Links []linkView `json:"links"`
	} `json:"affected"`
	Errors []repo.Finding `json:"errors"`
}

func (s *sandbox) decode(v any, args ...string) {
	s.t.Helper()
	out := s.ok(append(args, "--json")...)
	if err := json.Unmarshal([]byte(out), v); err != nil {
		s.t.Fatalf("shall %q: %v in %q", args, err, out)
	}
}

func (s *sandbox) diff(args ...string) diffReply {
	s.t.Helper()
	var d diffReply
	s.decode(&d, append([]string{"diff"}, args...)...)
	return d
}

func (d diffReply) affected() []string {
	out := []string{}
	for _, a := range d.Affected {
		out = append(out, a.ID)
	}
	return out
}

func (d diffReply) changed() []string {
	out := []string{}
	for _, c := range d.Changed {
		out = append(out, c.ID)
	}
	return out
}

// snapshot takes one and returns the name of its directory.
func (s *sandbox) snapshot(name string) string {
	s.t.Helper()
	dir, got, ok := strings.Cut(strings.SplitN(s.ok("snapshot", "new", "--name", name),
		"\n", 2)[0], "  ")
	if !ok || got != name {
		s.t.Fatalf("snapshot new printed %q %q", dir, got)
	}
	return dir
}

func sorted(ids ...string) []string {
	slices.Sort(ids)
	return ids
}

func TestSnapshotStays(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	s.ok("group", "add", "gui:left")
	s.ok("label", "add", "hlr")
	a, _ := s.new("a", "--group", "gui", "--labels", "hlr", "--rationale", "why")
	b, _ := s.new("b")
	c, _ := s.new("c", "--status", "rejected")
	s.ok("link", a, "refines", b, "-m", "m")
	s.write("../one.txt", "one")
	s.write("../two.txt", "two")
	s.ok("attach", a, "../one.txt", "--description", "d", "-m", "m")
	s.ok("attach", a, "../one.txt", "--description", "d", "--content", "--name", "bound",
		"-m", "m")
	s.snapshot("v0")
	s.ok("modify", b, "--status", "active", "-m", "m")
	s.snapshot("v1")

	frozen := func() string {
		var out strings.Builder
		for _, args := range [][]string{
			{"list", "--snapshot", "v1", "--all", "--full"},
			{"list", "--snapshot", "v1", "--group", "gui", "--labels", "hlr"},
			{"show", a, "--snapshot", "v1", "--full"},
			{"show", b, "--snapshot", "v1", "--full"},
			{"show", c, "--snapshot", "v1"},
			{"show", a, "--snapshot", "v1", "--attachment", "one"},
			{"diff", "v0", "v1"},
		} {
			out.WriteString(s.ok(append(args, "--json")...))
			out.WriteString(s.ok(args...))
		}
		return out.String()
	}
	before := frozen()

	s.ok("modify", a, "--text", "a, changed", "--status", "active", "--group", "gui:left",
		"--labels", "", "--rationale", "other", "-m", "m")
	s.ok("unlink", a, "refines", b, "-m", "m")
	s.ok("link", b, "depends-on", a, "-m", "m")
	s.ok("attach", a, "../two.txt", "--name", "one", "--description", "new", "-m", "m")
	s.ok("detach", a, "bound", "-m", "m")
	s.ok("modify", c, "--status", "draft", "-m", "m")
	d, _ := s.new("d")
	s.ok("link", d, "refines", b, "-m", "m")
	// Declarations are not part of a snapshot, what it uses may be gone.
	s.ok("modify", a, "--group", "", "-m", "m")
	s.ok("group", "remove", "gui:left")
	s.ok("group", "remove", "gui")
	s.ok("label", "remove", "hlr")

	if after := frozen(); after != before {
		t.Errorf("the snapshot changed:\n%s\n---\n%s", before, after)
	}
	if ids, ended := listedIDs(t, s, "--snapshot", "v1"); !slices.Equal(sorted(ids...),
		sorted(a, b)) || ended != 1 {
		t.Errorf("list: %v, %d ended", ids, ended)
	}
	if ids, _ := listedIDs(t, s, "--snapshot", "v1", "--filter",
		`req.backlinks.exists(l, l.source == "`+a+`")`); !slices.Equal(ids, []string{b}) {
		t.Errorf("filter: %v", ids)
	}
	s.fails("did not exist at the snapshot", "show", d, "--snapshot", "v1")
	s.fails("unknown requirement ID", "show", "ffffffff", "--snapshot", "v1")
	s.fails("usage", "show", a+":0000", "--snapshot", "v1")
	s.fails("usage", "show", a, "--snapshot", "v1", "--log")
	s.fails("unknown snapshot", "show", a, "--snapshot", "v9")
	s.fails("is not declared", "list", "--snapshot", "v0", "--labels", "nope")

	// The attachment command in the notice leads to the bytes of then.
	r := s.json(ExitOK, "show", a, "--snapshot", "v1")
	if len(r.Notices) != 1 || !strings.Contains(r.Notices[0].Message,
		"show "+a+" --snapshot ") || s.ok("show", a, "--snapshot", "v1", "--attachment",
		"one") != "one" {
		t.Errorf("attachments: %+v", r.Notices)
	}

	diff := s.diff("v1")
	if diff.To != nil || diff.From == nil || !slices.Equal(diff.New, []string{d}) ||
		len(diff.Missing) != 0 || !slices.Equal(diff.changed(), sorted(a, b, c)) {
		t.Fatalf("diff: %+v", diff)
	}
	for _, change := range diff.Changed {
		want := map[string]string{
			a: "status group labels rationale attachment links",
			b: "links",
			c: "status",
		}[change.ID]
		if got := strings.Join(change.Fields, " "); got != want {
			t.Errorf("fields of %s: %q, want %q", change.ID[:4], got, want)
		}
		if (change.From != change.To) != (change.ID == a) {
			t.Errorf("versions of %s: %+v", change.ID[:4], change)
		}
	}
	if d := s.diff("v0", "v1"); !slices.Equal(d.changed(), []string{b}) || len(d.affected()) != 0 {
		t.Errorf("v0 v1: %+v", d)
	}
	if out := s.ok("diff", "v1", "v1"); out != "no differences\n" {
		t.Errorf("same: %q", out)
	}
	if d := s.diff("v1", "v0"); d.To == nil || len(d.New)+len(d.Missing) != 0 {
		t.Errorf("v1 v0: %+v", d)
	}
}

// The state at a snapshot comes from the log alone, merges included.
func TestSnapshotReplayMerge(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	x, _ := s.new("x")
	y, _ := s.new("y")
	a, _ := s.new("base")
	first := s.branch()
	s.ok("plumbing", "branch", "side")
	s.ok("modify", a, "--text", "side", "-m", "m")
	s.ok("link", a, "refines", y, "-m", "m")
	s.snapshot("on-side")
	s.ok("plumbing", "branch", first)
	s.ok("modify", a, "--status", "active", "--rationale", "main", "-m", "m")
	s.ok("link", a, "refines", x, "-m", "m")
	s.snapshot("on-main")
	states := func() map[string]string {
		out := map[string]string{}
		for _, name := range []string{"on-side", "on-main"} {
			out[name] = s.ok("show", a, "--snapshot", name, "--full", "--json")
		}
		return out
	}
	s.ok("plumbing", "branch", "side")
	side := s.ok("show", a, "--snapshot", "on-side", "--full", "--json")
	s.ok("plumbing", "branch", first)

	s.ok("plumbing", "merge", "side", "--theirs", a, "-m", "take side")
	s.snapshot("merged")
	got := states()
	if got["on-side"] != side {
		t.Errorf("on-side changed by the merge:\n%s\n%s", side, got["on-side"])
	}
	for _, want := range []string{`"text":"base"`, `"status":"active"`, `"rationale":"main"`,
		`"target":"` + x + `"`} {
		if !strings.Contains(got["on-main"], want) {
			t.Errorf("on-main lacks %s: %s", want, got["on-main"])
		}
	}
	merged := s.ok("show", a, "--snapshot", "merged", "--full", "--json")
	if !strings.Contains(merged, `"text":"side"`) || !strings.Contains(merged, y) ||
		strings.Contains(merged, x) || strings.Contains(merged, "main") {
		t.Errorf("merged: %s", merged)
	}
	if d := s.diff("merged"); len(d.Changed)+len(d.New)+len(d.Missing) != 0 {
		t.Errorf("merged and now: %+v", d)
	}
	s.ok("check")
	s.ok("check", "--history")
}

func TestAffected(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	b, _ := s.new("b")
	c, _ := s.new("c")
	old, _ := s.new("old")
	s.ok("link", b, "refines", a, "-m", "m")
	s.ok("link", c, "depends-on", b, "-m", "m")
	s.ok("link", old, "replaces", a, "-m", "m")
	s.snapshot("v1")

	affected := func(r reply) []string {
		out := []string{}
		for _, n := range r.Notices {
			if n.Code == "affected" {
				out = append(out, n.IDs...)
			}
		}
		return out
	}
	want := func(what string, got []string, ids ...string) {
		t.Helper()
		if !slices.Equal(sorted(got...), sorted(ids...)) {
			t.Errorf("%s: affected %v, want %v", what, got, ids)
		}
	}
	want("status", affected(s.json(ExitOK, "modify", a, "--status", "active", "-m", "m")))
	// Direct, not transitive, and not what only replaces it.
	want("text", affected(s.json(ExitOK, "modify", a, "--text", "a2", "-m", "m")), b)
	d := s.diff("v1")
	want("diff", d.affected(), b)
	if len(d.Affected) != 1 || d.Affected[0].Links[0] != (linkView{"refines", a}) {
		t.Errorf("links: %+v", d.Affected)
	}
	out := s.ok("diff", "v1")
	for _, line := range []string{"changed   " + a[:8] + "  (content, status)  a2\n",
		"affected  " + b[:8] + "  refines " + a[:8] + "\n"} {
		if !strings.Contains(out, line) {
			t.Errorf("diff lacks %q:\n%s", line, out)
		}
	}

	// b changes as well: it is not affected, what depends on it is.
	s.stdin = "modify " + a + " --text a3\nmodify " + b + " --text b2\n"
	want("apply", affected(s.json(ExitOK, "plumbing", "apply", "-m", "m")), c)
	s.stdin = ""
	d = s.diff("v1")
	want("changed and not affected", d.affected(), c)

	want("retired", affected(s.json(ExitOK, "modify", b, "--status", "retired", "-m", "m")), c)
	want("back", affected(s.json(ExitOK, "modify", b, "--status", "draft", "-m", "m")))
	out = s.ok("modify", a, "--text", "a4", "-m", "m")
	if !strings.Contains(out, "notice: "+b[:8]+"  affected  refines "+a[:8]+"\n") {
		t.Errorf("text: %q", out)
	}

	// Nobody has to look at what no longer applies. In diff, the status of the
	// second state counts.
	s.snapshot("v2")
	for _, status := range []string{"rejected", "retired"} {
		s.ok("modify", b, "--status", status, "-m", "m")
		want(status+" dependent", affected(s.json(ExitOK, "modify", a, "--text", status, "-m", "m")))
		// Not b any more, but what depends on b, which ended.
		want(status+" in diff", s.diff("v2").affected(), c)
	}
	s.snapshot("v3")
	s.ok("modify", b, "--status", "active", "-m", "m")
	want("active in the second state", s.diff("v3", "v2").affected(), b)
}

func TestDiffText(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	s.ok("group", "add", "gui")
	a, _ := s.new("one")
	s.snapshot("v1")
	s.ok("modify", a, "--text", "two", "-m", "m")
	for _, step := range []struct{ group, want string }{{"", "(content)"}, {"gui", "(content, group)"}} {
		if step.group != "" {
			s.ok("modify", a, "--group", step.group, "-m", "m")
		}
		if out := s.ok("diff", "v1"); out != "changed   "+a[:8]+"  "+step.want+"  two\n" {
			t.Errorf("%q", out)
		}
	}
	// The fields of JSON stay what differs outside of the content.
	if d := s.diff("v1"); !slices.Equal(d.Changed[0].Fields, []string{"group"}) {
		t.Errorf("fields %v", d.Changed[0].Fields)
	}
}

// An argument of diff is a complete snapshot name first, then an anchor, then a
// shortened snapshot ID.
func TestDiffArguments(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, anchor := s.new("a")
	s.snapshot("v1")
	// A name that is also a prefix of the requirement.
	s.snapshot(a[:8])
	if d := s.diff(a[:8], "v1"); d.From == nil {
		t.Errorf("%+v", d)
	}
	s.ok("diff", a[:8])
	s.ok("diff", anchor, a)
	s.ok("diff", a[:6], a)
	s.fails("two anchors, or", "diff", a)
	s.fails("two anchors, or", "diff", a[:6])
	s.fails("two anchors, or", "diff", anchor)
	s.fails("two anchors, or", "diff", "v1", a)
	s.fails("unknown snapshot", "diff", "v1", "nothing")
	s.fails("unknown requirement ID", "diff", a, "nothing")
}

func TestLinkOrder(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	b, _ := s.new("b")
	c, _ := s.new("c")
	s.ok("link", c, "replaces", a, "-m", "m")
	s.ok("link", c, "refines", b, "-m", "m")
	s.ok("link", c, "depends-on", a, "-m", "m")
	path := repo.RequirementPath(c)
	file := s.read(path)
	at := func(link string) int { return strings.Index(file, "type = \""+link+"\"") }
	if !(at("depends-on") < at("refines") && at("refines") < at("replaces")) {
		t.Fatalf("order:\n%s", file)
	}
	block := func(typ, target string) string {
		return "[[link]]\ntype = \"" + typ + "\"\ntarget = \"" + target + "\"\n"
	}
	first, second := block("depends-on", a), block("refines", b)
	swapped := strings.Replace(file, first+"\n"+second, second+"\n"+first, 1)
	if swapped == file {
		t.Fatalf("nothing swapped:\n%s", file)
	}
	s.write(path, swapped)
	r := s.json(ExitFindings, "check")
	if len(r.Errors) != 1 || r.Errors[0].Code != "format" ||
		!strings.Contains(r.Errors[0].Message, "sorted by type and target") {
		t.Errorf("%+v", r.Errors)
	}
}

func TestLinks(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, anchor := s.new("a")
	b, _ := s.new("b")
	s.fails("is an anchor", "link", b, "refines", anchor, "-m", "m")
	s.ok("link", b, "refines", a, "-m", "m")
	if r := s.json(ExitOK, "link", b, "refines", a[:8], "-m", "m"); r.Commit != nil {
		t.Errorf("again: %+v", r)
	}
	// The link holds whatever happens to the target.
	s.ok("modify", a, "--text", "a2", "-m", "m")
	if r := s.json(ExitOK, "check"); len(r.Notices)+len(r.Errors) != 0 {
		t.Errorf("check: %+v", r)
	}
	if got := s.read(repo.RequirementPath(b)) + s.read(repo.LogPath(b)); !strings.Contains(got,
		"target = \""+a+"\"\n") || !strings.Contains(got, "\"refines "+a+"\",\n") {
		t.Errorf("file:\n%s", got)
	}
	s.fails("is an anchor", "unlink", b, "refines", anchor, "-m", "m")
	s.ok("unlink", b, "refines", a, "-m", "m")
	s.fails("there is no refines link", "unlink", b, "refines", a, "-m", "m")
}

func TestSnapshotNew(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	// An empty repository can be frozen.
	var r struct {
		Commit   string       `json:"commit"`
		Snapshot snapshotView `json:"snapshot"`
	}
	s.env["SHALL_AGENT"] = "tester"
	s.decode(&r, "snapshot", "new", "--name", "empty", "--description", "Nothing yet.")
	got := r.Snapshot
	if got.Name != "empty" || got.Requirements != 0 || got.Agent != "tester" ||
		got.Description != "Nothing yet." || len(got.ID) != 64 || r.Commit != s.head() {
		t.Fatalf("%+v", r)
	}
	dir := got.Date[:10] + "-" + got.ID[:8]
	if s.read("snapshots/"+dir+"/refs.txt") != "" {
		t.Error("refs.txt is not empty")
	}
	if date := s.git("log", "-1", "--format=%at"); date != fmt.Sprintf("%d\n",
		must(time.Parse(repo.DateFormat, got.Date)).Unix()) {
		t.Errorf("date %s, commit %s", got.Date, date)
	}
	s.ok("check")
	s.ok("check", "--history")
	a, _ := s.new("a")
	if d := s.diff("empty"); !slices.Equal(d.New, []string{a}) {
		t.Errorf("%+v", d)
	}
	if d := s.diff(got.ID[:6], "empty"); len(d.New) != 0 {
		t.Errorf("%+v", d)
	}
	s.fails("did not exist", "show", a, "--snapshot", dir)

	s.fails("--name <name> is required", "snapshot", "new")
	s.fails("invalid snapshot name", "snapshot", "new", "--name", "")
	s.fails("invalid snapshot name", "snapshot", "new", "--name", "Release")
	s.fails("invalid snapshot name", "snapshot", "new", "--name", "a..b")
	s.fails("must not be empty", "snapshot", "new", "--name", "x", "--description", " ")
	s.fails("named \"empty\" already", "snapshot", "new", "--name", "empty")
	s.fails("usage", "snapshot", "drop")
	s.fails("takes no options", "snapshot", "--name", "x")
	s.fails("two anchors", "diff", a+":0000")
	// The same state again is fine.
	s.snapshot("one")
	s.snapshot("two")

	var list struct {
		Snapshots []snapshotView `json:"snapshots"`
	}
	s.decode(&list, "snapshot")
	if len(list.Snapshots) != 3 {
		t.Fatalf("%+v", list)
	}
	s.decode(&list, "list", "--all")
	if len(list.Snapshots) != 3 {
		t.Errorf("list --all: %+v", list)
	}
	for _, args := range [][]string{
		{"list"}, {"list", "--all", "--filter", "true"}, {"list", "--all", "--snapshot", "one"},
	} {
		if out := s.ok(append(args, "--json")...); strings.Contains(out, `"snapshots"`) {
			t.Errorf("%v lists snapshots", args)
		}
	}
	if out := s.ok("list", "--all"); !strings.Contains(out, "1 requirement\n\nSNAPSHOT") ||
		!strings.Contains(out, "Nothing yet.\n") || !strings.Contains(out, "3 snapshots\n") {
		t.Errorf("list --all:\n%s", out)
	}

	// The rules of write commands hold.
	s.write("shall.index", s.read("shall.index")+"\n")
	s.fails("uncommitted", "snapshot", "new", "--name", "three")
	s.git("checkout", "-q", "shall.index")
	s.write("snapshots/stray", "x")
	s.fails("uncommitted", "snapshot", "new", "--name", "three")
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func TestSnapshotOrder(t *testing.T) {
	s := initialized(t)
	for i, name := range []string{"second", "third", "first"} {
		t.Setenv("GIT_AUTHOR_DATE", []string{"2026-05-02T00:00:00Z", "2026-05-03T00:00:00Z",
			"2026-05-01T00:00:00Z"}[i])
		s.snapshot(name)
	}
	var list struct {
		Snapshots []snapshotView `json:"snapshots"`
	}
	s.decode(&list, "snapshot")
	var names []string
	for _, sn := range list.Snapshots {
		names = append(names, sn.Name)
	}
	if !slices.Equal(names, []string{"third", "second", "first"}) {
		t.Errorf("order %v", names)
	}
}

func TestSnapshotParallel(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	s.new("a")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	names := []string{"a", "b", "c", "d", "same", "same", "same"}
	codes := make([]int, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Go(func() {
			cmd := exec.Command(self, "snapshot", "new", "--name", name)
			cmd.Dir = s.dir
			cmd.Env = append(os.Environ(), "SHALL_TEST_MAIN=1")
			_ = cmd.Run()
			codes[i] = cmd.ProcessState.ExitCode()
		})
	}
	wg.Wait()
	failed := 0
	for i, code := range codes {
		if code != ExitOK {
			failed++
			if names[i] != "same" || code != ExitFailed {
				t.Errorf("%s: exit %d", names[i], code)
			}
		}
	}
	if failed != 2 {
		t.Errorf("%d failed", failed)
	}
	if n := strings.Count(s.ok("snapshot"), "\n"); n != 5+2 {
		t.Errorf("%d lines", n)
	}
	s.ok("check")
	s.ok("check", "--history")
}

func TestSnapshotPartners(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	router := s.product("router")
	g, _ := router.new("goal")
	other, _ := router.new("other goal")
	s.ok("remote", "add", "router", router.dir)
	a, _ := s.new("a")
	s.ok("link", a, "refines", g, "-m", "m")
	s.snapshot("v1")
	then := s.ok("show", g, "--snapshot", "v1", "--full", "--json")
	listed := s.ok("list", "--snapshot", "v1", "--full", "--json")
	stays := func(what string) {
		t.Helper()
		if now := s.ok("list", "--snapshot", "v1", "--full", "--json"); now != listed {
			t.Errorf("%s:\n%s\n%s", what, listed, now)
		}
	}

	router.ok("modify", g, "--text", "new goal", "-m", "m")
	router.ok("modify", other, "--text", "new other goal", "-m", "m")
	r := s.json(ExitOK, "remote", "update", "router")
	if len(r.Notices) != 1 || r.Notices[0].Code != "affected" || r.Notices[0].IDs[0] != a {
		t.Errorf("update: %+v", r.Notices)
	}
	if now := s.ok("show", g, "--snapshot", "v1", "--full", "--json"); now != then {
		t.Errorf("partner state:\n%s\n%s", then, now)
	}
	stays("partner moved on")
	// The cause is at the partner, whose own differences are not listed.
	d := s.diff("v1")
	if len(d.Changed)+len(d.New)+len(d.Missing) != 0 || !slices.Equal(d.affected(), []string{a}) {
		t.Errorf("diff: %+v", d)
	}
	s.snapshot("v2")
	if d := s.diff("v1", "v2"); !slices.Equal(d.affected(), []string{a}) {
		t.Errorf("v1 v2: %+v", d)
	}
	// What is current now was not there then.
	now := g + ":" + s.json(ExitOK, "show", g).Requirement["version"].(string)
	out := s.json(ExitFindings, "outdated", "--against", "v1", now)
	if len(out.Compared) != 64 || out.Outdated[0].Results[0] != "unknown" {
		t.Errorf("outdated: %+v", out)
	}

	// The partner goes, a clone still gets what the snapshots name.
	s.ok("unlink", a, "refines", g, "-m", "m")
	s.ok("remote", "remove", "router")
	if now := s.ok("show", g, "--snapshot", "v1", "--full", "--json"); now != then {
		t.Errorf("after remove:\n%s\n%s", then, now)
	}
	stays("partner removed")
	hub := filepath.Join(filepath.Dir(s.dir), "hub.git")
	s.git("init", "-q", "--bare", hub)
	s.ok("sync", hub)
	s.at(filepath.Dir(s.dir)).ok("clone", hub, "copy")
	c := s.at(filepath.Join(filepath.Dir(s.dir), "copy"))
	if now := c.ok("show", g, "--snapshot", "v1", "--full", "--json"); now != then {
		t.Errorf("clone:\n%s\n%s", then, now)
	}

	// Not there: reported, and the command succeeds.
	if err := os.RemoveAll(filepath.Join(c.dir, ".git/shall/partners")); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"list", "--snapshot", "v1"}, {"diff", "v1"}, {"show", a, "--snapshot", "v1"},
	} {
		errs, _ := codes(c.json(ExitOK, args...))
		if !slices.Equal(errs, []string{"remote-missing"}) {
			t.Errorf("%v: %v", args, errs)
		}
	}
	// The check of the current state does not need it.
	c.ok("check")
}

func TestSnapshotSync(t *testing.T) {
	t.Parallel()
	tm := newTeam(t, func(a *sandbox) { a.new("a") })
	a, b := tm.a, tm.b
	first := a.snapshot("release")
	b.new("b")
	second := b.snapshot("release")
	a.sync(ExitOK)
	r := b.sync(ExitOK)
	if len(r.Notices) != 1 || r.Notices[0].Code != "snapshot-name" {
		t.Errorf("sync: %+v", r.Notices)
	}
	if _, n := codes(b.json(ExitOK, "check")); !slices.Equal(n, []string{"snapshot-name"}) {
		t.Errorf("check: %v", n)
	}
	b.fails("ambiguous snapshot name", "show", "ffff", "--snapshot", "release")
	b.fails(first, "diff", "release")
	b.fails(second, "diff", "release")
	b.ok("diff", first, second)
	if r := a.sync(ExitOK); r.Commit != nil {
		t.Errorf("fast forward: %+v", r)
	}
	tm.clean(t)
}

func TestSnapshotTampered(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	s.new("a")
	dir := s.snapshot("v1")
	meta := "snapshots/" + dir + "/meta.toml"
	refs := "snapshots/" + dir + "/refs.txt"
	original := s.read(meta)
	good := s.head()

	// Changed: an error of its own.
	s.write(meta, original+"description = \"forged\"\n")
	s.fails("uncommitted", "snapshot", "new", "--name", "v2")
	if errs, _ := codes(s.json(ExitFindings, "check")); !slices.Equal(errs,
		[]string{"snapshot-hash"}) {
		t.Errorf("changed: %v", errs)
	}
	s.ok("recover", "--discard")
	s.git("commit", "-q", "--allow-empty", "-m", "x")
	s.write(refs, "")
	s.git("commit", "-qam", "empty the refs")
	s.fails("invalid", "snapshot", "new", "--name", "v2")
	if r := s.json(ExitOK, "recover"); r.Commit == nil || s.read(refs) == "" {
		t.Errorf("recover: %+v", r)
	}
	s.ok("check")

	// Deleted and forged consistently: only the history tells.
	forge := func() {
		t.Helper()
		snap := must(repo.ReadDir(s.dir))
		r, _, _, err := repo.Load(snap, nil)
		if err != nil {
			t.Fatal(err)
		}
		sn := *r.Snapshots[0]
		sn.Description = "forged"
		files, err := sn.Seal([]byte(s.read(refs)),
			[]byte(s.read(path.Join("snapshots", dir, "shall.toml"))))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(filepath.Join(s.dir, "snapshots", dir)); err != nil {
			t.Fatal(err)
		}
		for p, data := range files {
			s.write(p, string(data))
		}
	}
	remove := func() {
		t.Helper()
		if err := os.RemoveAll(filepath.Join(s.dir, "snapshots", dir)); err != nil {
			t.Fatal(err)
		}
	}
	for _, damage := range []func(){remove, forge} {
		damage()
		s.git("add", "-A")
		s.git("commit", "-qm", "damage")
		s.ok("check")
		errs, _, r := s.history(ExitFindings)
		if !slices.Equal(errs, []string{"history"}) ||
			!strings.Contains(r.Errors[0].Message, "snapshot "+dir) {
			t.Errorf("history: %+v", r.Errors)
		}
		if r := s.json(ExitOK, "recover"); r.Commit != nil {
			t.Errorf("plain recover: %+v", r)
		}
		s.ok("recover", "--history")
		if s.read(meta) != original {
			t.Error("not restored")
		}
		if n := strings.Count(s.ok("snapshot"), "\n"); n != 3 {
			t.Errorf("%d lines:\n%s", n, s.ok("snapshot"))
		}
		s.history(ExitOK)
	}
	if good == s.head() {
		t.Error("nothing happened")
	}
}

func TestSnapshotForgedAtOrigin(t *testing.T) {
	t.Parallel()
	tm := newTeam(t, func(a *sandbox) {
		a.new("a")
		a.snapshot("v1")
	})
	a, b := tm.a, tm.b
	if err := os.RemoveAll(filepath.Join(a.dir, "snapshots")); err != nil {
		t.Fatal(err)
	}
	a.git("commit", "-qam", "remove")
	a.git("push", "-q", "origin", "HEAD")
	before := b.frozen()
	b.fails("is not sound", "sync")
	if b.frozen() != before {
		t.Error("something was taken over")
	}
}

// sync fetches the partner commits that snapshots name, of partners that are
// gone too.
func TestSnapshotPartnersSync(t *testing.T) {
	t.Parallel()
	tm := newTeam(t)
	a, b := tm.a, tm.b
	router := a.product("router")
	g, _ := router.new("goal")
	a.ok("remote", "add", "router", router.dir)
	a.snapshot("v1")
	a.ok("remote", "remove", "router")
	a.sync(ExitOK)
	b.sync(ExitOK)
	r := b.json(ExitOK, "show", g, "--snapshot", "v1")
	if len(r.Errors) != 0 {
		t.Errorf("%+v", r.Errors)
	}
}

// While a partner is missing, unknown link targets pass the checks. No command
// may use that to lose a target.
func TestLostTargets(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"update", "merge"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			s := initialized(t)
			deep := s.product("deep")
			d, _ := deep.new("deep goal")
			router := s.product("router")
			router.ok("remote", "add", "deep", deep.dir)
			idle := s.product("idle")
			idle.new("idle goal")
			s.ok("remote", "add", "router", router.dir)
			s.ok("remote", "add", "idle", idle.dir)
			a, _ := s.new("a")
			first := s.branch()
			// The partner drops the partner that holds the target.
			router.ok("remote", "remove", "deep")
			forget := func() {
				t.Helper()
				if err := os.Rename(idle.dir, idle.dir+".gone"); err != nil {
					t.Fatal(err)
				}
				if err := os.RemoveAll(filepath.Join(s.dir, ".git/shall/partners")); err != nil {
					t.Fatal(err)
				}
				hub := filepath.Join(filepath.Dir(s.dir), "hub.git")
				s.git("init", "-q", "--bare", hub)
				s.run("sync", hub)
			}
			if how == "update" {
				s.ok("link", a, "refines", d, "-m", "m")
				forget()
				s.fails("would be lost", "remote", "update", "router")
				return
			}
			s.ok("plumbing", "branch", "side")
			s.ok("remote", "update", "router")
			s.ok("plumbing", "branch", first)
			s.ok("link", a, "refines", d, "-m", "m")
			forget()
			s.fails("would be lost", "plumbing", "merge", "side")
		})
	}
}
