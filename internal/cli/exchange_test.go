package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hgn/shall/internal/repo"
)

func TestRequirementShape(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	s.ok("group", "add", "gui")
	s.ok("field", "add", "x-n", "--type", "integer", "--default", "0")
	s.ok("field", "add", "x-s", "--type", "string", "--default", "")
	plain, _ := s.new("plain")
	full, anchor := s.new("full", "--group", "gui", "--rationale", "why", "--x-n", "3")
	s.ok("link", plain, "refines", full, "-m", "m")

	keys := func(o map[string]any) string {
		var out []string
		for k := range o {
			out = append(out, k)
		}
		slices.Sort(out)
		return strings.Join(out, " ")
	}
	omitted := func(o map[string]any) string {
		var out []string
		for _, k := range o["omitted"].([]any) {
			out = append(out, k.(string))
		}
		return strings.Join(out, " ")
	}
	for _, c := range []struct {
		name          string
		args          []string
		keys, omitted string
	}{
		{"short", []string{"show", full},
			"attachment content group id labels links modified omitted status version",
			"backlinks log rationale x-n"},
		{"all", []string{"show", full, "--full"},
			"attachment backlinks content group id labels links modified omitted rationale " +
				"status version x-n x-s",
			"log"},
		{"nothing to say", []string{"show", plain},
			"attachment content group id labels links modified omitted status version", "log"},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := s.at(s.dir)
			s.t = t
			o := s.json(ExitOK, c.args...).Requirement
			if keys(o) != c.keys || omitted(o) != c.omitted {
				t.Errorf("keys %q omitted %q", keys(o), omitted(o))
			}
		})
	}

	// list leaves out more.
	out := s.ok("list", "--json")
	if strings.Contains(out, `"links":`) || strings.Contains(out, `"attachment":`) ||
		!strings.Contains(out, `"omitted":["links","log"]`) {
		t.Errorf("list: %s", out)
	}
	if out := s.ok("list", "--full", "--json"); !strings.Contains(out, `"links":[{`) ||
		strings.Contains(out, `"log":`) {
		t.Errorf("list --full: %s", out)
	}
	s.ok("modify", full, "--text", "full again", "-m", "m")
	o := s.json(ExitOK, "show", anchor).Requirement
	// Sorted, see 390be0ce-b420-4807-b6b8-dcbd7b8d0cd5:
	// e5c08b2f13ed1596041c1a38205bfb6bd98b060208b173bfcb52e69250627b3a.
	if omitted(o) != "backlinks log rationale versions x-n" {
		t.Errorf("omitted %q", omitted(o))
	}
}

func TestViewAttachments(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	if r := s.json(ExitOK, "show", a); r.Notices != nil {
		t.Fatalf("%+v", r.Notices)
	}
	s.write("../mockup.png", "outer bytes")
	s.write("../b.bin", "binding bytes")
	s.ok("attach", a, "../mockup.png", "--description", "d", "-m", "m")
	s.ok("attach", a, "../b.bin", "--name", "b-2", "--type", "image/jpeg", "--content",
		"--description", "d", "-m", "m")

	r := s.json(ExitOK, "show", a)
	if len(r.Notices) != 1 || r.Notices[0].Code != "view-attachments" ||
		!slices.Equal(r.Notices[0].IDs, []string{a}) {
		t.Fatalf("%+v", r.Notices)
	}
	lines := strings.Split(r.Notices[0].Message, "\n")[1:]
	if len(lines) != 2 {
		t.Fatalf("%q", r.Notices[0].Message)
	}
	// The commands work in a shell as they are given.
	out := t.TempDir()
	for i, want := range []struct{ file, data string }{
		{a[:8] + "-b-2.jpg", "binding bytes"},
		{a[:8] + "-mockup.png", "outer bytes"},
	} {
		_, command, ok := strings.Cut(lines[i], ": shall ")
		if !ok || strings.Contains(command, "--json") {
			t.Fatalf("%q", lines[i])
		}
		script := `shall() { SHALL_TEST_MAIN=1 "$EXE" "$@"; }; cd "$REPO" && shall ` +
			strings.Replace(command, "> ", `> "$OUT"/`, 1)
		sh := exec.Command("sh", "-c", script)
		sh.Env = append(os.Environ(), "EXE="+os.Args[0], "REPO="+s.dir, "OUT="+out)
		if b, err := sh.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v %s", command, err, b)
		}
		got, err := os.ReadFile(filepath.Join(out, want.file))
		if err != nil || string(got) != want.data {
			t.Errorf("%s: %q %v", want.file, got, err)
		}
	}

	if text := s.ok("show", a); !strings.Contains(text, "Look at the attachments") ||
		!strings.Contains(text, "shall show "+a[:4]) {
		t.Errorf("text %q", text)
	}
	if r := s.json(ExitOK, "show", a, "--attachment", "b-2"); r.Notices != nil {
		t.Errorf("%+v", r.Notices)
	}
}

