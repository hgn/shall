package cli

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/hgn/shall/internal/repo"
)

type termsReply struct {
	Terms []struct {
		Term, Abbreviation, Status, Description, Partner string
		Log                                              []struct{ Message, Term, Status string }
	}
	Removed int
}

func (s *sandbox) terms(args ...string) termsReply {
	s.t.Helper()
	var r termsReply
	s.decode(&r, append([]string{"term"}, args...)...)
	return r
}

// names lists the terms of a reply, those of partners with their partner.
func (r termsReply) names() string {
	var out []string
	for _, t := range r.Terms {
		name := t.Term
		if t.Partner != "" {
			name = t.Partner + "/" + name
		}
		out = append(out, name)
	}
	return strings.Join(out, ",")
}

const defaultNames = "MAY,MUST,MUST NOT,SHOULD,SHOULD NOT"

func (s *sandbox) addTerm(name, description string, more ...string) {
	s.t.Helper()
	s.ok(append([]string{"term", "add", name, "--description", description, "-m", "add"},
		more...)...)
}

// failsWith expects a failure whose errors have the given code.
func (s *sandbox) failsWith(code string, args ...string) {
	s.t.Helper()
	before := s.git("rev-parse", "HEAD") + s.git("status", "--porcelain")
	got, out, errOut := s.run(append(args, "--json")...)
	if got != ExitFailed || !strings.Contains(out, `"code":"`+code+`"`) {
		s.t.Errorf("shall %q: exit %d, want %s\n%s%s", args, got, code, out, errOut)
	}
	if after := s.git("rev-parse", "HEAD") + s.git("status", "--porcelain"); after != before {
		s.t.Errorf("shall %q changed the repository:\n%s", args, after)
	}
}

// Anchors: 3998516f-8ceb-4b0c-9d56-f7473c7f3a18:
// 7ecd889328179214340e97b3297c95c9836410b8b28f9092b473eb4b482aec18
// 1e1cd25e-6a93-4dfa-9996-9a7aaf834718:
// cdfba17e93ef1b7e5d390627afe4fab3a11bc83d0073a50369a3b8e6e8c8d62b
// 8eb187f7-a954-4edc-babb-5b4e18bc47e1:
// b6d50c7c011c87e0c822d887944b2927c0bd3e18b56ee854e82ce3ca92213e69
func TestDefaultTerms(t *testing.T) {
	t.Parallel()
	tm := newTeam(t)
	a := tm.a
	if got := a.terms().names(); got != defaultNames {
		t.Errorf("terms %q", got)
	}
	if a.commits() != 1 || tm.b.commits() != 1 {
		t.Errorf("commits %d and %d", a.commits(), tm.b.commits())
	}
	must := a.terms("show", "must", "--log")
	if len(must.Terms) != 1 || len(must.Terms[0].Log) != 1 ||
		must.Terms[0].Log[0].Message != "Default term." || must.Terms[0].Abbreviation != "" {
		t.Errorf("MUST: %+v", must)
	}
	a.ok("term", "remove", "MAY", "-m", "not used")
	a.ok("term", "modify", "MUST", "--description", "Ours.", "-m", "own words")
	a.ok("init")
	a.ok("sync")
	tm.b.ok("sync")
	got := tm.b.terms("--all")
	if got.names() != defaultNames || got.Terms[0].Status != repo.TermRemoved {
		t.Errorf("after sync %+v", got)
	}
}

