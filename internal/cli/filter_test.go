package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/hgn/shall/internal/repo"
)

// The examples of the table in section 8.3.
func TestFilterExamples(t *testing.T) {
	s := initialized(t)
	s.ok("label", "add", "hlr")
	s.ok("label", "add", "llr")
	t.Setenv("GIT_AUTHOR_DATE", "2026-11-30T23:59:59Z")
	early, _ := s.new("early", "--labels", "hlr", "--status", "active")
	parent, _ := s.new("parent", "--labels", "hlr")
	t.Setenv("GIT_AUTHOR_DATE", "2026-12-01T00:00:00Z")
	child, _ := s.new("child", "--labels", "llr", "--formal", "f", "--formal-language", "cel")
	orphan, _ := s.new("orphan", "--labels", "llr")
	s.ok("link", child, "refines", early, "-m", "m")
	s.ok("link", orphan, "depends-on", parent, "-m", "m")
	// parent counts as changed since December.
	s.ok("modify", parent, "--text", "parent, changed", "-m", "m")

	all := []string{early, parent, child, orphan}
	for expression, want := range map[string][]string{
		`req.status == "active" && "hlr" in req.labels`:                        {early},
		`"llr" in req.labels && !req.links.exists(l, l.type == "refines")`:     {orphan},
		`req.links.exists(l, l.target == "` + parent + `")`:                    {orphan},
		`"hlr" in req.labels && !req.backlinks.exists(l, l.type == "refines")`: {parent},
		`req.modified >= "2026-12-01"`:                                         {parent, child, orphan},
		`req.content.formal == ""`:                                             {early, parent, orphan},

		`timestamp(req.modified) < timestamp("2026-12-01T00:00:00Z")`:      {early},
		`req.backlinks.exists(b, b.source == "` + child + `")`:             {early},
		`req.backlinks.exists(b, b.type == "depends-on")`:                  {parent},
		`req.links.size() == 0 && req.backlinks.size() == 0`:               {},
		`has(req.content.formal) && "formal-language" in req.content`:      all,
		`req.content.attachment == [] && req.attachment == []`:             all,
		`req.rationale == "" && req.group == []`:                           all,
		`req.content["formal-language"] == "cel"`:                          {child},
		`req.links.exists(l, l.target == "` + early + `")`:                 {child},
		`req.links.all(l, l.type == "refines") && "llr" in req.labels`:     {child},
		`req.version.size() == 64 && req.id.size() == 36 && false || true`: all,
	} {
		ids, _ := listedIDs(t, s, "--filter", expression)
		slices.Sort(ids)
		slices.Sort(want)
		if !slices.Equal(ids, want) {
			t.Errorf("%s: %v, want %v", expression, ids, want)
		}
	}

	// A failure that only shows for one requirement yields nothing at all.
	ids := slices.Clone(all)
	slices.Sort(ids)
	last := ids[len(ids)-1]
	huge := "[0,1,2,3,4,5,6,7,8,9]"
	nested := "true"
	for i := range 7 {
		nested = fmt.Sprintf("%s.all(v%d, %s)", huge, i, nested)
	}
	one := fmt.Sprintf("req.id == %q", last)
	for expression, want := range map[string]string{
		one + ` ? req.nothing == 1 : true`:       "no such key",
		one + ` ? req.content.nothing : true`:    "no such key",
		one + ` ? dyn("text") : dyn(true)`:       "not a boolean",
		one + ` ? req.status > 1 : true`:         "no such overload",
		one + " ? " + nested + " : true":         "cost limit",
		`true` + strings.Repeat(" ", filterSize): "size",
	} {
		s.fails(want, "list", "--filter", expression)
		if code, out, _ := s.run("list", "--filter", expression); code != ExitFailed || out != "" {
			t.Errorf("%.40s: exit %d, output %q", expression, code, out)
		}
		r := s.json(ExitFailed, "list", "--filter", expression)
		if r.Error == nil || !strings.Contains(r.Error.Message, want) {
			t.Errorf("%.40s: %+v", expression, r.Error)
		}
		_, out, _ := s.run("list", "--filter", expression, "--json")
		if !strings.HasPrefix(out, `{"error":`) || strings.Contains(out, `"requirements"`) {
			t.Errorf("%.40s: %s", expression, out)
		}
	}
}

// While a partner is missing, unknown link targets pass the checks. A partner
// that links may need must not be removed then.
func TestRemoveWithMissingPartners(t *testing.T) {
	t.Parallel()
	one, two, idle := initialized(t), initialized(t), initialized(t)
	inOne, _ := one.new("in one")
	inTwo, _ := two.new("in two")
	idle.new("in idle")
	s := initialized(t)
	s.ok("remote", "add", "one", one.dir)
	s.ok("remote", "add", "two", two.dir)
	s.ok("remote", "add", "idle", idle.dir)
	a, _ := s.new("a")
	s.ok("link", a, "refines", inOne, "-m", "m")
	b, _ := s.new("b")
	s.ok("link", b, "refines", inTwo, "-m", "m")

	// Everything is there: what is needed stays, the rest may go.
	s.fails("links still need it", "remote", "remove", "one")

	// Two is missing. One is needed, idle is fetched as a whole and is not.
	forget := func(p *sandbox) {
		t.Helper()
		if err := os.Rename(p.dir, p.dir+".gone"); err != nil {
			t.Fatal(err)
		}
	}
	forget(two)
	cache := func() {
		t.Helper()
		if err := os.RemoveAll(filepath.Join(s.dir, ".git/shall/partners")); err != nil {
			t.Fatal(err)
		}
		s.run("sync", filepath.Join(filepath.Dir(s.dir), "hub.git"))
	}
	s.git("init", "-q", "--bare", filepath.Join(filepath.Dir(s.dir), "hub.git"))
	cache()
	s.fails("needs the partner", "remote", "remove", "one")

	// One and two are missing: nobody can tell what one has.
	forget(one)
	cache()
	s.fails("may need the partner", "remote", "remove", "one")
	// Idle is fetched as a whole, so it is known that no link needs it.
	s.ok("remote", "remove", "idle")
	r := s.json(ExitFailed, "remote", "remove", "one")
	if !slices.ContainsFunc(r.Error.Errors, func(f repo.Finding) bool {
		return f.Code == "link-target" && slices.Equal(f.IDs, []string{a})
	}) {
		t.Errorf("%+v", r.Error)
	}

	// Without the links nothing stands in the way.
	s.ok("unlink", a, "refines", inOne, "-m", "m")
	s.ok("unlink", b, "refines", inTwo, "-m", "m")
	s.ok("remote", "remove", "one")
	s.ok("remote", "remove", "two")
	s.ok("check")
}