// Names of a valid repository are plain, but show also works on others.
func TestAttachmentCommandQuoting(t *testing.T) {
	t.Parallel()
	const hostile = "-a/../b $(x) 'q'"
	file := attachmentFile("01234567", repo.Attachment{Name: hostile, Type: "text/nothing"})
	if file != "01234567--a-..-b $(x) 'q'.bin" {
		t.Errorf("file %q", file)
	}
	out, err := exec.Command("sh", "-c", "printf %s "+shellWord(hostile)).Output()
	if err != nil || string(out) != hostile {
		t.Errorf("%q %v", out, err)
	}
}

// forged is a team whose origin got a rewritten log with all hashes adapted,
// pushed past shall.
func forged(t *testing.T) (*team, string) {
	t.Helper()
	tm := newTeam(t)
	id, _ := tm.a.new("one")
	tm.a.ok("sync")
	tm.b.ok("sync")
	tm.a.forge(id)
	tm.a.git("push", "-q", "--no-verify", "origin", "HEAD")
	return tm, id
}

func TestSyncForgedLog(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		own  bool // the second copy has changes of its own
	}{{"fast forward", false}, {"merge", true}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			tm, id := forged(t)
			a, b := tm.a, tm.b
			a.reset(t)
			b.reset(t)
			if c.own {
				b.new("own")
			}
			before, hub := b.frozen(), b.git("ls-remote", tm.hub)
			for range 2 {
				r := b.json(ExitFailed, "sync")
				if len(r.Error.Errors) != 1 || r.Error.Errors[0].Code != "history" ||
					!slices.Equal(r.Error.Errors[0].IDs, []string{id}) {
					t.Fatalf("%+v", r.Error)
				}
			}
			b.fails("is not sound", "plumbing", "merge", "origin/"+b.branch())
			if b.frozen() != before || b.git("ls-remote", tm.hub) != hub {
				t.Fatal("something was taken over or sent")
			}

			// The way out: repair where the manipulated state is.
			a.ok("recover", "--history")
			a.ok("sync")
			r := b.sync(ExitOK)
			if !slices.ContainsFunc(r.Notices, func(f repo.Finding) bool {
				return f.Code == "history-repaired"
			}) {
				t.Errorf("notices %+v", r.Notices)
			}
			b.ok("check", "--history")
			a.sync(ExitOK)
			b.sync(ExitOK)
			if a.head() != b.head() {
				t.Error("heads differ")
			}
		})
	}
}

func TestCloneForgedLog(t *testing.T) {
	t.Parallel()
	tm, id := forged(t)
	parent := tm.a.at(filepath.Dir(tm.a.dir))
	r := parent.json(ExitOK, "clone", tm.hub, "c")
	if len(r.Errors) != 1 || r.Errors[0].Code != "history" ||
		!slices.Equal(r.Errors[0].IDs, []string{id}) {
		t.Fatalf("%+v", r.Errors)
	}
	// The copy serves for the repair.
	c := parent.at(filepath.Join(parent.dir, "c"))
	c.ok("recover", "--history")
	c.ok("sync")
	tm.b.sync(ExitOK)
	tm.b.ok("check", "--history")
}

func (s *sandbox) branch() string {
	s.t.Helper()
	return strings.TrimSpace(s.git("branch", "--show-current"))
}

func TestSyncMissingPartner(t *testing.T) {
	t.Parallel()
	partner := initialized(t)
	target, _ := partner.new("theirs")
	tm := newTeam(t, func(a *sandbox) {
		a.ok("remote", "add", "p", partner.dir)
		id, _ := a.new("mine")
		a.ok("link", id, "refines", target, "-m", "m")
	})
	a, b := tm.a, tm.b
	a.new("news")
	a.ok("sync")
	b.new("own")
	// The partner is gone and was never fetched here.
	if err := os.RemoveAll(filepath.Join(b.dir, ".git/shall/partners")); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(partner.dir, partner.dir+".gone"); err != nil {
		t.Fatal(err)
	}
	r := b.json(ExitOK, "sync")
	if len(r.Errors) != 1 || r.Errors[0].Code != "remote-missing" || r.Commit == nil {
		t.Fatalf("%+v", r)
	}
	a.ok("sync")
	// A link into the missing partner can still be removed.
	var mine string
	ids, _ := listedIDs(t, b)
	for _, id := range ids {
		if b.json(ExitOK, "show", id).Requirement["content"].(map[string]any)["text"] == "mine" {
			mine = id
		}
	}
	b.ok("modify", mine, "--status", "active", "-m", "m")
	b.ok("unlink", mine, "refines", target[:8], "-m", "m")
	if r := b.json(ExitOK, "show", mine); len(r.Requirement["links"].([]any)) != 0 {
		t.Errorf("%+v", r.Requirement)
	}
}
