package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/hgn/shall/internal/merge"
	"github.com/hgn/shall/internal/repo"
)

// values returns the fields of a requirement as the text options take them.
func values(req *repo.Requirement) map[string]string {
	v := map[string]string{
		"status":    req.Status,
		"group":     repo.JoinGroup(req.Group),
		"labels":    strings.Join(req.Labels, ", "),
		"rationale": req.Rationale,
	}
	for _, m := range []map[string]any{req.Fields, req.Content} {
		for name, value := range m {
			if name != "attachment" {
				v[name] = fmt.Sprint(value)
			}
		}
	}
	return v
}

var fieldOrder = []string{"text", "formal", "formal-language", "status", "group", "labels",
	"rationale"}

// differing returns the names of the values that are not the same, standard
// fields first.
func differing(mine, theirs map[string]string) []string {
	names := map[string]bool{}
	for _, m := range []map[string]string{mine, theirs} {
		for name := range m {
			a, inMine := mine[name]
			b, inTheirs := theirs[name]
			if a != b || inMine != inTheirs {
				names[name] = true
			}
		}
	}
	var out []string
	for _, name := range fieldOrder {
		if names[name] {
			out = append(out, name)
			delete(names, name)
		}
	}
	var rest []string
	for name := range names {
		rest = append(rest, name)
	}
	slices.Sort(rest)
	return append(out, rest...)
}

// list is a part of a requirement that is edited line by line.
type list struct {
	name         string
	mine, theirs []string
	apply        func(*repo.Requirement, []string) // lines that are kept
}

// attachmentLine is an attachment as one line, hash says how its hash is
// written.
func attachmentLine(a repo.Attachment, hash func(string) string) string {
	return fmt.Sprintf("%s %s %s %s", a.Name, a.Type, hash(a.Hash), quoted(a.Description))
}

// fileHashes writes the hashes for a file that is read back: at once in a
// length that keeps all of the conflict apart.
func fileHashes(mine, theirs *repo.Requirement) func(string) string {
	var marked []string
	for _, a := range slices.Concat(repo.ContentAttachments(mine.Content),
		repo.ContentAttachments(theirs.Content), mine.Attachments, theirs.Attachments) {
		marked = append(marked, repo.MarkOther(a.Hash))
	}
	expand := repo.Expander(marked...)
	return func(h string) string { return expand(repo.MarkOther(h)) }
}

// lists returns links and attachments in their line form.
func lists(mine, theirs *repo.Requirement, hash func(string) string) []list {
	links := func(req *repo.Requirement) (out []string) {
		for _, l := range req.Links {
			out = append(out, l.String())
		}
		return out
	}
	attachments := func(all []repo.Attachment) (out []string) {
		for _, a := range all {
			out = append(out, attachmentLine(a, hash))
		}
		return out
	}
	kept := func(lines []string, of ...[]repo.Attachment) []repo.Attachment {
		var out []repo.Attachment
		for _, a := range slices.Concat(of...) {
			if slices.Contains(lines, attachmentLine(a, hash)) && !slices.Contains(out, a) {
				out = append(out, a)
			}
		}
		repo.SortAttachments(out)
		return out
	}
	bindingMine := repo.ContentAttachments(mine.Content)
	bindingTheirs := repo.ContentAttachments(theirs.Content)
	return []list{
		{"links", links(mine), links(theirs), func(req *repo.Requirement, lines []string) {
			req.Links = []repo.Link{}
			for _, s := range lines {
				if l, ok := repo.ParseLink(s); ok {
					req.Links = append(req.Links, l)
				}
			}
		}},
		{"binding attachments", attachments(bindingMine), attachments(bindingTheirs),
			func(req *repo.Requirement, lines []string) {
				repo.SetContentAttachments(req.Content, kept(lines, bindingMine, bindingTheirs))
			}},
		{"attachments", attachments(mine.Attachments), attachments(theirs.Attachments),
			func(req *repo.Requirement, lines []string) {
				req.Attachments = kept(lines, mine.Attachments, theirs.Attachments)
			}},
	}
}

