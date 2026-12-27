package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/hgn/shall/internal/repo"
)

const (
	schemaDir = "../../schema"
	base      = "file:///shall/" // only resolves the references between the files
)

// schemas compiles all schemas of the standard. The strict ones refuse keys that
// are not described, so that the description cannot fall behind the tool, while
// the published ones stay open for later additions.
var schemas = sync.OnceValues(func() (map[string][2]*jsonschema.Schema, error) {
	files, err := filepath.Glob(schemaDir + "/*.json")
	if err != nil {
		return nil, err
	}
	out := map[string][2]*jsonschema.Schema{}
	for strict := range 2 {
		c := jsonschema.NewCompiler()
		for _, file := range files {
			data, err := os.ReadFile(file)
			if err != nil {
				return nil, err
			}
			doc, err := jsonschema.UnmarshalJSON(strings.NewReader(string(data)))
			if err != nil {
				return nil, err
			}
			if strict == 1 {
				closeObjects(doc)
			}
			if err := c.AddResource(base+filepath.Base(file), doc); err != nil {
				return nil, err
			}
		}
		for _, file := range files {
			s, err := c.Compile(base + filepath.Base(file))
			if err != nil {
				return nil, err
			}
			name := strings.TrimSuffix(filepath.Base(file), ".json")
			pair := out[name]
			pair[strict] = s
			out[name] = pair
		}
	}
	return out, nil
})

func closeObjects(v any) {
	switch v := v.(type) {
	case map[string]any:
		for _, child := range v {
			closeObjects(child)
		}
		if _, ok := v["properties"].(map[string]any); ok {
			v["unevaluatedProperties"] = false
		}
	case []any:
		for _, child := range v {
			closeObjects(child)
		}
	}
}

// validated records which commands have had output checked.
var validated sync.Map

// validate checks the output of a call with --json against its schema. The test
// helper calls it for every such call.
func validate(t *testing.T, args []string, code int, stdout string) {
	t.Helper()
	in, _ := parse(Env{Stdin: strings.NewReader("")}, args)
	if !in.has("--json") || in.has("--help") || in.has("-h") {
		return
	}
	all, err := schemas()
	if err != nil {
		t.Fatalf("schemas: %v", err)
	}
	dec := json.NewDecoder(strings.NewReader(stdout))
	var raw json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		t.Fatalf("shall %q: %v in %q", args, err, stdout)
	}
	if _, err := dec.Token(); err != io.EOF {
		t.Fatalf("shall %q: more than one JSON value: %q", args, stdout)
	}
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	name := strings.ReplaceAll(in.name, " ", "-")
	// "snapshot new" is an action with an output of its own.
	if in.name == "snapshot" && len(in.args) > 0 && in.args[0] == "new" {
		name = "snapshot-new"
	}
	// So are the actions that change a term.
	if in.name == "term" && len(in.args) > 0 && in.args[0] != "show" {
		name = "term-change"
	}
	if code == ExitFailed {
		validated.Store("error "+name, true)
		name = "error"
	} else {
		validated.Store(name, true)
	}
	for _, s := range all[name] {
		if s == nil {
			t.Fatalf("shall %q: there is no schema %s", args, name)
		}
		if err := s.Validate(doc); err != nil {
			t.Errorf("shall %q: output does not match schema %s: %v\n%s", args, name, err, stdout)
			return
		}
	}
}

