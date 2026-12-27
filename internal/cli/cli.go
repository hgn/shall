// Package cli implements the shall command.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/hgn/shall/internal/gitx"
	"github.com/hgn/shall/internal/partner"
	"github.com/hgn/shall/internal/repo"
)

// Exit codes of all commands.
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
	// Terminal states that Stdout is a terminal, StdinTerminal that Stdin is
	// one.
	Terminal      bool
	StdinTerminal bool
	// Width is the number of columns of the terminal, 0 if there is none.
	Width int
}

const usage = `usage: shall <command> [arguments] [--json]

read:
  show <id or anchor> [--full] [--log] [--versions]
  show <id or anchor> --attachment <name>
  show <id> --snapshot <snapshot> [--full]
  list [--filter <expr>] [--group <group>] [--labels <labels>] [--snapshot <snapshot>]
       [--all] [--full]
  graph [--filter <expr>] [--group <group>] [--labels <labels>] [--snapshot <snapshot>]
        [--all]       writes an interactive HTML page, redirect it to a file
  diff <anchor> <anchor>
  diff --since-snapshot <snapshot> | --since-commit <commit> | --since-branch <branch>
       [--until-snapshot <snapshot> | --until-commit <commit> | --until-branch <branch>]
  snapshot
  check [--history]
  prime
  outdated [--snapshot <snapshot> | --commit <commit> | --branch <branch>]
           <anchor>... | -
  term [--all]
  term show <term> [--log]

write:
  init [<directory>] [--object-format sha1|sha256]
  new --text <text> [<field option>]... -m <message>
  modify <id> <field option>... -m <message>
  link <id> refines|depends-on|replaces <id> -m <message>
  unlink <id> refines|depends-on|replaces <id> -m <message>
  attach <id> <file> --description <text> [--content] [--name <name>] [--type <type>]
         -m <message>
  detach <id> <name> -m <message>
  group [add|remove <group>]
  label [add|remove <label>]
  field [add <name> --type <type> --default <value> [--content] | remove <name>]
  snapshot new --name <name> [--description <text>]
  term add <term> --description <text> [--abbreviation <text>] -m <message>
  term modify <term> [--description <text>] [--abbreviation <text>] -m <message>
  term remove <term> -m <message>
  recover [--history] [--discard] [--dry-run]

exchange:
  clone <url> [<directory>]
  sync [<url>] [--mine <ids>] [--theirs <ids>] [<field option>]...
       [--mine-term <term>]... [--theirs-term <term>]... [--description <text>]
       [--abbreviation <text>] [-m <message>]
  remote [add <name> <url> | remove <name> | update <name> [<commit>] [--accept-rewritten]]

shall --version

Building blocks for programs and special cases: shall plumbing --help

An <id> is 16 letters from ghjkmnpqrstvwxyz, of which 4 or more that are unique
will do. Text output shows 8, and an anchor is <id>:<version>, such as
kgtgtqkm:9ad4.

field options: --text --formal --formal-language --status --group --labels --rationale
               --x-...
A value of - is read from standard input.
AI agents and programs use --json. Text output is for people and may change.
Exit codes: 0 success, 1 findings or conflicts, 2 the command failed.
`

// result is what a successful command produces.
type result struct {
	json map[string]any
	text strings.Builder
	code int
	raw  []byte // replaces text for the bytes of an attachment
	// remind is set for write commands and check, see reminder.
	remind bool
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
	run    func(context.Context, *invocation) (*result, error)
	flags  []string
	fields bool // accepts the field options
}

var commands map[string]command