func sameSet(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

// differences shows one conflict.
func differences(p *plan, c merge.Conflict) string {
	var b strings.Builder
	mine, theirs := values(c.Mine), values(c.Theirs)
	row := func(side, name, value string) {
		fmt.Fprintf(&b, "  %-6s  %s  %s\n", side, name, value)
	}
	show := func(m map[string]string, name string) string {
		if v, ok := m[name]; ok {
			return quoted(v)
		}
		return "(none)"
	}
	for _, name := range differing(mine, theirs) {
		row("mine", name, show(mine, name))
		row("theirs", name, show(theirs, name))
	}
	for _, l := range lists(c.Mine, c.Theirs, repo.MarkOther) {
		if sameSet(l.mine, l.theirs) {
			continue
		}
		for i, side := range []string{"mine", "theirs"} {
			lines := [][]string{l.mine, l.theirs}[i]
			if len(lines) == 0 {
				row(side, l.name, "(none)")
			}
			for _, line := range lines {
				if parsed, ok := repo.ParseLink(line); ok {
					r := []*repo.Repository{p.mine.side.Repo, p.other.side.Repo}[i]
					line = parsed.Type + " " + r.ShortID(parsed.Target)
				}
				row(side, l.name, line)
			}
		}
	}
	if b.Len() == 0 {
		b.WriteString("  both sides changed it, the fields are the same now\n")
	}
	return b.String()
}

const (
	markMine   = "<<<<<<< mine"
	markMiddle = "======="
	markTheirs = ">>>>>>> theirs"
	heading    = "=== shall: "
)

func lines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// editorFile renders the file that combines both sides in an editor.
func editorFile(id string, c merge.Conflict) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Both sides changed %s. Keep what shall stay under each heading and\n"+
		"# remove the markers. Links and attachments can only be kept or removed.\n", id)
	mine, theirs := values(c.Mine), values(c.Theirs)
	for _, name := range differing(mine, theirs) {
		fmt.Fprintf(&b, "%s%s\n", heading, name)
		block(&b, lines(mine[name]), lines(theirs[name]))
	}
	for _, l := range lists(c.Mine, c.Theirs, fileHashes(c.Mine, c.Theirs)) {
		if sameSet(l.mine, l.theirs) {
			continue
		}
		fmt.Fprintf(&b, "%s%s\n", heading, l.name)
		var common, onlyMine, onlyTheirs []string
		for _, line := range l.mine {
			if slices.Contains(l.theirs, line) {
				common = append(common, line)
			} else {
				onlyMine = append(onlyMine, line)
			}
		}
		for _, line := range l.theirs {
			if !slices.Contains(l.mine, line) {
				onlyTheirs = append(onlyTheirs, line)
			}
		}
		for _, line := range common {
			b.WriteString(line + "\n")
		}
		block(&b, onlyMine, onlyTheirs)
	}
	return b.String()
}

// sections splits an edited file at its headings and refuses markers that are
// left. originals are the values that may contain a line of "=" themselves.
func sections(text string, originals ...string) (map[string][]string, error) {
	out := map[string][]string{}
	current := ""
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if name, ok := strings.CutPrefix(line, heading); ok {
			if _, twice := out[name]; twice {
				return nil, fmt.Errorf("the heading %q is there twice", name)
			}
			current, out[name] = name, []string{}
			continue
		}
		if current != "" {
			out[current] = append(out[current], line)
		}
	}
	// A line of "=" is a marker only if neither value has one of its own.
	ownMiddle := slices.Contains(strings.Split(strings.Join(originals, "\n"), "\n"), markMiddle)
	for _, body := range out {
		for _, line := range body {
			if line == markMine || line == markTheirs || (line == markMiddle && !ownMiddle) {
				return nil, errors.New("a conflict marker is left")
			}
		}
	}
	return out, nil
}

// headings checks that exactly the expected ones are there.
func headings(found map[string][]string, expected []string) error {
	for _, name := range expected {
		if _, ok := found[name]; !ok {
			return fmt.Errorf("the heading %q is missing", name)
		}
	}
	for name := range found {
		if !slices.Contains(expected, name) {
			return fmt.Errorf("unknown heading %q", name)
		}
	}
	return nil
}

func block(b *strings.Builder, mine, theirs []string) {
	for _, l := range slices.Concat([]string{markMine}, mine, []string{markMiddle}, theirs,
		[]string{markTheirs}) {
		b.WriteString(l + "\n")
	}
}