// Anchors: 431bcbee-4ef7-465a-bc24-35d26fdfa521:
// b2547c431c3cf4d7b9609df185249b25f617e6a66cd4571ccf3fd7fc82f0acf2
// 8521e003-8313-49c5-a20f-11e8b12aa572:
// 5421bd108ccd4033ac2d4ff900e4dba7506aa07018de2f23a19741bfef0fe318
// 5e7fb57c-8165-4a6a-abf4-55b3c12e4ce6:
// ee5cbcacdc3d1f9cdfc014ec3d6553e18771790f7d8ddaae8bb6801dfa44d387
// 8783fccd-d2e7-4046-b83d-9c4af2cbdb68:
// ee0eaf204db2613d397602f87cab7aca4e336a57e5dcb49d306eef64bdb61d86
// 7f6cd303-04c1-4372-8a13-f81c2552b4c7:
// 90b318e6283c6892bc71729f68647257a3dbc0432db2c9b41c9a326ab9789376
// 518f9a45-0fc7-45be-872d-e04f1850f991:
// 9281a40748c0f38c41603817a3bb682eea5ab08d09f8f746654233b93749ef59
// d3ef72d9-3f0f-42f3-8ad0-22bfe60c460d:
// 322e63ee1c4256cd06566ae070403f1749ef6ae5150d5d4cd442a4815fb345fc
// 2e79cbd3-cf99-4794-b44d-38670438f107:
// 81848ebf0a557722538915015f0d2200cd8378521752ef6fca6537ad499a9319
// 685e3d6a-9e6f-4b51-96cc-dcb83dde98c5:
// 55d9027b9b4b0f01ac8f4fa919b9bd0f11057f930764cc052f462bcca9963cb2
// b5e01aaa-b28d-4735-a06b-7f600295f02e:
// 0ee12e73ea0686c24f84e2c8b973952e8cfe5ebd4613fa913b0028eb0a002fbf
// 765dfd8c-e1ac-41f8-81d0-bf7f9e3b4b90:
// c04dcce30bb261220142eed56b74d9baff08dff0dc1397b1f8713b6af3d69011
// ce967d48-7733-45a7-9d60-45a35178986a:
// d2ada4d1a86b4845d618d03ad2d8cc5b13b3b910bd7fe419d391340bd24df864
// 59f1d745-7100-4151-a25d-d16d48c0b81c:
// dd7bd2f62de63eb56d91cc88612a95471e7b5539adee77dad305653015c97f92
// a0bb5304-4fc1-4cb6-916b-867627343d52:
// 6fe03d37fb9d9863cabff27c316dc22a5537aeb849dfa32a3cda2f08c582347b
// f796d930-a7ef-4fbc-b4d6-75b9de9ffdd0:
// 5a208856b2a2259e691955edb6b3989763ba36d24c55883051d2a975b423cf1c
// 53b7a9ae-cc35-40e2-bd71-75a34ac71f8c:
// bf9b3b3208cca005b5982eb5b9a1d29eb471826d93fdf07306be77d04a2365a1
// 1e9eb6b9-4827-42d5-a332-5cfa35416d49:
// 560b402753e6664d5362f539df0080a78bd6b19cc393c3b5b9d1be1a1c1d8979
// c5e1381e-678a-42cc-a81c-9d3d122fda2b:
// 049121d4c6b04b2f1b60c1b4ee9b8115c28d1749ff1e4685483e8fe85814ed56
// 70ca17be-dc13-46d5-9ba0-0f77f9711d9d:
// f375258b97bd98cb63383dc501950ecfdbc8ec41b475fbd5ed303e84f217f778
// 3ba42c5c-ab2c-435d-b797-d1d57a31a8d0:
// 29251e44536cc14937b39cd4cdaebf7269b8ce0899ce1ad889f5edc9bd211903
// a66ddc99-18c5-4a5d-b165-40429e5a411b:
// 1830e1561e0a23a0c599cd56300cc2021160fff1d00902bf09fab73a55fed4b4
// 558b932f-e783-46f4-98b4-d415807e1852:
// 4964e216a1e803f7a8131e61dd35b05af22cb77bcdc8db001ad967fa202367dd
func TestTermCommands(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	s.addTerm("Linkes Hauptsystem", "Das linke System.", "--abbreviation", "LHS")
	const file = "terms/dccf3ec0e25743f77243d99cefe45e39d8fc9411124583c6aa4cdc638e834e05.toml"
	if _, err := os.Stat(s.dir + "/" + file); err != nil {
		t.Fatal(err)
	}
	if got := s.git("log", "-1", "--format=%s", "--name-only"); got != "add\n\n"+file+"\n" {
		t.Errorf("commit %q", got)
	}

	s.fails("exists already", "term", "add", "linkes hauptsystem", "--description", "d", "-m", "m")
	s.failsWith("term-duplicate", "term", "add", "lhs", "--description", "d", "-m", "m")
	s.failsWith("term-duplicate", "term", "add", "x", "--description", "d",
		"--abbreviation", "Linkes Hauptsystem", "-m", "m")
	s.failsWith("term-duplicate", "term", "add", "x", "--description", "d",
		"--abbreviation", "X", "-m", "m")
	s.failsWith("term-duplicate", "term", "modify", "MUST", "--abbreviation", "LHS", "-m", "m")

	// By abbreviation, and nothing changes without a difference.
	before := s.commits()
	s.ok("term", "modify", "lhs", "--description", "Das linke System.", "-m", "m")
	if s.commits() != before {
		t.Error("committed without a change")
	}
	s.ok("term", "modify", "lhs", "--abbreviation", "", "-m", "no abbreviation")
	s.fails("there is no term", "term", "show", "LHS")
	s.ok("term", "remove", "Linkes Hauptsystem", "-m", "gone")
	s.fails("is removed", "term", "remove", "Linkes Hauptsystem", "-m", "m")
	s.fails("is removed", "term", "modify", "Linkes Hauptsystem", "--description", "d", "-m", "m")
	list := s.terms()
	if list.names() != defaultNames || list.Removed != 1 {
		t.Errorf("list %+v", list)
	}
	all := s.terms("--all")
	if all.names() != "Linkes Hauptsystem,"+defaultNames || all.Removed != 0 {
		t.Errorf("all %+v", all)
	}

	// The name of a removed term is free as an abbreviation, which then counts.
	s.addTerm("Other", "o", "--abbreviation", "Linkes Hauptsystem")
	if got := s.terms("show", "linkes hauptsystem").names(); got != "Other" {
		t.Errorf("shown %q", got)
	}
	s.ok("term", "remove", "Other", "-m", "m")

	s.addTerm("LINKES Hauptsystem", "Neu.")
	shown := s.terms("show", "linkes hauptsystem", "--log")
	log := shown.Terms[0].Log
	if shown.Terms[0].Term != "LINKES Hauptsystem" || len(log) != 4 ||
		log[0].Term != "Linkes Hauptsystem" || log[2].Status != repo.TermRemoved {
		t.Errorf("reactivated %+v", shown)
	}
	if out := s.ok("term", "show", "LINKES Hauptsystem", "--log"); !strings.Contains(out,
		"description:  Neu.\n") || !strings.Contains(out, "no abbreviation") {
		t.Errorf("text %q", out)
	}
	out := s.ok("term")
	if !strings.HasPrefix(out, "TERM ") || strings.Contains(out, "STATUS") ||
		strings.Contains(out, "PARTNER") || !strings.Contains(out, "6 terms\n") {
		t.Errorf("table %q", out)
	}
	if out := s.ok("term", "--all"); !strings.Contains(out, "STATUS") {
		t.Errorf("table %q", out)
	}
	if errs, _, _ := s.history(ExitOK); errs != nil {
		t.Errorf("history %v", errs)
	}
}