func init() {
	commands = map[string]command{
		"init":   {run: runInit, flags: []string{"-m", "--object-format"}},
		"new":    {run: runNew, flags: []string{"-m"}, fields: true},
		"modify": {run: runModify, flags: []string{"-m"}, fields: true},
		"link":   {run: runLink, flags: []string{"-m"}},
		"unlink": {run: runUnlink, flags: []string{"-m"}},
		"attach": {run: runAttach, flags: []string{
			"-m", "--description", "--content", "--name", "--type"}},
		"detach": {run: runDetach, flags: []string{"-m"}},
		"group":  {run: runGroup, flags: []string{"-m"}},
		"label":  {run: runLabel, flags: []string{"-m"}},
		"field": {run: runField, flags: []string{
			"-m", "--type", "--default", "--content"}},
		"recover": {run: runRecover, flags: []string{
			"-m", "--discard", "--dry-run", "--history"}},
		"clone": {run: runClone},
		"sync": {run: runSync, flags: []string{"-m", "--mine", "--theirs", "--mine-term",
			"--theirs-term", "--description", "--abbreviation"}, fields: true},
		"remote": {run: runRemote, flags: []string{"-m", "--accept-rewritten"}},
		"show": {run: runShow, flags: []string{
			"--full", "--log", "--versions", "--attachment", "--snapshot"}},
		"list": {run: runList, flags: []string{
			"--group", "--labels", "--filter", "--snapshot", "--all", "--full"}},
		"graph": {run: runGraph, flags: []string{
			"--group", "--labels", "--filter", "--snapshot", "--all"}},
		"diff": {run: runDiff, flags: []string{
			"--since-snapshot", "--since-commit", "--since-branch",
			"--until-snapshot", "--until-commit", "--until-branch"}},
		"snapshot": {run: runSnapshot, flags: []string{"-m", "--name", "--description"}},
		"check":    {run: runCheck, flags: []string{"--history"}},
		"outdated": {run: runOutdated, flags: []string{"--snapshot", "--commit", "--branch"}},
		"prime":    {run: runPrime},
		"term": {run: runTerm, flags: []string{
			"-m", "--all", "--log", "--description", "--abbreviation"}},

		"plumbing apply":  {run: runApply, flags: []string{"-m"}},
		"plumbing branch": {run: runBranch, flags: []string{"--worktree"}},
		"plumbing merge": {run: runMerge, flags: []string{"-m", "--mine", "--theirs",
			"--mine-term", "--theirs-term", "--description", "--abbreviation"}, fields: true},
		"plumbing fetch": {run: runFetch},
		"plumbing push":  {run: runPush},
	}
}

// options says of every known option whether it takes a value. Options named
// "--x-..." are custom fields and take one too.
var options = map[string]bool{
	"-m": true, "--text": true, "--formal": true, "--formal-language": true,
	"--status": true, "--group": true, "--labels": true, "--rationale": true,
	"--description": true, "--name": true, "--type": true, "--default": true,
	"--attachment": true, "--filter": true, "--object-format": true,
	"--since-snapshot": true, "--since-commit": true, "--until-snapshot": true,
	"--until-commit": true, "--since-branch": true, "--until-branch": true, "--commit": true, "--branch": true,
	"--snapshot": true, "--abbreviation": true, "--mine-term": true, "--theirs-term": true,
	"--mine": true, "--theirs": true, "--worktree": true, "--accept-rewritten": false,
	"--content": false, "--discard": false, "--dry-run": false, "--history": false, "--log": false, "--versions": false,
	"--version": false, "--all": false, "--full": false, "--json": false, "--help": false, "-h": false,
}

var fieldOptions = []string{
	"--text", "--formal", "--formal-language", "--status", "--group", "--labels", "--rationale",
}

// repeatable are the options that can be given several times, see
// zvkmsngpvmjqgsww:
// 49531fe3443203f8fccdf80f4c599006a998cc66c4991f397e2622676b9f144e.
var repeatable = []string{"--mine-term", "--theirs-term"}

// invocation is one parsed command line.
type invocation struct {
	env   Env
	name  string
	args  []string
	flags map[string]string
	// repeated holds every value of the repeatable options.
	repeated map[string][]string
	line     []string // the command as typed, without --json
	stdin    bool     // standard input has been used

	warnings []repo.Finding
	ids      []string // of the repository, to shorten them in findings
}

func (in *invocation) has(flag string) bool {
	_, ok := in.flags[flag]
	return ok
}

