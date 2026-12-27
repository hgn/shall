package cli

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hgn/shall/internal/repo"
)

// generated returns what prime adds to its fixed text.
func (s *sandbox) generated() string {
	s.t.Helper()
	out := s.ok("prime")
	rest, ok := strings.CutPrefix(out, primeText+"\n")
	if !ok {
		s.t.Fatalf("the fixed part is missing:\n%s", out)
	}
	return rest
}

func TestPrimeText(t *testing.T) {
	t.Parallel()
	if n := len(primeText); n >= 5000 {
		t.Errorf("the fixed part has %d characters", n)
	}
	for _, name := range append(append([]string{}, repo.Statuses...), repo.LinkTypes...) {
		if !regexp.MustCompile(`(?m)^ .*\b` + name + `\b {2,}\S`).MatchString(primeText) {
			t.Errorf("%s is not explained", name)
		}
	}
	// Whatever follows "shall" is a command, a new one in prose included.
	for _, m := range regexp.MustCompile(`shall ([-<a-z][^ ,.\n]*)`).FindAllStringSubmatch(
		primeText, -1) {
		if _, ok := commands[m[1]]; !ok && m[1] != "--help" && m[1] != "is" {
			t.Errorf("unknown command in %q", m[0])
		}
	}
}

// Every command line of the text works, so the text cannot go out of date.
func TestPrimeCommands(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	s.ok("group", "add", "gui:left")
	s.ok("label", "add", "hlr")
	s.ok("label", "add", "llr")
	a, _ := s.new("a", "--group", "gui", "--labels", "llr")
	b, _ := s.new("b", "--labels", "hlr")
	hub := filepath.Join(filepath.Dir(s.dir), "hub.git")
	s.git("init", "-q", "--bare", hub)
	s.ok("sync", hub)

	var lines []string
	bullet := false
	for _, line := range strings.Split(primeText, "\n") {
		// The second line of a list item may start with "shall" too.
		bullet = strings.HasPrefix(line, "- ") || bullet && strings.HasPrefix(line, "  ")
		if bullet || !strings.HasPrefix(line, "  shall ") {
			continue
		}
		// What follows the last --json explains the line.
		i := strings.LastIndex(line, " --json")
		if i < 0 {
			t.Fatalf("an example without --json: %q", line)
		}
		lines = append(lines, line[:i+len(" --json")])
	}
	if len(lines) < 10 {
		t.Fatalf("only %d command lines found", len(lines))
	}
	// Those that the text mentions within a sentence.
	for _, mentioned := range []string{"shall outdated <anchor> --json", "shall list --all --json",
		"shall sync --json", "shall prime", "shall --help", "shall --version", "shall group add gui --json",
		"shall label add llr --json"} {
		lines = append(lines, "  "+mentioned)
	}
	for _, line := range lines {
		split, _, err := words(line)
		if err != nil || len(split) != 1 {
			t.Fatalf("%q: %v", line, err)
		}
		args := split[0][1:]
		ids := []string{a, b}
		for i, arg := range args {
			switch arg {
			case "<id>":
				args[i], ids = ids[0], ids[1:]
			case "<commit>":
				args[i] = strings.TrimSpace(s.git("rev-parse", "HEAD"))
			case "<anchor>":
				args[i] = a + ":" + s.json(ExitOK, "show", a).Requirement["version"].(string)
			case "...":
				args[i] = "another text"
			}
		}
		if code, out, errOut := s.run(args...); code != ExitOK {
			t.Errorf("%q: exit %d\n%s%s", line, code, out, errOut)
		}
	}
}

// Anchors:
// 7a9d97b3-c7ad-47ae-9852-cee3d9cb0b26:
// 2a8288cbda11c780e9df716b80b8c1f4a7fd938860edeece6cc115e3e23c124e
// 5291724a-020c-4b3f-92f5-66911e6f2a7b:
// 0333b60f58a5fb82ec9abf01904fc4af531beafcbe30e767a549e257e1eada4d
// 5ec0efc1-4f86-49f8-a986-107fafd641f1:
// ad40e7ef49ecb34ac3725d95f1c2ca9ab5623bd382725ad12e02d7c24442eeda
func TestPrimeRepository(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	empty := s.generated()
	for _, want := range []string{"THIS REPOSITORY\n", "  groups   none\n", "  fields   none\n",
		"  0 requirements. 0 snapshots. 5 terms.\n"} {
		if !strings.Contains(empty, want) {
			t.Errorf("lacks %q:\n%s", want, empty)
		}
	}

	s.ok("group", "add", "gui:left")
	s.ok("group", "add", "heating")
	s.ok("label", "add", "adr")
	s.ok("field", "add", "x-team", "--type", "string", "--default", "")
	s.ok("field", "add", "x-rank", "--type", "integer", "--default", "-1", "--content")
	s.ok("field", "add", "x-old", "--type", "boolean", "--default", "false")
	s.new("a", "--x-old", "true")
	s.new("b", "--status", "active")
	s.ok("field", "remove", "x-old")
	s.snapshot("v1")
	got := s.generated()
	for _, want := range []string{
		"  groups   gui, gui:left, heating\n",
		"  fields   x-rank (integer, default -1, content), x-team (string, default \"\")\n",
		"  2 requirements: 1 draft, 1 active, 0 rejected, 0 retired. 1 snapshot. 5 terms.\n",
		"adr",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "x-old") {
		t.Errorf("a retired field:\n%s", got)
	}
}

// A hook runs prime at the start of every session, so it must not fail.
func TestPrimeNeverFails(t *testing.T) {
	t.Parallel()
	const none = "There is no Shall repository here.\n"
	const invalid = "THIS REPOSITORY\n  The repository is invalid, run shall check --json to see why.\n"
	s := initialized(t)
	a, _ := s.new("a")

	outside := s.at(t.TempDir())
	if got := outside.generated(); got != none {
		t.Errorf("outside: %q", got)
	}
	outside.git("init", "-q")
	if got := outside.generated(); got != none {
		t.Errorf("a Git repository without shall.toml: %q", got)
	}
	for _, where := range []*sandbox{s, outside} {
		if r := where.json(ExitFailed, "prime"); r.Error.Message != "shall prime prints text only" {
			t.Errorf("--json: %q", r.Error.Message)
		}
	}

	// A partner and an origin that cannot be reached: nothing is fetched.
	config := s.read("shall.toml")
	s.write("shall.toml", config+"\n[[remote]]\nname = \"r\"\nurl = \"ssh://host.invalid/r\"\n"+
		"commit = \""+strings.Repeat("0", 40)+"\"\n")
	s.git("commit", "-qam", "partner")
	s.git("config", "remote.origin.url", "ssh://host.invalid/o")
	if got := s.generated(); !strings.Contains(got, "  1 requirement: ") ||
		strings.Contains(got, "sync") {
		t.Errorf("with unreachable remotes: %q", got)
	}
	if got := s.git("status", "--porcelain"); got != "" {
		t.Errorf("status %q", got)
	}

	log := s.read(repo.LogPath(a))
	for name, damage := range map[string]func(){
		"log":     func() { s.write(repo.LogPath(a), "x =") },
		"config":  func() { s.write("shall.toml", "x =") },
		"version": func() { s.write("shall.toml", "spec-version = \"9\"\n") },
	} {
		damage()
		if got := s.generated(); got != invalid {
			t.Errorf("%s: %q", name, got)
		}
		s.write("shall.toml", config)
		s.write(repo.LogPath(a), log)
	}
}