// Anchors: 2fcb5870-adc7-43ff-8813-b0faa8582d9c:
// e6a861b0d870985d02ba5fe4e34e93108bb07b8dd7fc11d676a4e23d18974d7d
// bec73235-c867-4fab-8441-4e291a7f5a32:
// 271a493920f656671f7e9324ad2a8b339c1116886fde85409cb9a7e20a24153f
// 59ecb407-28a1-4409-aae0-0f383e5134e5:
// ee7f53b88ba7de65efa085ecea2afb99111121d564f84f06b69b749c4c700025
// fb349506-b427-409c-ac85-9deba5df0424:
// 49531fe3443203f8fccdf80f4c599006a998cc66c4991f397e2622676b9f144e
func TestTermInput(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	add := func(name, description string, more ...string) []string {
		return append([]string{"term", "add", name, "--description", description, "-m", "m"},
			more...)
	}
	for _, c := range []struct {
		want string
		args []string
	}{
		{"must not be empty", add(" ", "d")},
		{"must not be empty", add("a", "")},
		{"must not be empty", add("a", "d", "--abbreviation", "")},
		{"single spaces", add("a  b", "d")},
		{"single spaces", add("a\u00a0b", "d")},
		{"single line", add("a\nb", "d")},
		{"single line", add("a", "d\te")},
		{"at most 128", add(strings.Repeat("ä", 129), "d")},
		{"at most 32", add("a", "d", "--abbreviation", strings.Repeat("a", 33))},
		{"at most 512", add("a", strings.Repeat("a", 513))},
		{"-m <message> is required", []string{"term", "add", "a", "--description", "d"}},
		{"-m <message> is required", []string{"term", "remove", "MUST"}},
		{"usage", []string{"term", "add", "a", "-m", "m"}},
		{"usage", []string{"term", "modify", "MUST", "-m", "m"}},
		{"usage", []string{"term", "show"}},
		{"unknown action", []string{"term", "rename", "a", "b"}},
		{"is given twice", add("a", "d", "--description", "e")},
		{"not an option of shall term", []string{"term", "--log"}},
		{"not an option of shall term show", []string{"term", "show", "MUST", "--all"}},
		{"not an option of shall term remove", []string{"term", "remove", "MUST",
			"--description", "d", "-m", "m"}},
		{"not an option", []string{"term", "--mine-term", "a"}},
		{"there is no term", []string{"term", "remove", "nothing", "-m", "m"}},
	} {
		s.fails(c.want, c.args...)
	}
	s.addTerm(strings.Repeat("ä", 128), strings.Repeat("ü", 512), "--abbreviation",
		strings.Repeat("ö", 32))
}