func (in *invocation) flag(name string) (string, bool) {
	v, ok := in.flags[name]
	return v, ok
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

// parse reads the whole command line even after a mistake, so that --json is
// honored in the report of it. Options and arguments may come in any order.
func parse(env Env, args []string) (in *invocation, err error) {
	in = &invocation{env: env, flags: map[string]string{},
		repeated: map[string][]string{}}
	fail := func(e error) {
		if err == nil {
			err = e
		}
	}
	var given []string
	literal := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		isFlag := !literal && (strings.HasPrefix(a, "--") || a == "-m" || a == "-h")
		if a != "--json" {
			in.line = append(in.line, word(a))
		}
		switch {
		case a == "--" && !literal:
			literal = true
		case !isFlag && in.name == "":
			in.name = a
		case !isFlag && in.name == "plumbing":
			in.name += " " + a
		case !isFlag:
			in.args = append(in.args, a)
		default:
			name, value, inline := strings.Cut(a, "=")
			if name == "--message" {
				name = "-m"
			}
			takesValue, ok := options[name]
			if !ok && strings.HasPrefix(name, "--x-") {
				takesValue, ok = true, true
			}
			switch {
			case name == "--against":
				fail(failf("unknown option %q, use --snapshot, --commit or --branch", name))
				continue
			case !ok:
				fail(failf("unknown option %q", name))
				continue
			case !takesValue && inline:
				fail(failf("%s takes no value", name))
			case takesValue && !inline:
				if i++; i == len(args) {
					fail(failf("%s needs a value", name))
					continue
				}
				value = args[i]
				in.line = append(in.line, word(value))
			}
			if slices.Contains(repeatable, name) {
				in.repeated[name] = append(in.repeated[name], value)
				if in.has(name) {
					continue
				}
			}
			if in.has(name) {
				fail(failf("%s is given twice", name))
				continue
			}
			in.flags[name] = value
			given = append(given, name)
		}
	}
	if in.has("--help") || in.has("-h") || in.name == "" {
		return in, err
	}
	if in.name == "plumbing" {
		return in, failf("usage: shall plumbing <command>, see shall plumbing --help")
	}
	cmd, ok := commands[in.name]
	if !ok {
		return in, failf("unknown command %q, see shall --help", in.name)
	}
	for _, name := range given {
		isField := slices.Contains(fieldOptions, name) || strings.HasPrefix(name, "--x-")
		if name != "--json" && !slices.Contains(cmd.flags, name) && !(cmd.fields && isField) {
			fail(failf("%s is not an option of shall %s", name, in.name))
		}
	}
	return in, err
}

// word quotes an argument where the command line would be unreadable without.
func word(s string) string {
	if s == "" || strings.ContainsFunc(s, unicode.IsSpace) {
		return strconv.Quote(s)
	}
	return s
}

// Run executes one command line and returns the exit code.
func Run(ctx context.Context, env Env, args []string) int {
	in, err := parse(env, args)
	asJSON := in.has("--json")
	switch {
	case err == nil && in.has("--version") && in.name == "":
		if asJSON {
			return report(env, asJSON, failf("shall --version prints text only"), nil)
		}
		fmt.Fprint(env.Stdout, versionText())
		return ExitOK
	case in.has("--help") || in.has("-h"):
		text := usage
		if strings.HasPrefix(in.name, "plumbing") {
			text = plumbingUsage
		}
		fmt.Fprint(env.Stdout, text)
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
		return report(env, asJSON, err, in.ids)
	}
	// Only after success, a command that fails changes nothing.
	if in.writes() {
		if git, err := root(ctx, env); err == nil {
			in.renewHooks(context.WithoutCancel(ctx), git)
		}
	}

	if len(in.warnings) > 0 {
		res.json["errors"] = in.warnings
	}
	if res.remind {
		remind(ctx, env, res)
	}
	// All short forms of one output are equally long.
	texts := []string{res.text.String()}
	for _, key := range []string{"errors", "notices"} {
		findings, _ := res.json[key].([]repo.Finding)
		for _, f := range findings {
			texts = append(texts, f.Message)
		}
	}
	for _, f := range in.warnings {
		texts = append(texts, findingText(f, in.ids))
	}
	expand := repo.Expander(texts...)
	for _, f := range in.warnings {
		fmt.Fprintf(env.Stderr, "error: %s\n", expand(findingText(f, in.ids)))
	}
	for _, key := range []string{"errors", "notices"} {
		if findings, ok := res.json[key].([]repo.Finding); ok {
			res.json[key] = expanded(findings, expand)
		}
	}
	out := res.raw
	if out == nil {
		out = []byte(expand(res.text.String()))
	}
	if asJSON {
		err = writeJSON(env.Stdout, res.json)
	} else {
		_, err = env.Stdout.Write(out)
	}
	if err != nil {
		fmt.Fprintln(env.Stderr, "shall:", err)
		return ExitFailed
	}
	return res.code
}

