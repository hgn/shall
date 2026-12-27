package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hgn/shall/internal/gitx"
	"github.com/hgn/shall/internal/repo"
)

// yjvwjkypxzzrnzpq:b283f042ad8c231684c6632946762cd4b36d584ec40d569370329ff7c6265915
func TestDamagedRequirementIsNotSilentlyMissing(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	s.ok("group", "add", "gui")
	a, _ := s.new("a", "--group", "gui")
	s.new("b")
	s.write(repo.RequirementPath(a),
		strings.Replace(s.read(repo.RequirementPath(a)), "group = ", "grop = ", 1))
	for _, args := range [][]string{
		{"list", "--group", "gui"}, {"list", "--filter", `"x" in req.labels`},
	} {
		r := s.json(ExitOK, args...)
		if len(r.Errors) == 0 || r.Errors[0].IDs[0] != a {
			t.Errorf("%v: %+v", args, r.Errors)
		}
	}
}

// yjvwjkypxzzrnzpq:b283f042ad8c231684c6632946762cd4b36d584ec40d569370329ff7c6265915
func TestDamagedTermsAreReported(t *testing.T) {
	t.Parallel()
	for name, harm := range map[string]func(*sandbox){
		"unreadable": func(s *sandbox) { s.write(repo.TermPath("MUST"), "junk") },
		"file name": func(s *sandbox) {
			s.editTerm("MUST", `term = "MUST"`, `term = "OTHER"`)
		},
		"status": func(s *sandbox) { s.editTerm("MUST", `"active"`, `"gone"`) },
		"no description": func(s *sandbox) {
			s.editTerm("MUST", "description = ", "x = ")
		},
		"log": func(s *sandbox) { s.editTerm("MUST", "without exception", "at times") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := initialized(t)
			harm(s)
			for _, args := range [][]string{{"term"}, {"term", "--all"}} {
				var r struct {
					termsReply
					Errors []repo.Finding
				}
				s.decode(&r, args...)
				if len(r.Errors) == 0 || len(r.Terms) < 4 || r.Removed != 0 {
					t.Errorf("%v: %d terms, %d removed, %+v", args, len(r.Terms), r.Removed,
						r.Errors)
				}
			}
			// What concerns another term is not said about this one.
			if name != "unreadable" {
				var r struct{ Errors []repo.Finding }
				s.decode(&r, "term", "show", "MAY")
				if len(r.Errors) != 0 {
					t.Errorf("MAY: %+v", r.Errors)
				}
			}
		})
	}
}

// A renamed term file is wrong, but nothing is missing.
//
// mngysqshypmtzvpg:afb256d8806d5321c4dec8d69393e169402fbb7841810c6d33047a2764677761
func TestRenamedTermFileIsOneFinding(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	s.git("mv", repo.TermPath("MUST"), "terms/"+strings.Repeat("0", 64)+".toml")
	s.git("commit", "-qm", "renamed")
	if errs, _, _ := s.history(ExitFindings); len(errs) != 1 || errs[0] != "format" {
		t.Errorf("errors %v", errs)
	}
}

// gxmrmvgjqvrgqspy:5181163a7c85eb05207779a9cd1b2194666905e1b2fcb88eed87a8c9e6ca20a7
func TestHooksAreRenewed(t *testing.T) {
	t.Parallel()
	const current = "snapshots terms && exit 0"
	old := func(s *sandbox, text string) (path string) {
		path = filepath.Join(s.dir, ".git/hooks/pre-commit")
		if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
			s.t.Fatal(err)
		}
		return path
	}
	// The earlier versions, from the current one.
	installed := func(s *sandbox) []string {
		now := s.read(".git/hooks/pre-commit")
		if !strings.Contains(now, current) {
			s.t.Fatalf("installed %q", now)
		}
		return []string{strings.Replace(now, current, "snapshots && exit 0", 1),
			strings.Replace(now, " "+current, " && exit 0", 1)}
	}
	for name, args := range map[string][]string{
		"new":     {"new", "--text", "a", "-m", "m"},
		"nothing": {"label", "add", "x"},
		"term":    {"term", "add", "w", "--description", "d", "-m", "m"},
		// See rjvkpwzpzzrrvvvy:
		// ba9871ed7cc888a4c5a75331e99081063f9c6435ba9234ed7be2968756cb5b85.
		"init":   {"init"},
		"branch": {"plumbing", "branch", "other"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := initialized(t)
			s.ok("label", "add", "x")
			for _, text := range installed(s) {
				path := old(s, text)
				s.ok(args...)
				if got := s.read(".git/hooks/pre-commit"); !strings.Contains(got, current) {
					t.Errorf("not renewed: %q", got)
				}
				if info, err := os.Stat(path); err != nil || info.Mode().Perm()&0o100 == 0 {
					t.Errorf("mode %v %v", info, err)
				}
				if args[0] != "init" && args[0] != "label" {
					break // the command cannot be repeated
				}
			}
		})
	}
	t.Run("left alone", func(t *testing.T) {
		t.Parallel()
		s := initialized(t)
		was := installed(s)[0]
		for text, args := range map[string][]string{
			was + "echo mine\n":   {"new", "--text", "a", "-m", "m"},
			was:                   {"list"},
			was + "\n":            {"label", "add", "y"},
			"#!/bin/sh\nexit 0\n": {"new", "--text", "b", "-m", "m"},
		} {
			old(s, text)
			s.ok(args...)
			if got := s.read(".git/hooks/pre-commit"); got != text {
				t.Errorf("%v changed %q to %q", args, text, got)
			}
		}
		// Neither a failing command nor a link to a file that may be shared.
		old(s, was)
		s.fails("unknown", "modify", "zzzz", "--text", "a", "-m", "m")
		if s.read(".git/hooks/pre-commit") != was {
			t.Error("a failed command renewed the hook")
		}
		shared := filepath.Join(s.dir, ".git/shared")
		path := old(s, was)
		if err := os.Rename(path, shared); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(shared, path); err != nil {
			t.Fatal(err)
		}
		if err := (gitx.Repo{Dir: s.dir}).RenewHooks(context.Background()); err != nil {
			t.Fatal(err)
		}
		if s.read(".git/shared") != was {
			t.Error("written through a link")
		}
	})
}