// editTerm replaces a text in the file of a term behind the back of shall.
func (s *sandbox) editTerm(name, old, new string) {
	s.t.Helper()
	path := repo.TermPath(name)
	data := s.read(path)
	if !strings.Contains(data, old) {
		s.t.Fatalf("%q is not in %s", old, data)
	}
	s.write(path, strings.Replace(data, old, new, 1))
}

// Anchors: ce2ae623-6d76-4e28-8150-6ea7ad6c418e:
// 189004932390645c7665b7c62f6ca2527c853d3976d622ce9be0639ce0d1acf6
// 66ecccfb-2b96-4550-995e-0c100deff840:
// e3c41f8e0a81e6b09038d27e8e9636365cd95ed84eaf7bc29b57980f42c06785
// 53ff3d44-fec5-44fe-aa4b-7793d7a16734:
// 81f20fb66b8991d2e19442078eab891cfd234961555786f6db6db3d7c4437d6f
// 9aa026d6-d89a-44ef-91aa-551dd4a51835:
// 0c39310300369db792bf368d7100f8ee291879eb7d24ebb4b1b735f971fa778b
// d1d5541c-1414-46a1-b28c-5018daaf4cea:
// 7ee35acd437bc42d69e094b13d8f4c1c0db04dbbc0058e1288cde94b7cd501c5
// d005dba0-5c4a-45af-b0cc-75ea961db9ae:
// 7ad288764b1c151e059fd1db460e6d7e1a36770ab00ed0928f6435ac9546f4be
// 906cfb3b-7d77-4700-929c-537f4265ce11:
// 3e2b5c33eb34bd28a5dccb287430f6a503279afb554ab255c790e723f8971e05
func TestTermChecks(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		harm  func(*sandbox)
		code  string
		terms []string
	}{
		"unknown key": {func(s *sandbox) {
			s.editTerm("MUST", "status", "x = 1\nstatus")
		}, "format", []string{"MUST"}},
		"status": {func(s *sandbox) {
			s.editTerm("MUST", `"active"`, `"gone"`)
		}, "format", []string{"MUST"}},
		"replay": {func(s *sandbox) {
			s.editTerm("MUST", "without exception", "at times")
		}, "log-replay", []string{"MUST"}},
		"file name": {func(s *sandbox) {
			s.editTerm("MUST", `term = "MUST"`, `term = "SHALL"`)
		}, "format", []string{"SHALL"}},
		"inline log": {func(s *sandbox) {
			s.write(repo.TermPath("x"), "term = \"x\"\nstatus = \"active\"\n"+
				"description = \"d\"\nentry = [{date = 2026-01-01T00:00:00Z, "+
				"author = \"a <a@b>\", message = \"m\", term = \"x\", status = \"active\", "+
				"description = \"d\"}]\n")
		}, "format", []string{"x"}},
		"unknown file": {func(s *sandbox) {
			s.write("terms/readme.md", "x")
		}, "format", nil},
		"duplicate": {func(s *sandbox) {
			data := s.read(repo.TermPath("MUST"))
			data = strings.ReplaceAll(data, "status = ", "abbreviation = \"may\"\nstatus = ")
			s.write(repo.TermPath("MUST"), data)
		}, "term-duplicate", []string{"MAY", "MUST"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := initialized(t)
			c.harm(s)
			r := s.json(ExitFindings, "check")
			if len(r.Errors) != 1 || r.Errors[0].Code != c.code || len(r.Errors[0].IDs) != 0 ||
				!slices.Equal(r.Errors[0].Terms, c.terms) {
				t.Fatalf("errors %+v", r.Errors)
			}
			s.fails("uncommitted", "term", "add", "y", "--description", "d", "-m", "m")
			s.git("add", "-A")
			s.git("commit", "-qm", "broken")
			s.fails("invalid", "new", "--text", "a", "-m", "m")
			if !strings.Contains(s.ok("prime"), "invalid") {
				t.Error("prime does not say that it is invalid")
			}
			// Requirement commands do not report what only concerns terms.
			if code, _, errOut := s.run("list"); code != ExitOK ||
				c.terms != nil && errOut != "" {
				t.Errorf("list: %d %q", code, errOut)
			}
			s.ok("recover")
			s.json(ExitOK, "check")
		})
	}
}

