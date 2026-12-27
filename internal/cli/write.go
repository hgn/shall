package cli

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/hgn/shall/internal/gitx"
	"github.com/hgn/shall/internal/partner"
	"github.com/hgn/shall/internal/repo"
)

// mutation collects the changes of one write command.
type mutation struct {
	repo    *repo.Repository // the state before the command
	missing []repo.Finding   // partners that have not been fetched
	snap    repo.Tree
	files   map[string][]byte

	identity gitx.Identity
	author   string
	agent    string
	date     time.Time
	message  string

	git      gitx.Repo
	partners *partner.Store
	// batch collects the changes of several operations, see runApply.
	batch *batch

	changed []change
	heads   map[string]string // the new head of the log of every changed requirement
	// refusal heads the report if the result does not pass the checks.
	refusal string
}

type change struct {
	ID     string  `json:"id"`
	From   *string `json:"from"`
	To     string  `json:"to"`
	Status string  `json:"status"`
}

type outcome struct {
	commit  string // empty if there was nothing to commit
	repo    *repo.Repository
	changed []change
	notices []repo.Finding
}

// message returns the value of -m.
func (in *invocation) message(required bool) (string, error) {
	raw, ok := in.flag("-m")
	if !ok {
		if required {
			return "", failf("-m <message> is required, it should say why")
		}
		return "", nil
	}
	m, err := in.normalized("message", raw)
	if err == nil && m == "" {
		err = failf("the message must not be empty")
	}
	return m, err
}

// open prepares a command that writes: it takes the lock and reads the
// repository, which has to be clean.
func (in *invocation) open(ctx context.Context) (git gitx.Repo, unlock func(), err error) {
	if git, err = root(ctx, in.env); err != nil {
		return git, nil, err
	}
	if unlock, err = in.lock(ctx, git); err != nil {
		return git, nil, err
	}
	if err = checkClean(ctx, git, scope...); err != nil {
		unlock()
		return git, nil, err
	}
	return git, unlock, nil
}

func (in *invocation) lock(ctx context.Context, git gitx.Repo) (func(), error) {
	told := false
	return git.Lock(ctx, func() {
		if !told {
			told = true
			fmt.Fprintln(in.env.Stderr, "shall: waiting for another shall command")
		}
	})
}

// author fills in who makes the change and when.
func (in *invocation) author(ctx context.Context, git gitx.Repo, m *mutation) (err error) {
	if m.identity, err = git.Author(ctx); err != nil {
		return err
	}
	m.date = m.identity.Date
	if m.author, err = repo.Normalize(m.identity.Author); err != nil {
		return failf("Git author: %v", err)
	}
	if m.agent, err = repo.Normalize(in.env.Getenv("SHALL_AGENT")); err != nil {
		return failf("SHALL_AGENT: %v", err)
	}
	return nil
}