// parseEdited reads the edited file and returns the change it describes.
func parseEdited(text string, c merge.Conflict) (
	func(*repo.Config, *repo.Requirement) error, error,
) {
	mine, theirs := values(c.Mine), values(c.Theirs)
	names := differing(mine, theirs)
	all := lists(c.Mine, c.Theirs, fileHashes(c.Mine, c.Theirs))
	found, err := sections(text, mine["text"], theirs["text"], mine["rationale"],
		theirs["rationale"])
	if err != nil {
		return nil, err
	}
	expected := slices.Clone(names)
	for _, l := range all {
		if !sameSet(l.mine, l.theirs) {
			expected = append(expected, l.name)
		}
	}
	if err := headings(found, expected); err != nil {
		return nil, err
	}

	set := map[string]string{}
	for _, name := range names {
		v, err := repo.Normalize(strings.Join(found[name], "\n"))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		set[name] = v
	}
	kept := map[string][]string{}
	for _, l := range all {
		if sameSet(l.mine, l.theirs) {
			continue
		}
		for _, line := range found[l.name] {
			if line = strings.TrimSpace(line); line == "" {
				continue
			}
			if !slices.Contains(l.mine, line) && !slices.Contains(l.theirs, line) {
				return nil, fmt.Errorf("%s: lines can only be kept or removed, not %q", l.name, line)
			}
			if !slices.Contains(kept[l.name], line) {
				kept[l.name] = append(kept[l.name], line)
			}
		}
	}

	return func(cfg *repo.Config, req *repo.Requirement) error {
		// formal comes before formal-language, as on the command line.
		for _, name := range names {
			value := set[name]
			if f, ok := cfg.Fields[name]; ok {
				_, inMine := mine[name]
				_, inTheirs := theirs[name]
				// Keeping a field one side lacks empty means leaving it out.
				if value == "" && (!inMine || !inTheirs) && f.Type != "string" {
					continue
				}
				if f.Retired {
					continue
				}
			}
			if err := assignOne(cfg, req, name, value); err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
		}
		for _, l := range all {
			if !sameSet(l.mine, l.theirs) {
				l.apply(req, kept[l.name])
			}
		}
		return nil
	}, nil
}

// dialog asks a person about conflicts.
type dialog struct {
	in      *invocation
	message string            // the value of -m, which is not asked for then
	files   map[string]string // requirement ID or term -> temporary file of the editor
}

func (d *dialog) say(format string, args ...any) {
	text := fmt.Sprintf(format, args...)
	fmt.Fprint(d.in.env.Stdout, repo.Expander(text)(text))
}

// readLine reads one line and no further, since an editor may want the rest. It
// gives up if ctx is done, which leaves the reading goroutine to the exit of the
// program.
func (d *dialog) readLine(ctx context.Context) (string, error) {
	type read struct {
		line string
		err  error
	}
	done := make(chan read, 1)
	go func() {
		var line []byte
		var b [1]byte
		for {
			n, err := d.in.env.Stdin.Read(b[:])
			if n == 1 && b[0] != '\n' {
				line = append(line, b[0])
			}
			if (n == 1 && b[0] == '\n') || err != nil {
				done <- read{strings.TrimSpace(string(line)), err}
				return
			}
		}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case r := <-done:
		if errors.Is(r.err, io.EOF) && r.line != "" {
			r.err = nil
		}
		return r.line, r.err
	}
}

// edit opens the editor Git would use on the file of one conflict, which is
// written only the first time, and returns its content.
func (d *dialog) edit(ctx context.Context, key, content string) (string, error) {
	path := d.files[key]
	if path == "" {
		f, err := os.CreateTemp("", "shall-conflict-*.txt")
		if err != nil {
			return "", err
		}
		_, err = f.WriteString(content)
		if err := errors.Join(err, f.Close()); err != nil {
			return "", err
		}
		path, d.files[key] = f.Name(), f.Name()
	}
	out, err := exec.CommandContext(ctx, "git", "-C", d.in.env.Dir, "var", "GIT_EDITOR").Output()
	editor := strings.TrimSpace(string(out))
	if err != nil || editor == "" {
		return "", errors.New("Git knows no editor, set GIT_EDITOR")
	}
	// As Git does it, the value is a shell command.
	cmd := exec.Command("sh", "-c", editor+` "$@"`, editor, path)
	cmd.Dir = d.in.env.Dir
	// Only a file is handed on. Anything else would be copied to the editor,
	// which would use up the answers that are still to come.
	if f, ok := d.in.env.Stdin.(*os.File); ok {
		cmd.Stdin = f
	}
	cmd.Stdout, cmd.Stderr = d.in.env.Stdout, d.in.env.Stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("the editor failed: %w", err)
	}
	data, err := os.ReadFile(path)
	return string(data), err
}

// finish removes the temporary files, or names them if the call failed.
func (d *dialog) finish(success bool) {
	for _, path := range d.files {
		if success {
			os.Remove(path)
		} else {
			fmt.Fprintf(d.in.env.Stderr, "shall: your edited text is kept in %s\n", path)
		}
	}
}