// Anchors: 0174dd4b-b42c-4d0d-a733-ba478acedb4f:
// 9ca41b91703a79c91c88209c0acde78422d7995251ca80d3a28ddc47b86f74c0
// 5eb2c1dd-a188-48b1-b00c-d616b71b08ba:
// 7c6251d7db4ef55b2f1e2009c7ecf80baccc8f9ba8344dd82dd561ad0ae2837b
// 5a9077ed-a3d3-4b5e-a429-1831821a415b:
// 011633fb0635010f17417ce289e2fa69df2cea724db43b7bc8879ecf3a341308
// 157765e1-e30a-4785-b793-439ea5c3a078:
// ba2bb9c8a197d1934e93e24deddc0a3c8ba9e7a160d88b3114f1545212c897d3
// 7537b9f6-8d87-48fe-b8d3-2f0cff372b97:
// ce06472341fbec966e4cd4dd783d2e649c0ad515d56b5e2115c0847daea69cc7
// 3355d19c-97df-4072-8f83-cbbacca531ba:
// f6e7a97aa9c89349b1ad156553fcf0f86e21ed769dffc6fca1ef6c345b948c5b
func TestTermHistory(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		harm func(*sandbox)
		want string
	}{
		"file deleted": {func(s *sandbox) {
			s.git("rm", "-q", repo.TermPath("Gadget"))
		}, `the term "Gadget" is missing with 2 log entries`},
		"directory deleted": {func(s *sandbox) {
			s.git("rm", "-qr", "terms")
		}, "is missing with"},
		"entry removed": {func(s *sandbox) {
			data := s.read(repo.TermPath("Gadget"))
			head, rest, _ := strings.Cut(data, "\n[[entry]]\n")
			_, last, _ := strings.Cut(rest, "\n[[entry]]\n")
			s.write(repo.TermPath("Gadget"), head+"\n[[entry]]\n"+last)
		}, `the log of the term "Gadget" lacks 1 log entry`},
		"entry changed": {func(s *sandbox) {
			s.editTerm("Gadget", `message = "add"`, `message = "other"`)
		}, `the log of the term "Gadget" lacks 1 log entry`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			tm := newTeam(t)
			a := tm.a
			a.addTerm("Gadget", "one")
			a.ok("term", "modify", "Gadget", "--description", "two", "-m", "change")
			a.ok("sync")
			c.harm(a)
			a.git("add", "-A")
			a.git("commit", "-qm", "harm")
			r := a.json(ExitFindings, "check", "--history")
			if len(r.Errors) == 0 || r.Errors[0].Code != "history" || len(r.Errors[0].Terms) != 1 ||
				!strings.Contains(r.Errors[len(r.Errors)-1].Message, c.want) &&
					!strings.Contains(r.Errors[0].Message, c.want) {
				t.Fatalf("errors %+v", r.Errors)
			}
			before := tm.b.frozen()
			hub := a.git("ls-remote", tm.hub)
			a.fails("not sound", "sync")
			if a.git("ls-remote", tm.hub) != hub || tm.b.frozen() != before {
				t.Error("sent")
			}
			a.ok("recover", "--history")
			a.history(ExitOK)
			if got := a.terms("show", "Gadget", "--log"); len(got.Terms[0].Log) != 2 {
				t.Errorf("recovered %+v", got)
			}
		})
	}
}