// Every command writes output that matches its schema. Other tests add the
// outputs of their cases, this one makes sure that no command is left out.
func TestSchemas(t *testing.T) {
	t.Parallel()
	tm := newTeam(t)
	a, b := tm.a, tm.b
	j := func(code int, args ...string) reply { t.Helper(); return a.json(code, args...) }

	// Empty lists and values.
	for _, args := range [][]string{
		{"init"}, {"list"}, {"group"}, {"label"}, {"field"}, {"remote"}, {"check"},
		{"check", "--history"}, {"plumbing", "branch"}, {"plumbing", "fetch"},
		{"plumbing", "push"},
	} {
		j(ExitOK, args...)
	}
	j(ExitOK, "group", "add", "gui:left")
	j(ExitOK, "label", "add", "ui")
	j(ExitOK, "label", "add", "ui")
	j(ExitOK, "field", "add", "x-n", "--type", "integer", "--default", "0")
	j(ExitOK, "field", "add", "x-b", "--type", "boolean", "--default", "false", "--content")

	j(ExitOK, "term", "add", "Radio channel", "--description", "d", "--abbreviation", "RC",
		"-m", "m")
	j(ExitOK, "term", "modify", "rc", "--description", "e", "-m", "m")
	j(ExitOK, "term", "remove", "rc", "-m", "m")
	j(ExitOK, "term")
	j(ExitOK, "term", "--all")
	j(ExitOK, "term", "show", "Radio Channel", "--log")
	j(ExitFailed, "term", "show", "nothing")
	j(ExitFailed, "term", "remove", "nothing", "-m", "m")
	first := j(ExitOK, "new", "--text", "a", "-m", "m").Changed[0].ID
	second := j(ExitOK, "new", "--text", "b", "--formal", "f", "--formal-language", "cel",
		"--x-b", "true", "--x-n", "2", "--group", "gui", "--labels", "ui", "--rationale", "r",
		"-m", "m").Changed[0].ID
	old := first + ":" + j(ExitOK, "show", first).Requirement["version"].(string)
	j(ExitOK, "link", second, "depends-on", first, "-m", "m")
	j(ExitOK, "modify", first, "--text", "a2", "-m", "m")
	a.write("../img.png", "png")
	j(ExitOK, "attach", first, "../img.png", "--description", "d", "-m", "m")
	j(ExitOK, "attach", first, "../img.png", "--description", "d", "--content", "--name", "c",
		"-m", "m")
	for _, id := range []string{first, second} {
		j(ExitOK, "show", id)
		j(ExitOK, "show", id, "--full", "--log", "--versions")
	}
	j(ExitOK, "show", first, "--attachment", "c")
	j(ExitOK, "list", "--all", "--full")
	j(ExitOK, "list", "--filter", `req.status == "draft"`)
	j(ExitOK, "diff", old, first)
	j(ExitFindings, "outdated", old, "zzzz:ffff")
	j(ExitOK, "detach", first, "c", "-m", "m")
	j(ExitOK, "unlink", second, "depends-on", first, "-m", "m")
	a.stdin = "modify " + first + " --status active\n"
	j(ExitOK, "plumbing", "apply", "-m", "m")
	a.stdin = ""

	j(ExitOK, "sync")
	b.ok("sync")
	b.ok("modify", first, "--status", "retired", "-m", "theirs")
	b.ok("sync")
	j(ExitOK, "modify", first, "--rationale", "mine", "-m", "mine")
	j(ExitFindings, "sync")
	j(ExitOK, "sync", "--theirs", first, "-m", "decided")

	branch := strings.TrimSpace(a.git("branch", "--show-current"))
	j(ExitOK, "plumbing", "branch", "side")
	j(ExitOK, "modify", second, "--rationale", "side", "-m", "side")
	j(ExitOK, "plumbing", "branch", branch)
	j(ExitOK, "modify", second, "--rationale", "main", "-m", "main")
	j(ExitFindings, "plumbing", "merge", "side")
	j(ExitOK, "plumbing", "merge", "side", "--mine", second, "-m", "m")

	other := initialized(t)
	j(ExitOK, "remote", "add", "p", other.dir)
	j(ExitOK, "remote", "update", "p")
	j(ExitOK, "remote")
	j(ExitOK, "remote", "remove", "p")

	a.write(".gitignore", "")
	j(ExitOK, "recover", "--dry-run")
	j(ExitOK, "recover")
	parent := a.at(filepath.Dir(a.dir))
	parent.json(ExitOK, "clone", tm.hub, "c")

	j(ExitOK, "snapshot")
	j(ExitOK, "snapshot", "new", "--name", "v1", "--description", "d")
	j(ExitOK, "modify", first, "--status", "retired", "-m", "m")
	j(ExitOK, "new", "--text", "later", "-m", "m")
	j(ExitOK, "remote", "add", "p", other.dir)
	j(ExitOK, "snapshot", "new", "--name", "v2")
	j(ExitOK, "snapshot")
	j(ExitOK, "list", "--all")
	j(ExitOK, "list", "--snapshot", "v1", "--all", "--full")
	j(ExitOK, "show", first, "--snapshot", "v1", "--full")
	j(ExitOK, "diff", "--since-snapshot", "v1")
	j(ExitOK, "diff", "--since-snapshot", "v1", "--until-snapshot", "v2")
	j(ExitOK, "diff", "--since-commit", strings.TrimSpace(a.git("rev-parse", "HEAD")))
	j(ExitFindings, "outdated", "--snapshot", "v2", first+":ffff")
	j(ExitFailed, "snapshot", "new", "--name", "v1")

	// Errors: one of each command, and the ones that are not about a command.
	outside := a.at(t.TempDir())
	for name := range commands {
		args := append(strings.Fields(name), "a", "b", "c", "d", "--json")
		code, out, _ := outside.run(args...)
		if code != ExitFailed {
			t.Errorf("%s: exit %d %s", name, code, out)
		}
	}
	j(ExitFailed, "frob")
	j(ExitFailed)
	j(ExitFailed, "plumbing")
	if r := j(ExitFailed, "link", first, "refines", first, "-m", "m"); len(r.Error.Errors) == 0 {
		t.Error("no findings in the error")
	}

	files, err := schemas()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"common", "error"}
	for _, name := range append(slices.Collect(maps.Keys(commands)), "snapshot new", "term change") {
		file := strings.ReplaceAll(name, " ", "-")
		keys := []string{file, "error " + file}
		if name == "prime" || name == "graph" {
			keys = keys[1:] // no JSON form, so no schema of their own
		} else {
			want = append(want, file)
		}
		for _, key := range keys {
			if _, ok := validated.Load(key); !ok {
				t.Errorf("no output validated: %s", key)
			}
		}
	}
	slices.Sort(want)
	if got := slices.Sorted(maps.Keys(files)); !slices.Equal(got, want) {
		t.Errorf("schema files %v, want %v", got, want)
	}
}

