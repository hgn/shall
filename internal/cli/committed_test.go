package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hgn/shall/internal/repo"
)

// See xptskngzxmppmhyy:
// a76a85baa061016a4aff9ff2b6d0e9ac1cebdf123f184fbc6efe32132c00395b.
func TestBranchNameOfOrigin(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	before := s.git("for-each-ref")
	s.fails("cannot be named", "plumbing", "branch", "origin/side")
	s.fails("cannot be named", "plumbing", "branch", "origin/side", "--worktree", "../w")
	if now := s.git("for-each-ref"); now != before {
		t.Errorf("refs %q", now)
	}
	s.ok("plumbing", "branch", "origin-side")
}

// See ptjrhvztzjxtrynx:
// 7497891a1dc848b5b8df2b7165d0555239592b7292d8b90b26ccacc80a31a67e.
func TestPlumbingMergeMessage(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	first := s.branch()
	s.ok("plumbing", "branch", "side")
	s.new("on the side")
	s.ok("plumbing", "branch", first)
	s.new("here")
	s.ok("plumbing", "merge", "side", "--json")
	message := s.git("log", "-1", "--format=%B")
	if subject, _, _ := strings.Cut(message, "\n"); subject != "plumbing merge side" {
		t.Errorf("message %q", message)
	}
}

// See xqxxgjxqthgprgxy:
// 985200e799f8eb03682cb9e27d2c05d2d673f3c3ec361878e7e0d00b11ce7b4f.
func TestSnapshotsOfTheCommit(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	id, _ := s.new("a")
	s.snapshot("v1")
	dirs, err := os.ReadDir(filepath.Join(s.dir, repo.SnapshotsDir))
	if err != nil || len(dirs) != 1 {
		t.Fatal(dirs, err)
	}
	committed := filepath.Join(s.dir, repo.SnapshotsDir, dirs[0].Name())
	// What is only in the files does not count, neither removed nor added.
	if err := os.Rename(committed, committed+"-copy"); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"show", id, "--snapshot", "v1"},
		{"list", "--snapshot", dirs[0].Name()},
		{"diff", "--since-snapshot", "v1"},
		{"outdated", "--snapshot", "v1", id + ":0000"},
	} {
		if code, _, errOut := s.run(args...); code == ExitFailed || errOut != "" {
			t.Errorf("%v: %d %s", args, code, errOut)
		}
	}
	s.fails("unknown snapshot", "show", id, "--snapshot", dirs[0].Name()+"-copy")
	if out := s.ok("snapshot"); !strings.Contains(out, "1 snapshot\n") {
		t.Errorf("%q", out)
	}
	if got := s.generated(); !strings.Contains(got, " 1 snapshot.") {
		t.Errorf("prime %q", got)
	}
}

// See ptvmgkwgjvqyjnqp:
// f4de2c77bc68ccd80356e4c42366974259a62a2110966a09f092db4194b2d584.
func TestBranchOfOriginFetchedByEither(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	_, anchor := s.new("a")
	first := s.head()
	s.new("b")
	second := s.head()
	s.git("checkout", "-q", "-b", "fork", first)
	s.new("c")
	third := s.head()
	const ours, theirs = "refs/shall/origin/x", "refs/remotes/origin/x"
	for name, c := range map[string]struct{ ours, theirs, want string }{
		"only shall":    {first, "", first},
		"only Git":      {"", first, first},
		"Git is ahead":  {first, second, second},
		"shall ahead":   {second, first, second},
		"neither ahead": {second, third, second},
	} {
		t.Run(name, func(t *testing.T) {
			for ref, commit := range map[string]string{ours: c.ours, theirs: c.theirs} {
				if commit == "" {
					s.git("update-ref", "-d", ref)
				} else {
					s.git("update-ref", ref, commit)
				}
			}
			var out struct {
				Compared struct{ Commit string } `json:"compared-with"`
			}
			s.decode(&out, "outdated", "--branch", "origin/x", anchor)
			if out.Compared.Commit != c.want {
				t.Errorf("commit %s, want %s", out.Compared.Commit, c.want)
			}
		})
	}
}