// write runs mutate on a clean, valid repository and commits the result if it
// still passes the checks.
func (in *invocation) write(ctx context.Context, message string,
	mutate func(*mutation) error) (*outcome, error) {

	git, unlock, err := in.open(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	store, err := partner.Open(ctx, git)
	if err != nil {
		return nil, err
	}
	resolver := store.Resolver(ctx)
	snap, err := repo.ReadDir(git.Dir, repo.Files)
	if err != nil {
		return nil, err
	}
	before, errs, _, err := repo.Load(snap, resolver)
	if err != nil {
		return nil, err
	}
	in.ids = before.AllIDs()
	// A partner that has not been fetched is only reported.
	errs, missing := blocking(errs)
	if len(errs) > 0 {
		return nil, &failure{message: "the repository is invalid, nothing was changed " +
			"(shall recover returns to the last valid state)", errors: errs}
	}

	m := &mutation{missing: missing, repo: before, snap: snap, files: map[string][]byte{}, message: message,
		heads: map[string]string{}, git: git, partners: store,
		refusal: "the result would be invalid, nothing was changed"}
	if err := in.author(ctx, git, m); err != nil {
		return nil, err
	}
	if err := mutate(m); err != nil {
		return nil, err
	}

	if len(m.changed) > 0 {
		heads := before.Heads()
		maps.Copy(heads, m.heads)
		m.files[repo.IndexFile] = repo.EncodeIndex(heads)
	}

	after := maps.Clone(snap)
	maps.Copy(after, m.files)
	result, errs, notices, err := repo.Load(after, resolver)
	if err != nil {
		return nil, err
	}
	errs, missing = blocking(errs)
	errs = append(errs, repo.LostTargets(result, before)...)
	if len(errs) > 0 {
		return nil, &failure{message: m.refusal, errors: errs}
	}
	in.warnings = append(in.warnings, missing...)
	out := &outcome{repo: result, changed: m.changed}
	if len(m.files) == 0 {
		return out, nil
	}
	isChanged := func(id string) bool {
		return slices.ContainsFunc(m.changed, func(c change) bool { return c.ID == id })
	}
	for _, n := range notices {
		if slices.ContainsFunc(n.IDs, isChanged) || isChanged(n.Target) {
			out.notices = append(out.notices, n)
		}
	}
	out.notices = append(out.notices, affected(before, result)...)
	out.commit, err = git.Commit(ctx, m.files, in.commitMessage(message), m.identity.Env())
	return out, err
}

// affected names the requirements that need a second look after a change of
// those they refine or depend on. This is a notice of write commands, not a
// finding of the checks.
func affected(before, after *repo.Repository) []repo.Finding {
	found := repo.Affected(before, after)
	var out []repo.Finding
	for _, id := range slices.Sorted(maps.Keys(found)) {
		out = append(out, newFinding("affected", linkText(after, found[id]), id))
	}
	return out
}

// linkText lists links as "<type> <short ID>".
func linkText(r *repo.Repository, links []repo.Link) string {
	var parts []string
	for _, l := range links {
		parts = append(parts, l.Type+" "+r.ShortID(l.Target))
	}
	return strings.Join(parts, ", ")
}

// blocking separates the errors that stop a write command from the partners
// that are missing.
func blocking(errs []repo.Finding) (stop, missing []repo.Finding) {
	for _, f := range errs {
		if f.Code == "remote-missing" {
			missing = append(missing, f)
		} else {
			stop = append(stop, f)
		}
	}
	return stop, missing
}

// commitMessage defaults to the command itself.
func (in *invocation) commitMessage(message string) string {
	if message == "" {
		message = strings.Join(in.line, " ")
	}
	return message + "\n"
}

// scope is what Shall keeps its data in. The attributes come first, see
// gitx.Repo.Restore.
var scope = []string{repo.AttributesFile, repo.ConfigFile, repo.IndexFile, repo.RequirementsDir,
	repo.SnapshotsDir, repo.TermsDir}

// checkClean fails if a write command must not run.
func checkClean(ctx context.Context, git gitx.Repo, paths ...string) error {
	if err := git.CheckPending(ctx); err != nil {
		return err
	}
	changes, err := git.Changes(ctx, paths...)
	if err != nil {
		return err
	}
	if len(changes) > 0 {
		return failf("there are uncommitted changes:\n  %s", changeList(changes))
	}
	return nil
}

// taken reports whether the ID belongs to a requirement of the repository, of a
// fetched partner or of the running batch.
func (m *mutation) taken(id string) bool {
	return m.repo.Lookup(id) != nil || m.batch != nil && slices.ContainsFunc(m.batch.created,
		func(r *repo.Requirement) bool { return r.ID == id })
}

// put records the new state of a requirement and appends the log entry that
// leads to it. old is nil for a new requirement.
func (m *mutation) put(old, cur *repo.Requirement) error {
	if m.batch != nil {
		m.batch.put(m.repo, old, cur)
		return nil
	}
	entry := repo.NewEntry(old, cur)
	entry.Date, entry.Author, entry.Agent, entry.Message = m.date, m.author, m.agent, m.message
	if old != nil {
		entry.Prev = []string{old.Log[len(old.Log)-1].ID}
	}

	c := change{ID: cur.ID, To: cur.Version(), Status: cur.Status}
	if old != nil {
		from := old.Version()
		c.From = &from
		if len(entry.Set) == 0 && len(entry.LinkAdd) == 0 && len(entry.LinkRemove) == 0 &&
			from == c.To {
			return nil
		}
		// A file in versions/ is never touched again, so keep an existing one.
		if from != c.To {
			if _, ok := old.Versions[from]; !ok {
				m.files[repo.VersionPath(old.ID, from)] = repo.EncodeContent(old.Content)
			}
		}
	}
	id, err := entry.Hash()
	if err != nil {
		return fmt.Errorf("hash the log entry: %w", err)
	}
	entry.ID = id
	cur.Log = append(cur.Log, entry)
	cur.LogData = repo.AppendLog(cur.LogData, entry)
	m.files[repo.RequirementPath(cur.ID)] = repo.EncodeRequirement(cur)
	m.files[repo.LogPath(cur.ID)] = cur.LogData
	m.changed = append(m.changed, c)
	m.heads[cur.ID] = id
	return nil
}

func parseScalar(typ, value string) (any, error) {
	switch typ {
	case "string":
		return value, nil
	case "integer":
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || n > 1<<53-1 || n < -(1<<53-1) {
			return nil, failf("%q is not an integer in the allowed range", value)
		}
		return n, nil
	case "boolean":
		if value == "true" || value == "false" {
			return value == "true", nil
		}
		return nil, failf("%q is not true or false", value)
	}
	return nil, failf("unknown type %q, use string, integer or boolean", typ)
}

// givenFields returns the field options of the command line, standard fields in
// a fixed order first. --formal comes before --formal-language on purpose.
func (in *invocation) givenFields() []string {
	var names []string
	for _, n := range fieldOptions {
		if in.has(n) {
			names = append(names, n)
		}
	}
	for _, n := range slices.Sorted(maps.Keys(in.flags)) {
		if strings.HasPrefix(n, "--x-") {
			names = append(names, n)
		}
	}
	return names
}

// assign applies the field options to a requirement. What is invalid in any
// repository fails here with a message alone, the checks of the result would
// list errors, see strtpqmtksjmhvgn:
// 13885ae64716e7089146670e5036ca6bccac3abf9685cfc403c6b20dbcc5e99a.
func (in *invocation) assign(cfg *repo.Config, req *repo.Requirement) error {
	given := map[string]string{}
	for _, option := range in.givenFields() {
		value, err := in.normalized(option, in.flags[option])
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(option, "--")
		given[name] = value
		if err := assignOne(cfg, req, name, value); err != nil {
			return err
		}
	}
	formal, hasFormal := given["formal"]
	language, hasLanguage := given["formal-language"]
	if hasFormal && hasLanguage && (formal == "") != (language == "") {
		return errFormalPair
	}
	return nil
}

var errFormalPair = failf("--formal and --formal-language are only allowed together")

func assignOne(cfg *repo.Config, req *repo.Requirement, name, value string) error {
	switch name {
	case "status":
		if !slices.Contains(repo.Statuses, value) {
			return failf("unknown status %q, use %s", value, strings.Join(repo.Statuses, ", "))
		}
		req.Status = value
	case "group":
		req.Group = []string{}
		if value != "" {
			req.Group = strings.Split(value, ":")
		}
		if slices.ContainsFunc(req.Group, func(n string) bool { return !repo.ValidName(n) }) {
			return failf("invalid group name %q", value)
		}
	case "labels":
		req.Labels = []string{}
		if value != "" {
			for _, l := range strings.Split(value, ",") {
				l = strings.TrimSpace(l)
				if !repo.ValidName(l) {
					return failf("invalid label %q", l)
				}
				if slices.Contains(req.Labels, l) {
					return failf("label %q is given twice", l)
				}
				req.Labels = append(req.Labels, l)
			}
			slices.Sort(req.Labels)
		}
	case "rationale":
		req.Rationale = value
	case "text":
		if value == "" {
			return failf("the text must not be empty")
		}
		req.Content[name] = value
	case "formal":
		if value == "" {
			delete(req.Content, "formal")
			delete(req.Content, "formal-language")
		} else {
			req.Content[name] = value
		}
	case "formal-language":
		if value == "" {
			delete(req.Content, name)
		} else {
			req.Content[name] = value
		}
	default:
		f, ok := cfg.Fields[name]
		switch {
		case !repo.ValidFieldName(name):
			return failf("invalid field name %q, custom fields start with x-", name)
		case !ok:
			return &failure{message: "nothing was changed", errors: []repo.Finding{{
				Code: "undeclared", IDs: []string{},
				Message: fmt.Sprintf("field %q is not declared", name)}}}
		case f.Retired:
			return failf("field %q is retired and cannot be set", name)
		}
		v, err := parseScalar(f.Type, value)
		if err != nil {
			return err
		}
		target := req.Fields
		if f.Content {
			target = req.Content
		}
		// A missing field counts as its default, so writing that changes nothing.
		if _, had := target[name]; had || v != f.Default {
			target[name] = v
		}
	}
	return nil
}

// newID chooses a random ID that nothing has, see
// grjmxsxskwqmwmpj:
// ee8c03ceb67bd043caadc1b2469e4140891272acd83cf1e4ebd24942df21817d.
func newID(random io.Reader, taken func(string) bool) (string, error) {
	var b [repo.IDLength / 2]byte
	for {
		if _, err := io.ReadFull(random, b[:]); err != nil {
			return "", fmt.Errorf("choose an ID: %w", err)
		}
		id := make([]byte, 0, repo.IDLength)
		for _, c := range b {
			id = append(id, repo.IDLetters[c>>4], repo.IDLetters[c&0x0f])
		}
		if !taken(string(id)) {
			return string(id), nil
		}
	}
}

// writeResult turns the outcome of a requirement command into output. The text
// form names the changed requirements only if show is set.
func writeResult(o *outcome, show bool) *result {
	res := newResult()
	res.json["commit"] = commitValue(o.commit)
	res.json["changed"] = append([]change{}, o.changed...)
	res.remind = true
	for _, c := range o.changed {
		if !show {
			break
		}
		to := o.repo.ShortAnchor(c.ID, c.To)
		if c.From != nil && *c.From != c.To {
			res.printf("%s -> %s  %s\n", o.repo.ShortAnchor(c.ID, *c.From), to, c.Status)
		} else {
			res.printf("%s  %s\n", to, c.Status)
		}
	}
	addNotices(res, o.repo, o.notices)
	return res
}

// commitValue is the commit in JSON output, null if there is none.
func commitValue(commit string) any {
	if commit == "" {
		return nil
	}
	return commit
}

func addNotices(res *result, r *repo.Repository, notices []repo.Finding) {
	if len(notices) == 0 {
		return
	}
	res.json["notices"] = notices
	for _, n := range notices {
		res.printf("notice: %s  %s  %s\n", shortIDs(r, n.IDs), n.Code, n.Message)
	}
}

func shortIDs(r *repo.Repository, ids []string) string {
	short := make([]string, len(ids))
	for i, id := range ids {
		short[i] = r.ShortID(id)
	}
	return strings.Join(short, ",")
}

func (in *invocation) nothingToDo(o *outcome) {
	if o.commit == "" {
		fmt.Fprintln(in.env.Stderr, "shall: nothing to change")
	}
}

func runNew(ctx context.Context, in *invocation) (*result, error) {
	return in.operate(ctx, operations["new"])
}

// operation is a command that changes requirements. prepare reads the command
// line, the function it returns makes the change.
type operation struct {
	prepare func(*invocation) (func(*mutation) error, error)
	show    bool // the text output names the changed requirements
}

var operations map[string]operation

func init() {
	operations = map[string]operation{
		"new":    {prepareNew, true},
		"modify": {prepareModify, true},
		"link":   {prepareLink, false},
		"unlink": {prepareUnlink, false},
		"attach": {prepareAttach, true},
		"detach": {prepareDetach, true},
	}
}

func (in *invocation) operate(ctx context.Context, op operation) (*result, error) {
	apply, err := op.prepare(in)
	if err != nil {
		return nil, err
	}
	message, err := in.message(true)
	if err != nil {
		return nil, err
	}
	o, err := in.write(ctx, message, apply)
	if err != nil {
		return nil, err
	}
	in.nothingToDo(o)
	return writeResult(o, op.show), nil
}

func prepareNew(in *invocation) (func(*mutation) error, error) {
	const form = "new --text <text> [<field option>]... -m <message>"
	if err := in.wantArgs(0, 0, form); err != nil {
		return nil, err
	}
	if !in.has("--text") {
		return nil, failf("usage: shall %s", form)
	}
	return func(m *mutation) error {
		id, err := newID(rand.Reader, m.taken)
		if err != nil {
			return err
		}
		req := &repo.Requirement{
			ID: id, Status: "draft", Group: []string{}, Labels: []string{},
			Fields: map[string]any{}, Content: map[string]any{},
		}
		for name, f := range m.repo.Config.Fields {
			switch {
			case f.Retired:
			case f.Content:
				req.Content[name] = f.Default
			default:
				req.Fields[name] = f.Default
			}
		}
		if err := in.assign(&m.repo.Config, req); err != nil {
			return err
		}
		// A new requirement has neither of the two yet.
		_, formal := req.Content["formal"]
		if _, language := req.Content["formal-language"]; formal != language {
			return errFormalPair
		}
		return m.put(nil, req)
	}, nil
}

// current resolves the first argument of modify, link and unlink. An anchor
// there states which version the caller has seen.
func current(r *repo.Repository, arg string) (*repo.Requirement, error) {
	req, version, err := r.Resolve(arg)
	if err != nil {
		return nil, err
	}
	if version != "" && version != req.Version() {
		return nil, failf("stale anchor: %s is not current, the current version is %s",
			r.ShortAnchor(req.ID, version), r.ShortAnchor(req.ID, req.Version()))
	}
	return req, nil
}

// writable is current for a requirement that is to be changed.
func writable(r *repo.Repository, arg string) (*repo.Requirement, error) {
	req, err := current(r, arg)
	if err == nil && r.Requirements[req.ID] == nil {
		err = failf("%s belongs to the partner %q, it is read-only", r.ShortID(req.ID),
			r.Foreign[req.ID].Partner)
	}
	return req, err
}

func runModify(ctx context.Context, in *invocation) (*result, error) {
	return in.operate(ctx, operations["modify"])
}

func prepareModify(in *invocation) (func(*mutation) error, error) {
	const form = "modify <id> <field option>... -m <message>"
	if err := in.wantArgs(1, 1, form); err != nil {
		return nil, err
	}
	if len(in.givenFields()) == 0 {
		return nil, failf("usage: shall %s", form)
	}
	return func(m *mutation) error {
		old, err := writable(m.repo, in.args[0])
		if err != nil {
			return err
		}
		req := old.Clone()
		if err := in.assign(&m.repo.Config, req); err != nil {
			return err
		}
		return m.put(old, req)
	}, nil
}

func runLink(ctx context.Context, in *invocation) (*result, error) {
	return in.operate(ctx, operations["link"])
}

func runUnlink(ctx context.Context, in *invocation) (*result, error) {
	return in.operate(ctx, operations["unlink"])
}

func prepareLink(in *invocation) (func(*mutation) error, error) {
	return in.changeLink(false)
}

func prepareUnlink(in *invocation) (func(*mutation) error, error) {
	return in.changeLink(true)
}

// linkTo finds the link of the type whose target matches the argument, -1 if
// there is none. It does not need the target to be there.
func linkTo(req *repo.Requirement, typ, arg string) (int, error) {
	var targets []string
	for _, l := range req.Links {
		if l.Type == typ {
			targets = append(targets, l.Target)
		}
	}
	target, err := repo.MatchID(arg, targets)
	if errors.Is(err, repo.ErrUnknown) {
		return -1, nil
	}
	if err != nil {
		return -1, err
	}
	return slices.Index(req.Links, repo.Link{Type: typ, Target: target}), nil
}

func (in *invocation) changeLink(remove bool) (func(*mutation) error, error) {
	if err := in.wantArgs(3, 3, in.name+" <id> <type> <id> -m <message>"); err != nil {
		return nil, err
	}
	typ := in.args[1]
	if !slices.Contains(repo.LinkTypes, typ) {
		return nil, failf("unknown link type %q, use %s", typ, strings.Join(repo.LinkTypes, ", "))
	}
	if strings.Contains(in.args[2], ":") {
		return nil, failf("%q is an anchor, the target of a link is given as an ID", in.args[2])
	}
	return func(m *mutation) error {
		old, err := writable(m.repo, in.args[0])
		if err != nil {
			return err
		}
		req := old.Clone()
		target, _, err := m.repo.Resolve(in.args[2])
		if errors.Is(err, repo.ErrUnknown) && len(m.missing) > 0 {
			// The target may belong to a partner that is missing. A link that is
			// there does not need it, making one does.
			i, e := linkTo(req, typ, in.args[2])
			if e != nil {
				return e
			}
			switch {
			case i >= 0 && remove:
				req.Links = slices.Delete(req.Links, i, i+1)
				return m.put(old, req)
			case i >= 0:
				return nil // it exists already
			}
			return &failure{message: err.Error() + ", it may belong to a partner that is missing",
				errors: m.missing}
		}
		if err != nil {
			return err
		}
		link := repo.Link{Type: typ, Target: target.ID}
		i := slices.Index(req.Links, link)
		switch {
		case remove && i < 0:
			return failf("there is no %s link from %s to %s", typ,
				m.repo.ShortID(req.ID), m.repo.ShortID(target.ID))
		case remove:
			req.Links = slices.Delete(req.Links, i, i+1)
		case i < 0:
			req.Links = append(req.Links, link)
		}
		return m.put(old, req)
	}, nil
}

// declaration runs group, label and field. apply returns false if the
// configuration already is as requested.
func (in *invocation) declaration(ctx context.Context, key string,
	view func(*repo.Config, *result),
	apply func(*repo.Config) (bool, error)) (*result, error) {

	return in.declarationWith(ctx, key, view, func(*repo.Repository) {}, apply)
}

// declarationWith is declaration for a change that depends on the requirements,
// which inspect gets to see first.
func (in *invocation) declarationWith(ctx context.Context, key string,
	view func(*repo.Config, *result), inspect func(*repo.Repository),
	apply func(*repo.Config) (bool, error)) (*result, error) {

	res := newResult()
	if len(in.args) == 0 {
		for name := range in.flags {
			if name != "--json" {
				return nil, failf("shall %s without add or remove takes no options", in.name)
			}
		}
		r, errs, err := in.load(ctx)
		if err != nil {
			return nil, err
		}
		in.concern(errs)
		view(&r.Config, res)
		return res, nil
	}
	message, err := in.message(false)
	if err != nil {
		return nil, err
	}
	o, err := in.write(ctx, message, func(m *mutation) error {
		inspect(m.repo)
		cfg := m.repo.Config
		cfg.Groups, cfg.Labels = slices.Clone(cfg.Groups), slices.Clone(cfg.Labels)
		cfg.Fields = maps.Clone(cfg.Fields)
		changed, err := apply(&cfg)
		if changed {
			m.files[repo.ConfigFile] = repo.EncodeConfig(&cfg)
		}
		if in.args[0] == "remove" {
			m.refusal = fmt.Sprintf("cannot remove the %s %q, it is still needed", key, in.args[1])
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	in.nothingToDo(o)
	view(&o.repo.Config, res)
	res.text.Reset()
	res.remind = true
	res.json["commit"] = commitValue(o.commit)
	return res, nil
}

func changeList(changes []gitx.Change) string {
	lines := make([]string, len(changes))
	for i, c := range changes {
		lines[i] = c.String()
	}
	return strings.Join(lines, "\n  ")
}

// See kxqskzzwyqpsxqxw:
// e521a672e96228a89f01221986da2493fb772501312beb342e21b83c391de0ea.
func notDeclared(kind, name string) error {
	return failf("%s %q is not declared", kind, name)
}

// addOrRemove validates "add <name>" and "remove <name>".
func (in *invocation) addOrRemove() (remove bool, err error) {
	form := in.name + " add|remove <" + in.name + ">"
	if err := in.wantArgs(2, 2, form); err != nil {
		return false, err
	}
	if in.args[0] != "add" && in.args[0] != "remove" {
		return false, failf("usage: shall %s", form)
	}
	return in.args[0] == "remove", nil
}

func runGroup(ctx context.Context, in *invocation) (*result, error) {
	var remove bool
	var path []string
	if len(in.args) > 0 {
		var err error
		if remove, err = in.addOrRemove(); err != nil {
			return nil, err
		}
		path = strings.Split(in.args[1], ":")
		for _, name := range path {
			if !repo.ValidName(name) {
				return nil, failf("invalid group name %q", name)
			}
		}
	}
	view := func(c *repo.Config, res *result) {
		res.json["groups"] = c.Groups
		for _, g := range c.Groups {
			res.printf("%s\n", repo.JoinGroup(g))
		}
	}
	return in.declaration(ctx, "group", view, func(c *repo.Config) (bool, error) {
		i := slices.IndexFunc(c.Groups, func(g []string) bool { return slices.Equal(g, path) })
		if remove {
			if i < 0 {
				return false, notDeclared("group", in.args[1])
			}
			c.Groups = slices.Delete(c.Groups, i, i+1)
			return true, nil
		}
		changed := false
		for n := range path {
			if parent := path[:n+1]; !c.HasGroup(parent) {
				c.Groups = append(c.Groups, parent)
				changed = true
			}
		}
		slices.SortFunc(c.Groups, slices.Compare)
		return changed, nil
	})
}

func runLabel(ctx context.Context, in *invocation) (*result, error) {
	var remove bool
	var name string
	if len(in.args) > 0 {
		var err error
		if remove, err = in.addOrRemove(); err != nil {
			return nil, err
		}
		if name = in.args[1]; !repo.ValidName(name) {
			return nil, failf("invalid label %q", name)
		}
	}
	view := func(c *repo.Config, res *result) {
		res.json["labels"] = c.Labels
		for _, l := range c.Labels {
			res.printf("%s\n", l)
		}
	}
	return in.declaration(ctx, "label", view, func(c *repo.Config) (bool, error) {
		i := slices.Index(c.Labels, name)
		switch {
		case remove && i < 0:
			return false, notDeclared("label", name)
		case !remove && i >= 0:
			return false, nil
		}
		if remove {
			c.Labels = slices.Delete(c.Labels, i, i+1)
		} else {
			c.Labels = append(c.Labels, name)
			slices.Sort(c.Labels)
		}
		return true, nil
	})
}

func runField(ctx context.Context, in *invocation) (*result, error) {
	var field repo.Field
	var name string
	var remove bool
	if len(in.args) > 0 {
		var err error
		if remove, err = in.addOrRemove(); err != nil {
			return nil, err
		}
		if name = in.args[1]; !repo.ValidFieldName(name) {
			return nil, failf("invalid field name %q, custom fields start with x-", name)
		}
		if remove && (in.has("--type") || in.has("--default") || in.has("--content")) {
			return nil, failf("field remove takes only the name")
		}
		if !remove {
			typ, hasType := in.flag("--type")
			def, hasDefault := in.flag("--default")
			if !hasType || !hasDefault {
				return nil, failf("field add needs --type and --default")
			}
			if def, err = in.normalized("--default", def); err != nil {
				return nil, err
			}
			field = repo.Field{Type: typ, Content: in.has("--content")}
			if field.Default, err = parseScalar(typ, def); err != nil {
				return nil, err
			}
		}
	}
	view := func(c *repo.Config, res *result) {
		res.json["fields"] = c.Fields
		for _, n := range slices.Sorted(maps.Keys(c.Fields)) {
			f := c.Fields[n]
			res.printf("%s  %s  default %#v", n, f.Type, f.Default)
			if f.Content {
				res.printf("  content")
			}
			if f.Retired {
				res.printf("  retired")
			}
			res.printf("\n")
		}
	}
	var used bool
	return in.declarationWith(ctx, "field", view, func(r *repo.Repository) {
		used = fieldUsed(r, name)
	}, func(c *repo.Config) (bool, error) {
		old, exists := c.Fields[name]
		switch {
		case remove && !exists:
			return false, notDeclared("field", name)
		case remove && old.Retired:
			return false, nil
		case remove && !used:
			delete(c.Fields, name)
		case remove:
			old.Retired = true
			c.Fields[name] = old
		case !exists:
			c.Fields[name] = field
		case old.Type != field.Type || old.Content != field.Content:
			return false, failf("field %q is already declared with another type or place", name)
		case old.Default != field.Default:
			return false, failf("field %q is already declared with the default %#v",
				name, old.Default)
		case old.Retired:
			c.Fields[name] = field // brought back
		default:
			return false, nil
		}
		return true, nil
	})
}

// fieldUsed reports whether a custom field appears in any requirement or log.
func fieldUsed(r *repo.Repository, name string) bool {
	in := func(m map[string]any) bool {
		_, ok := m[name]
		return ok
	}
	for _, req := range r.Requirements {
		if in(req.Fields) || in(req.Content) {
			return true
		}
		for _, c := range req.Versions {
			if in(c) {
				return true
			}
		}
		for _, e := range req.Log {
			if in(e.Set) {
				return true
			}
		}
	}
	return false
}

// enclosing returns the Git working tree that dir is or will be in.
func enclosing(ctx context.Context, dir string) (gitx.Repo, bool) {
	for {
		if _, err := os.Stat(dir); err == nil || dir == filepath.Dir(dir) {
			break
		}
		dir = filepath.Dir(dir)
	}
	top, err := gitx.TopLevel(ctx, dir)
	return top, err == nil
}

func runInit(ctx context.Context, in *invocation) (res *result, err error) {
	if err := in.wantArgs(0, 1, "init [<directory>] [--object-format sha1|sha256]"); err != nil {
		return nil, err
	}
	format, hasFormat := in.flag("--object-format")
	if !hasFormat {
		format = "sha1"
	}
	if format != "sha1" && format != "sha256" {
		return nil, failf("unknown object format %q, use sha1 or sha256", format)
	}
	// An existing repository keeps its format, asking for another one fails.
	sameFormat := func(git gitx.Repo) error {
		have, err := git.ObjectFormat(ctx)
		if err != nil {
			return err
		}
		if hasFormat && have != format {
			return failf("%s is a %s repository already, its object format cannot be changed",
				git.Dir, have)
		}
		return nil
	}
	message, err := in.message(false)
	if err != nil {
		return nil, err
	}
	dir := in.env.Dir
	if len(in.args) == 1 {
		if dir = in.args[0]; !filepath.IsAbs(dir) {
			dir = filepath.Join(in.env.Dir, dir)
		}
	}
	res = newResult()
	res.json["commit"] = nil
	if outer, ok := enclosing(ctx, dir); ok {
		_, err := os.Stat(filepath.Join(outer.Dir, repo.ConfigFile))
		switch {
		case err == nil:
			if err := sameFormat(outer); err != nil {
				return nil, err
			}
			// See rjvkpwzpzzrrvvvy:
			// ba9871ed7cc888a4c5a75331e99081063f9c6435ba9234ed7be2968756cb5b85.
			in.renewHooks(ctx, outer)
			fmt.Fprintln(in.env.Stderr, "shall: already a Shall repository, nothing to change")
			return res, nil
		case !errors.Is(err, fs.ErrNotExist):
			return nil, err
		case outer.HasCommits(ctx):
			return nil, failf("%s is a Git repository with commits and without %s, "+
				"use a repository of its own", outer.Dir, repo.ConfigFile)
		}
	}

	created, err := gitx.MkdirAll(dir)
	defer func() {
		if err != nil {
			// os.Remove only takes empty directories, which is what was made here.
			for _, d := range slices.Backward(created) {
				err = errors.Join(err, os.Remove(d))
			}
		}
	}()
	if err != nil {
		return nil, err
	}
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		return nil, err
	}
	git := gitx.Repo{Dir: dir}
	if top, e := gitx.TopLevel(ctx, dir); e != nil || top.Dir != dir {
		gitDir := filepath.Join(dir, ".git")
		_, statErr := os.Lstat(gitDir)
		if err := git.Init(ctx, format); err != nil {
			return nil, err
		}
		// Only what was made here may be removed again, never an existing .git
		// that Git did not recognize.
		if errors.Is(statErr, fs.ErrNotExist) {
			defer func() {
				if err != nil {
					err = errors.Join(err, os.RemoveAll(gitDir))
				}
			}()
		}
	}
	if err := sameFormat(git); err != nil {
		return nil, err
	}
	unlock, err := in.lock(ctx, git)
	if err != nil {
		return nil, err
	}
	defer unlock()
	// An existing .gitattributes is extended, committed or not.
	if err := checkClean(ctx, git, repo.ConfigFile, repo.IndexFile,
		repo.RequirementsDir, repo.SnapshotsDir, repo.TermsDir); err != nil {
		return nil, err
	}
	for _, name := range []string{repo.RequirementsDir, repo.SnapshotsDir, repo.TermsDir} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, fs.ErrNotExist) {
			return nil, failf("%s exists already, but there is no %s", name, repo.ConfigFile)
		}
	}
	var m mutation
	if err := in.author(ctx, git, &m); err != nil {
		return nil, err
	}
	attributes, err := extendAttributes(filepath.Join(dir, repo.AttributesFile))
	if err != nil {
		return nil, err
	}
	config := repo.Config{SpecVersion: repo.SpecVersion}
	files := map[string][]byte{
		repo.ConfigFile:     repo.EncodeConfig(&config),
		repo.IndexFile:      repo.EncodeIndex(nil),
		repo.AttributesFile: attributes,
	}
	if err := addDefaultTerms(files, &m); err != nil {
		return nil, err
	}
	// Rules of the user's own may conflict with the required one.
	_, errs, _, err := repo.Load(files, nil)
	if err != nil {
		return nil, err
	}
	if len(errs) > 0 {
		return nil, &failure{message: "nothing was changed", errors: errs}
	}
	commit, err := git.Commit(ctx, files, in.commitMessage(message), m.identity.Env())
	if err != nil {
		return nil, err
	}
	res.json["commit"] = commit
	in.installHooks(ctx, git)
	return res, nil
}

// addDefaultTerms adds the terms of a new repository to the files of init, see
// kssrnhpzrwyvvgwx:
// 7ecd889328179214340e97b3297c95c9836410b8b28f9092b473eb4b482aec18.
func addDefaultTerms(files map[string][]byte, m *mutation) error {
	terms, err := repo.DefaultTerms()
	if err != nil {
		return err
	}
	for _, t := range terms {
		t.Record(m.date, m.author, m.agent, "Default term.")
		files[repo.TermPath(t.Term)] = repo.EncodeTerm(t)
	}
	return nil
}

// extendAttributes returns the content .gitattributes is to have. Lines of the
// user are kept.
func extendAttributes(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return []byte(repo.AttributesLine + "\n"), nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, failf("%s is not a regular file", repo.AttributesFile)
	}
	data, err := os.ReadFile(path)
	if err != nil || repo.HasAttributesLine(data) {
		return data, err
	}
	if len(data) > 0 && data[len(data)-1] != '\n' {
		data = append(data, '\n')
	}
	return append(data, repo.AttributesLine+"\n"...), nil
}