// The files in schema/ are the attachments of the requirements about JSON. Run
// with SHALL_REQUIREMENTS set to their repository to compare both, and the
// testdata with the examples. See mjvytzrrqtvxsqhp:
// ffc791d9426cdbf9ddf55f7b039e22a7757eaa5cd311b531ef5508126b4d64e4.
func TestSchemasAreAttached(t *testing.T) {
	t.Parallel()
	dir := os.Getenv("SHALL_REQUIREMENTS")
	if dir == "" {
		t.Skip("SHALL_REQUIREMENTS is not set")
	}
	shall := func(args ...string) []byte {
		// The test binary is shall, see TestMain.
		cmd := exec.Command(os.Args[0], args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "SHALL_TEST_MAIN=1")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("shall %q: %v", args, err)
		}
		return out
	}
	var list struct {
		Requirements []struct {
			ID         string
			Content    struct{ Attachment []repo.Attachment }
			Attachment []repo.Attachment
		}
	}
	data := shall("list", "--group", "interface:json", "--full", "--json")
	if err := json.Unmarshal(data, &list); err != nil {
		t.Fatal(err)
	}
	attached := map[string]bool{}
	for _, r := range list.Requirements {
		for _, a := range slices.Concat(r.Content.Attachment, r.Attachment) {
			attached[a.Name+".json"] = true
			local, err := os.ReadFile(filepath.Join(schemaDir, a.Name+".json"))
			if err != nil {
				t.Error(err)
			} else if !bytes.Equal(local, shall("show", r.ID, "--attachment", a.Name)) {
				t.Errorf("schema/%s.json differs from the attachment of %s", a.Name, r.ID)
			}
		}
	}
	// The default terms are embedded as they are attached.
	local, err := os.ReadFile(filepath.Join("..", "repo", "default-terms.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(local, shall("show", "kssrnhpzrwyvvgwx", "--attachment",
		"default-terms")) {
		t.Error("default-terms.json differs from the attachment")
	}
	// So are the examples that tests read.
	examples := map[string]string{
		"requirement.toml":      "pywrrwwnmjxyvxhk",
		"first-entry.txt":       "ryrkmwspxszhjvxv",
		"log.toml":              "ryrkmwspxszhjvxv",
		"canonical.txt":         "xtxjrkhnsptgppwx",
		"config.toml":           "xtxjrkhnsptgppwx",
		"meta.toml":             "xtxjrkhnsptgppwx",
		"refs.txt":              "xtxjrkhnsptgppwx",
		"version-examples.json": "sqttjzkkntphqvvq",
		"shall.toml":            "txnpqzrjpvsghjzs",
	}
	testdata := filepath.Join("..", "repo", "testdata")
	for file, id := range examples {
		local, err := os.ReadFile(filepath.Join(testdata, file))
		if err != nil {
			t.Fatal(err)
		}
		name := strings.TrimSuffix(file, filepath.Ext(file))
		if !bytes.Equal(local, shall("show", id, "--attachment", name)) {
			t.Errorf("testdata/%s differs from the attachment of %s", file, id)
		}
	}
	if stored, err := os.ReadDir(testdata); err != nil || len(stored) != len(examples) {
		t.Errorf("testdata holds %d files, %d are compared: %v", len(stored), len(examples), err)
	}
	files, err := os.ReadDir(schemaDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if !attached[f.Name()] {
			t.Errorf("schema/%s is not attached to a requirement", f.Name())
		}
	}
}