// See yjvwjkypxzzrnzpq:
// b283f042ad8c231684c6632946762cd4b36d584ec40d569370329ff7c6265915.
func TestDamagedPartnerTerms(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	base := s.product("base")
	base.addTerm("lost", "Cannot be read.")
	base.addTerm("part", "Partly damaged.")
	base.addTerm("fine", "All is well.")
	base.write(repo.TermPath("lost"), "x =")
	base.editTerm("part", "status = \"active\"", "status = \"odd\"")
	base.git("commit", "-qam", "damage", "--no-verify")
	s.ok("remote", "add", "base", base.dir)

	count := func(found []repo.Finding, part string) int {
		return len(slices.DeleteFunc(slices.Clone(found), func(f repo.Finding) bool {
			return !strings.HasPrefix(f.Message, `partner "base": `) ||
				!strings.Contains(f.Message, part)
		}))
	}
	list := s.json(ExitOK, "term")
	if count(list.Errors, repo.TermPath("lost")) != 1 ||
		count(list.Errors, repo.TermPath("part")) != 1 {
		t.Errorf("list: %+v", list.Errors)
	}
	// A file that cannot be read may hold any term, the others concern theirs.
	shown := s.json(ExitOK, "term", "show", "fine")
	if count(shown.Errors, repo.TermPath("lost")) != 1 || len(shown.Errors) != 1 {
		t.Errorf("show fine: %+v", shown.Errors)
	}
	shown = s.json(ExitOK, "term", "show", "part")
	if count(shown.Errors, repo.TermPath("part")) != 1 {
		t.Errorf("show part: %+v", shown.Errors)
	}
	failed := s.json(ExitFailed, "term", "show", "lost")
	if count(failed.Error.Errors, repo.TermPath("lost")) != 1 {
		t.Errorf("show lost: %+v", failed.Error)
	}
}

// See mngysqshypmtzvpg:
// afb256d8806d5321c4dec8d69393e169402fbb7841810c6d33047a2764677761.
func TestDirectoryThatIsNoID(t *testing.T) {
	t.Parallel()
	for name, bad := range map[string]string{
		"a UUID":          "3f9a6c1e-52d7-4b08-9e3a-7c15d0f2a864",
		"fifteen letters": "ghjkmnpqrstvwxy",
	} {
		for _, how := range []string{"renamed", "added", "added and listed"} {
			t.Run(name+" "+how, func(t *testing.T) {
				t.Parallel()
				s := initialized(t)
				id, _ := s.new("a")
				other, _ := s.new("b")
				s.ok("link", other, "refines", id, "-m", "m")
				s.ok("modify", id, "--text", "a2", "-m", "m")
				s.snapshot("v1")
				from := filepath.Join(s.dir, repo.RequirementsDir, id)
				to := filepath.Join(s.dir, repo.RequirementsDir, bad)
				if how == "renamed" {
					if err := os.Rename(from, to); err != nil {
						t.Fatal(err)
					}
				} else if err := os.CopyFS(to, os.DirFS(from)); err != nil {
					t.Fatal(err)
				}
				if how == "added and listed" {
					s.write(repo.IndexFile, s.read(repo.IndexFile)+bad+" "+
						strings.Repeat("0", 64)+"\n")
				}
				s.git("add", "-A")
				s.git("commit", "-qm", "name", "--no-verify")
				r := s.json(ExitFindings, "check")
				if len(r.Errors) != 1 || r.Errors[0].Code != "format" ||
					!strings.HasPrefix(r.Errors[0].Message, "requirements/"+bad+": ") {
					t.Errorf("%+v", r.Errors)
				}
				// The reading commands say why something may be missing.
				if r := s.json(ExitOK, "list"); len(r.Errors) != 1 {
					t.Errorf("list: %+v", r.Errors)
				}
			})
		}
	}
}
