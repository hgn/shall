// Package cli implements the shall command.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"shall/internal/gitx"
	"shall/internal/repo"
)

// Exit codes of section 8.7.
const (
	ExitOK       = 0
	ExitFindings = 1
	ExitFailed   = 2
)

// Env is what a command sees of its surroundings.
type Env struct {
	Dir    string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	Getenv func(string) string
}

const usage = `usage: shall <command> [arguments] [--json]

read:
  show <id or anchor> [--log] [--versions]
  list [--group <group>] [--label <label>]...
  diff <anchor> <anchor>
  check
  outdated [--against <commit or branch>] <anchor>... | -

write:
  init [<directory>]
  new --text <text> [<field> <value>]... -m <message>
  modify <id> <field> <value>... -m <message>
  link <id> refines|depends-on|replaces <id> -m <message>
  unlink <id> refines|depends-on|replaces <id> -m <message>
  group [add|remove <group>]
  label [add|remove <label>]
  field [add <name> --type <type> --default <value> [--content] | remove <name>]

fields: status group labels rationale x-... content.text content.formal
        content.formal-language content.x-...
A value of - is read from standard input. Use -- before values that start with --.
Exit codes: 0 success, 1 findings, 2 the command failed.
`

// result is what a successful command produces.
type result struct {
	json map[string]any
	text strings.Builder
	code int
}

func newResult() *result { return &result{json: map[string]any{}} }

func (r *result) printf(format string, args ...any) { fmt.Fprintf(&r.text, format, args...) }

// failure is an error that carries the findings of failed checks.
type failure struct {
	message string
	errors  []repo.Finding
}

func (f *failure) Error() string { return f.message }

func failf(format string, args ...any) error {
	return &failure{message: fmt.Sprintf(format, args...)}
}

type command struct {
	run   func(context.Context, *invocation) (*result, error)
	flags map[string]bool // flag name -> takes a value
}

var commands = map[string]command{
	"init":   {run: runInit},
	"new":    {run: runNew, flags: map[string]bool{"--text": true, "-m": true}},
	"modify": {run: runModify, flags: map[string]bool{"-m": true}},
	"link":   {run: runLink, flags: map[string]bool{"-m": true}},
	"unlink": {run: runUnlink, flags: map[string]bool{"-m": true}},
	"group":  {run: runGroup, flags: map[string]bool{"-m": true}},
	"label":  {run: runLabel, flags: map[string]bool{"-m": true}},
	"field": {run: runField, flags: map[string]bool{
		"-m": true, "--type": true, "--default": true, "--content": false}},
	"show": {run: runShow, flags: map[string]bool{"--log": false, "--versions": false}},
	"list": {run: runList, flags: map[string]bool{
		"--group": true, "--label": true, "--filter": true}},
	"diff":     {run: runDiff},
	"check":    {run: runCheck},
	"outdated": {run: runOutdated, flags: map[string]bool{"--against": true}},
}

var notImplemented = []string{
	"apply", "branch", "merge", "resolve", "clone", "fetch", "push", "remote", "update",
}

// invocation is one parsed command line.
type invocation struct {
	env   Env
	name  string
	args  []string
	flags map[string][]string
	stdin bool // standard input has been used

	warnings []repo.Finding
}

func (in *invocation) has(flag string) bool { return len(in.flags[flag]) > 0 }

// flag returns the value of a flag that may be given once.
func (in *invocation) flag(name string) (string, bool) {
	v := in.flags[name]
	if len(v) == 0 {
		return "", false
	}
	return v[0], true
}

// value replaces "-" with the content of standard input.
func (in *invocation) value(s string) (string, error) {
	if s != "-" {
		return s, nil
	}
	if in.stdin {
		return "", failf("standard input can only be read once per command")
	}
	in.stdin = true
	data, err := io.ReadAll(in.env.Stdin)
	if err != nil {
		return "", fmt.Errorf("read standard input: %w", err)
	}
	return string(data), nil
}

// normalized reads a value and applies the string rules to it.
func (in *invocation) normalized(what, s string) (string, error) {
	s, err := in.value(s)
	if err != nil {
		return "", err
	}
	n, err := repo.Normalize(s)
	if err != nil {
		return "", failf("%s: %v", what, err)
	}
	return n, nil
}

func (in *invocation) wantArgs(minimum, maximum int, form string) error {
	if len(in.args) < minimum || (maximum >= 0 && len(in.args) > maximum) {
		return failf("usage: shall %s", form)
	}
	return nil
}