// Anchors: 53fe741f-0b23-44f5-945b-b5911c92c5df:
// c65bf7bef0cf945432667215da9dc3d7b8d3bf57d66b329862aab5878caa4ee1
// 4b7d3871-b8ed-434c-a181-63ff1924299d:
// ee35c1c1700806d2e5a56b13c8a498b0ba1b4491c91a812d37b3a8079ba13cca
// 54a3da1e-1c14-4bd9-8eb3-f896f488cb7a:
// 2b9b92045784cbcbe2be1e85026bfb1d3182aefb5cdb93f58499969fedc112d5
func TestTermFiles(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	s.write("notes.txt", "mine")
	s.write("glossary/terms", "mine")
	s.addTerm("a", "d")
	if got := s.git("status", "--porcelain"); got != "?? glossary/\n?? notes.txt\n" {
		t.Errorf("status %q", got)
	}
	s.write("terms/stray", "x")
	s.fails("uncommitted", "term", "add", "b", "--description", "d", "-m", "m")
	s.fails("uncommitted", "new", "--text", "a", "-m", "m")
	s.fails("uncommitted", "recover")
	s.ok("recover", "--discard")
	if got := s.git("status", "--porcelain"); got != "?? glossary/\n?? notes.txt\n" {
		t.Errorf("after recover %q", got)
	}
	// The hooks reject a commit of terms made without shall.
	s.git("rm", "-q", repo.TermPath("a"))
	out, err := exec.Command("git", "-C", s.dir, "commit", "-qm", "plain").CombinedOutput()
	if err == nil || !strings.Contains(string(out), "shall") {
		t.Errorf("the hook let it pass: %v %s", err, out)
	}

	fresh := newSandbox(t)
	fresh.write("terms/own", "x")
	if code, _, errOut := fresh.run("init"); code != ExitFailed ||
		!strings.Contains(errOut, "terms/own") || fresh.read("terms/own") != "x" {
		t.Errorf("init: %d %s", code, errOut)
	}
}

// Anchors: c391dbac-bd4b-42d9-8df4-f51d6897d73a:
// 81df482d6d0a77890488c216ba82f220d1e22eb346c03e6d692798a8df6d55bd
// 4aa6402f-8808-4e7e-b5d1-55f18ad7b253:
// a0472b147040cdb4d197e6794495e16b9d00ec3da5a67b55eb24a164766c7353
// 5ec0efc1-4f86-49f8-a986-107fafd641f1:
// ad40e7ef49ecb34ac3725d95f1c2ca9ab5623bd382725ad12e02d7c24442eeda
// 31763df8-7dc6-4bc3-ab3b-63ad46380914:
// 858dde861ed6ba6906854ccc410ea09c0c0e85b87d3c69d32c2ec9f9614da2ca
// 1032f340-2df2-4c41-8cf4-9be583f1a989:
// 2be2f92ddcf26ac601847a9243ffa1d27193c42ed5a6845de241641573ba012c
func TestPartnerTerms(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	base := s.product("base")
	base.addTerm("Channel", "A radio channel.", "--abbreviation", "CH")
	base.ok("term", "remove", "MAY", "-m", "m")
	s.ok("term", "remove", "MUST", "-m", "m")
	s.ok("remote", "add", "base", base.dir)
	s.addTerm("channel", "An air channel.")

	const theirs = "base/Channel,base/MUST,base/MUST NOT,base/SHOULD,base/SHOULD NOT"
	list := s.terms()
	want := "channel,MAY,MUST NOT,SHOULD,SHOULD NOT," + theirs
	if list.names() != want || list.Removed != 2 {
		t.Errorf("list %q, %d removed", list.names(), list.Removed)
	}
	if got := s.terms("show", "Channel").names(); got != "channel,base/Channel" {
		t.Errorf("shown %q", got)
	}
	if got := s.terms("show", "ch").names(); got != "base/Channel" {
		t.Errorf("shown %q", got)
	}
	if out := s.ok("term"); !strings.Contains(out, "PARTNER") {
		t.Errorf("table %q", out)
	}
	s.fails("read-only", "term", "modify", "CH", "--description", "d", "-m", "m")
	s.fails("read-only", "term", "remove", "CH", "-m", "m")
	if got := s.generated(); !strings.Contains(got, " 5 terms, 5 terms of partners.\n") {
		t.Errorf("prime %q", got)
	}
}