// check combines the sides with everything decided so far and one more
// decision, and returns the errors of the result.
func (d *deciding) check(ctx context.Context, p *plan, add func(decided)) (
	[]repo.Finding, error,
) {
	decisions := decided{map[string]merge.Decision{}, map[string]merge.TermDecision{}}
	for id, a := range d.asked {
		decisions.requirements[id] = a.Decision
	}
	for key, a := range d.askedTerms {
		decisions.terms[key] = a.TermDecision
	}
	add(decisions)
	res, err := p.s.combine(ctx, p, decisions)
	if err != nil {
		return nil, err
	}
	snap := repo.Tree(res.Files)
	snap[repo.AttributesFile] = p.mine.side.Files[repo.AttributesFile]
	_, errs, _, err := repo.Load(snap, p.s.store.Resolver(ctx))
	return errs, err
}

func invalidEdit(problems []string) error {
	if len(problems) > 0 {
		return errors.New("that is not valid, " + strings.Join(problems, "; "))
	}
	return nil
}

// validEdit checks the requirement an edit results in, with everything decided
// so far. A cycle may depend on the decisions still to come and is checked with
// the result.
func (d *deciding) validEdit(ctx context.Context, p *plan, id string,
	decision merge.Decision) error {

	decision.Message = "check"
	errs, err := d.check(ctx, p, func(all decided) { all.requirements[id] = decision })
	if err != nil {
		return err
	}
	var problems []string
	for _, f := range errs {
		if f.Code != "link-cycle" && slices.Contains(f.IDs, id) {
			problems = append(problems, f.Code+": "+f.Message)
		}
	}
	return invalidEdit(problems)
}

// question is one conflict of the dialog. The functions it returns record the
// answer with its reason.
type question struct {
	shown  string
	key    string // of the temporary file
	editor func() string
	choose func(theirs bool) func(message string)
	edit   func(ctx context.Context, text string) (func(message string), error)
}

func (d *deciding) requirementQuestion(p *plan, c merge.Conflict) question {
	record := func(decision merge.Decision) func(string) {
		return func(message string) {
			decision.Message = message
			d.asked[c.ID] = answer{decision, headOf(p.mine.side.Repo, c.ID),
				headOf(p.other.side.Repo, c.ID)}
		}
	}
	return question{
		shown:  p.mine.side.Repo.ShortID(c.ID) + "\n" + differences(p, c),
		key:    c.ID,
		editor: func() string { return editorFile(c.ID, c) },
		choose: func(theirs bool) func(string) {
			return record(merge.Decision{Theirs: theirs})
		},
		edit: func(ctx context.Context, text string) (func(string), error) {
			change, err := parseEdited(text, c)
			if err != nil {
				return nil, err
			}
			decision := merge.Decision{Change: change}
			return record(decision), d.validEdit(ctx, p, c.ID, decision)
		},
	}
}

// ask asks about each conflict in turn and records the answers. quit is set if
// the person gave up.
func (d *deciding) ask(ctx context.Context, p *plan, conflicts *merge.Result) (bool, error) {
	ask := d.dialog
	give := func(err error) (bool, error) {
		if errors.Is(err, io.EOF) {
			ask.say("\n")
			return true, nil
		}
		return false, err
	}
	var questions []question
	for _, c := range conflicts.Conflicts {
		questions = append(questions, d.requirementQuestion(p, c))
	}
	for _, c := range conflicts.TermConflicts {
		questions = append(questions, d.termQuestion(p, c, conflicts.TermConflicts))
	}
	// The short forms are equally long in all conflicts of the dialog.
	shown := make([]string, len(questions))
	for i, q := range questions {
		shown[i] = fmt.Sprintf("conflict %d of %d: %s", i+1, len(questions), q.shown)
	}
	expand := repo.Expander(shown...)
	for i, q := range questions {
		ask.say("%s", expand(shown[i]))
		var record func(string)
	choose:
		for {
			ask.say("[m]ine, [t]heirs, [e]dit, [q]uit? ")
			line, err := ask.readLine(ctx)
			if err != nil {
				return give(err)
			}
			switch strings.ToLower(line) {
			case "m", "mine":
				record = q.choose(false)
				break choose
			case "t", "theirs":
				record = q.choose(true)
				break choose
			case "q", "quit":
				return true, nil
			case "e", "edit":
				text, err := ask.edit(ctx, q.key, q.editor())
				if err == nil {
					record, err = q.edit(ctx, text)
				}
				if ctx.Err() != nil {
					return false, ctx.Err()
				}
				if err != nil {
					ask.say("%v\n", err)
					continue
				}
				break choose
			}
		}
		message := ask.message
		for message == "" {
			ask.say("why? ")
			line, err := ask.readLine(ctx)
			if err != nil {
				return give(err)
			}
			if message, err = repo.Normalize(line); err != nil {
				ask.say("%v\n", err)
				message = ""
			}
		}
		record(message)
	}
	return false, nil
}