func parse(env Env, args []string) (in *invocation, help bool, err error) {
	in = &invocation{env: env, flags: map[string][]string{}}
	var cmd command
	literal := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		isFlag := !literal && (strings.HasPrefix(a, "--") || a == "-m" || a == "-h")
		switch {
		case a == "--" && !literal:
			literal = true
		case !isFlag && in.name == "":
			in.name = a
			if slices.Contains(notImplemented, a) {
				return in, false, failf("%q is not implemented in this prototype", a)
			}
			var ok bool
			if cmd, ok = commands[a]; !ok {
				return in, false, failf("unknown command %q, see shall --help", a)
			}
		case !isFlag:
			in.args = append(in.args, a)
		case a == "--help" || a == "-h":
			return in, true, nil
		case a == "--json":
		default:
			name, value, inline := strings.Cut(a, "=")
			if name == "--message" {
				name = "-m"
			}
			takesValue, ok := cmd.flags[name]
			switch {
			case !ok:
				return in, false, failf("unknown flag %q for this command", name)
			case !takesValue && inline:
				return in, false, failf("%s takes no value", name)
			case takesValue && !inline:
				if i++; i == len(args) {
					return in, false, failf("%s needs a value", name)
				}
				value = args[i]
			}
			if len(in.flags[name]) > 0 && name != "--label" && name != "--group" {
				return in, false, failf("%s is given twice", name)
			}
			in.flags[name] = append(in.flags[name], value)
		}
	}
	return in, false, nil
}

// Run executes one command line and returns the exit code.
func Run(ctx context.Context, env Env, args []string) int {
	asJSON := false
	for _, a := range args {
		if a == "--" {
			break
		}
		asJSON = asJSON || a == "--json"
	}
	in, help, err := parse(env, args)
	switch {
	case help:
		fmt.Fprint(env.Stdout, usage)
		return ExitOK
	case err == nil && in.name == "":
		if !asJSON {
			fmt.Fprint(env.Stderr, usage)
			return ExitFailed
		}
		err = failf("no command given")
	}
	var res *result
	if err == nil {
		res, err = commands[in.name].run(ctx, in)
	}
	if err != nil {
		return report(env, asJSON, err)
	}

	if len(in.warnings) > 0 {
		res.json["errors"] = in.warnings
		for _, f := range in.warnings {
			fmt.Fprintf(env.Stderr, "error: %s: %s\n", f.Code, f.Message)
		}
	}
	if asJSON {
		if err := writeJSON(env.Stdout, res.json); err != nil {
			fmt.Fprintln(env.Stderr, "shall:", err)
			return ExitFailed
		}
	} else if _, err := io.WriteString(env.Stdout, res.text.String()); err != nil {
		fmt.Fprintln(env.Stderr, "shall:", err)
		return ExitFailed
	}
	return res.code
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func report(env Env, asJSON bool, err error) int {
	var f *failure
	if !errors.As(err, &f) {
		f = &failure{message: err.Error()}
		if errors.Is(err, repo.ErrUnknown) {
			f.message += " (see shall list)"
		}
	}
	if asJSON {
		body := map[string]any{"message": f.message}
		if len(f.errors) > 0 {
			body["errors"] = f.errors
		}
		if err := writeJSON(env.Stdout, map[string]any{"error": body}); err != nil {
			fmt.Fprintln(env.Stderr, "shall:", err)
		}
		return ExitFailed
	}
	fmt.Fprintln(env.Stderr, "shall:", f.message)
	for _, e := range f.errors {
		fmt.Fprintf(env.Stderr, "error: %s\n", findingText(e))
	}
	return ExitFailed
}

func findingText(f repo.Finding) string {
	if f.ID == "" {
		return f.Code + "  " + f.Message
	}
	return fmt.Sprintf("%.8s  %s  %s", f.ID, f.Code, f.Message)
}

// root returns the Shall repository that contains the working directory.
func root(ctx context.Context, env Env) (gitx.Repo, error) {
	git, err := gitx.TopLevel(ctx, env.Dir)
	if err != nil {
		return gitx.Repo{}, failf("not a Shall repository: %v", err)
	}
	if _, err := os.Stat(filepath.Join(git.Dir, repo.ConfigFile)); err != nil {
		return gitx.Repo{}, failf("not a Shall repository, there is no %s in %s",
			repo.ConfigFile, git.Dir)
	}
	return git, nil
}

// load reads the working tree for a command that does not change it. Files that
// cannot be parsed stop it, missing partners are passed on as warnings.
func (in *invocation) load(ctx context.Context) (gitx.Repo, *repo.Repository, error) {
	git, err := root(ctx, in.env)
	if err != nil {
		return git, nil, err
	}
	snap, err := repo.ReadDir(git.Dir)
	if err != nil {
		return git, nil, err
	}
	r, err := in.decode(snap)
	return git, r, err
}

func (in *invocation) decode(snap repo.Snapshot) (*repo.Repository, error) {
	r, findings, err := repo.Decode(snap)
	if err != nil {
		return nil, err
	}
	if len(findings) > 0 {
		return nil, &failure{message: "the repository has files that cannot be read",
			errors: findings}
	}
	in.warnings = r.RemoteFindings()
	return r, nil
}