// writes reports whether the command line is that of a write command in an
// existing repository, see nmtkxthyhwhmvxsy:
// 2b9b92045784cbcbe2be1e85026bfb1d3182aefb5cdb93f58499969fedc112d5.
// init names its repository itself, see runInit.
func (in *invocation) writes() bool {
	switch in.name {
	case "new", "modify", "link", "unlink", "attach", "detach", "sync",
		"plumbing apply", "plumbing merge", "plumbing push":
		return true
	case "recover":
		return !in.has("--dry-run")
	case "plumbing branch":
		return len(in.args) > 0
	case "group", "label", "field", "remote", "term", "snapshot":
		return len(in.args) > 0 &&
			slices.Contains([]string{"add", "remove", "modify", "update", "new"}, in.args[0])
	}
	return false
}

// renewHooks is a safety net like installHooks.
func (in *invocation) renewHooks(ctx context.Context, git gitx.Repo) {
	if err := git.RenewHooks(ctx); err != nil {
		fmt.Fprintln(in.env.Stderr, "shall:", err)
	}
}

// installHooks is a safety net, so that a failure is not one of the command.
func (in *invocation) installHooks(ctx context.Context, git gitx.Repo) {
	skipped, err := git.InstallHooks(ctx)
	if err != nil {
		skipped = []string{"hooks not installed: " + err.Error()}
	}
	for _, s := range skipped {
		fmt.Fprintln(in.env.Stderr, "shall:", s)
	}
}