// versionText names the program and the version of the specification it knows.
func versionText() string {
	version := "unknown"
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		version = info.Main.Version
	}
	return fmt.Sprintf("shall %s\nspec-version %s\n", version, repo.SpecVersion)
}

// expanded returns findings with the short forms in their messages.
func expanded(findings []repo.Finding, expand func(string) string) []repo.Finding {
	out := slices.Clone(findings)
	for i := range out {
		out[i].Message = expand(out[i].Message)
	}
	return out
}

// remind adds what has not been exchanged with the origin. It is a courtesy,
// so a failure to count is only mentioned.
func remind(ctx context.Context, env Env, res *result) {
	git, err := root(ctx, env)
	if err != nil {
		return
	}
	u, err := reminder(ctx, git)
	if err != nil {
		fmt.Fprintln(env.Stderr, "shall: cannot count what is not exchanged:", err)
	}
	if u == nil {
		return
	}
	res.json["sync-needed"] = u
	var parts []string
	if u.Unsent > 0 {
		parts = append(parts, plural(u.Unsent, "change", "changes")+" not sent")
	}
	if u.Unmerged > 0 {
		parts = append(parts, plural(u.Unmerged, "change", "changes")+" not merged")
	}
	res.printf("%s, run: shall sync\n", strings.Join(parts, ", "))
}

// report adds errors to a result that succeeds nevertheless.
func (r *result) report(errs []repo.Finding) {
	if len(errs) == 0 {
		return
	}
	r.json["errors"] = errs
	for _, f := range errs {
		r.printf("error: %s\n", findingText(f, nil))
	}
}

// unique drops findings that were reported already.
func unique(findings []repo.Finding) []repo.Finding {
	var out []repo.Finding
	seen := map[string]bool{}
	for _, f := range findings {
		key := f.Code + f.Message + strings.Join(f.IDs, ",") + strings.Join(f.Terms, ",")
		if !seen[key] {
			seen[key] = true
			out = append(out, f)
		}
	}
	return out
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func report(env Env, asJSON bool, err error, ids []string) int {
	var f *failure
	if !errors.As(err, &f) {
		f = &failure{message: err.Error()}
		if errors.Is(err, repo.ErrUnknown) {
			f.message += " (see shall list)"
		}
	}
	texts := []string{f.message}
	for _, e := range f.errors {
		texts = append(texts, e.Message, findingText(e, ids))
	}
	expand := repo.Expander(texts...)
	if asJSON {
		body := map[string]any{"message": expand(f.message)}
		if len(f.errors) > 0 {
			body["errors"] = expanded(f.errors, expand)
		}
		if err := writeJSON(env.Stdout, map[string]any{"error": body}); err != nil {
			fmt.Fprintln(env.Stderr, "shall:", err)
		}
		return ExitFailed
	}
	fmt.Fprintln(env.Stderr, "shall:", expand(f.message))
	for _, e := range f.errors {
		fmt.Fprintf(env.Stderr, "error: %s\n", expand(findingText(e, ids)))
	}
	return ExitFailed
}

// findingText is a finding as a line of text. all are the IDs of the repository.
func findingText(f repo.Finding, all []string) string {
	var ids []string
	for _, id := range f.IDs {
		ids = append(ids, repo.MarkID(id, all))
	}
	if len(ids) == 0 {
		return f.Code + "  " + f.Message
	}
	return strings.Join(ids, ",") + "  " + f.Code + "  " + f.Message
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

// load reads and checks the working tree for a command that only outputs
// requirements and does not change it. The findings are for the command to
// report, see concern. Terms are not read, so that they do not slow it down.
func (in *invocation) load(ctx context.Context) (*repo.Repository, []repo.Finding, error) {
	return in.loadFiles(ctx, false)
}

func (in *invocation) loadFiles(ctx context.Context, terms bool) (
	*repo.Repository, []repo.Finding, error,
) {
	git, err := root(ctx, in.env)
	if err != nil {
		return nil, nil, err
	}
	r, errs, _, err := loadWorktree(ctx, git, terms, true)
	if err == nil {
		in.ids = r.AllIDs()
	}
	return r, errs, err
}

// loadWorktree reads and checks the files. With committed, the snapshots are
// those of the commit that is checked out, as every command that looks for one
// has to see them, see xqxxgjxqthgprgxy:
// 985200e799f8eb03682cb9e27d2c05d2d673f3c3ec361878e7e0d00b11ce7b4f.
func loadWorktree(ctx context.Context, git gitx.Repo, terms, committed bool) (
	*repo.Repository, []repo.Finding, []repo.Finding, error,
) {
	store, err := partner.Open(ctx, git)
	if err != nil {
		return nil, nil, nil, err
	}
	files := repo.Files
	if !terms {
		files, store.SkipTerms = repo.RequirementFiles, true
	}
	snap, err := repo.ReadDir(git.Dir, files)
	if err != nil {
		return nil, nil, nil, err
	}
	if committed {
		if err := committedSnapshots(ctx, git, snap); err != nil {
			return nil, nil, nil, err
		}
	}
	r, errs, notices, err := repo.Load(snap, store.Resolver(ctx))
	return r, errs, notices, err
}

// committedSnapshots replaces the snapshot files of the tree by those of HEAD.
func committedSnapshots(ctx context.Context, git gitx.Repo, snap repo.Tree) error {
	maps.DeleteFunc(snap, func(path string, _ []byte) bool {
		return strings.HasPrefix(path, repo.SnapshotsDir+"/")
	})
	if !git.HasCommits(ctx) {
		return nil
	}
	head, err := git.Tree(ctx, "HEAD", repo.SnapshotsDir)
	if err != nil {
		return err
	}
	maps.Copy(snap, head)
	return nil
}

// concern keeps the errors that a reading command has to report: those of the
// repository as a whole and those of the requirements it outputs.
func (in *invocation) concern(errs []repo.Finding, ids ...string) {
	for _, f := range errs {
		if len(f.IDs) == 0 && len(f.Terms) == 0 || slices.ContainsFunc(f.IDs, func(id string) bool {
			return slices.Contains(ids, id)
		}) {
			in.warnings = append(in.warnings, f)
		}
	}
}

// concernTerms is concern for a command that outputs terms. It keeps the errors
// of the terms that are output and of the damaged ones that hidden accepts,
// which the command cannot output, see yjvwjkypxzzrnzpq:
// b283f042ad8c231684c6632946762cd4b36d584ec40d569370329ff7c6265915.
func (in *invocation) concernTerms(r *repo.Repository, errs []repo.Finding, output []string,
	hidden func(term string) bool) {

	for _, f := range errs {
		if len(f.IDs) == 0 && len(f.Terms) == 0 || slices.ContainsFunc(f.Terms, func(t string) bool {
			own := r.Terms[repo.Fold(t)]
			damaged := own == nil || !own.Sound()
			return slices.Contains(output, t) || damaged && hidden(t)
		}) {
			in.warnings = append(in.warnings, f)
		}
	}
}

// resolve is repo.Resolve, but explains an unknown ID by the errors that may
// have made a requirement unreadable.
func resolve(r *repo.Repository, errs []repo.Finding, arg string) (
	*repo.Requirement, string, error,
) {
	req, version, err := r.Resolve(arg)
	if errors.Is(err, repo.ErrUnknown) && len(errs) > 0 {
		return nil, "", &failure{message: err.Error(), errors: errs}
	}
	return req, version, err
}
