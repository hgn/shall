package cli

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"shall/internal/gitx"
	"shall/internal/repo"
)

// mutation collects the changes of one write command.
type mutation struct {
	repo  *repo.Repository // the state before the command
	snap  repo.Snapshot
	files map[string][]byte

	author  string
	agent   string
	date    time.Time
	message string

	changed []change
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

// write runs mutate on a clean, valid repository and commits the result if it
// still passes the checks.
func (in *invocation) write(ctx context.Context, message string,
	mutate func(*mutation) error) (*outcome, error) {

	git, err := root(ctx, in.env)
	if err != nil {
		return nil, err
	}
	unlock, err := git.Lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err := git.CheckClean(ctx); err != nil {
		return nil, err
	}
	snap, err := repo.ReadDir(git.Dir)
	if err != nil {
		return nil, err
	}
	before, errs, _, err := repo.Load(snap)
	if err != nil {
		return nil, err
	}
	if len(errs) > 0 {
		return nil, &failure{message: "the repository is invalid, nothing was changed",
			errors: errs}
	}

	m := &mutation{repo: before, snap: snap, files: map[string][]byte{}, message: message,
		refusal: "the result would be invalid, nothing was changed"}
	if m.author, m.date, err = git.Author(ctx); err != nil {
		return nil, err
	}
	if m.author, err = repo.Normalize(m.author); err != nil {
		return nil, failf("Git author: %v", err)
	}
	if m.agent, err = repo.Normalize(in.env.Getenv("SHALL_AGENT")); err != nil {
		return nil, failf("SHALL_AGENT: %v", err)
	}
	if err := mutate(m); err != nil {
		return nil, err
	}

	after := maps.Clone(snap)
	maps.Copy(after, m.files)
	result, errs, notices, err := repo.Load(after)
	if err != nil {
		return nil, err
	}
	if len(errs) > 0 {
		return nil, &failure{message: m.refusal, errors: errs}
	}
	out := &outcome{repo: result, changed: m.changed}
	if len(m.files) == 0 {
		return out, nil
	}
	isChanged := func(id string) bool {
		return slices.ContainsFunc(m.changed, func(c change) bool { return c.ID == id })
	}
	for _, n := range notices {
		if isChanged(n.ID) || isChanged(n.Target) {
			out.notices = append(out.notices, n)
		}
	}
	commitMessage := message
	if commitMessage == "" {
		commitMessage = strings.Join(append([]string{in.name}, in.args...), " ")
	}
	out.commit, err = git.Commit(ctx, m.files, commitMessage+"\n")
	return out, err
}

// put records the new state of a requirement and appends the log entry that
// leads to it. old is nil for a new requirement.
func (m *mutation) put(old, cur *repo.Requirement) error {
	entry := repo.Entry{
		Prev: []string{}, Version: cur.Version(), Date: m.date,
		Author: m.author, Agent: m.agent, Message: m.message,
		Set: map[string]any{},
	}
	set := func(key string, v any, changed bool) {
		if old == nil || changed {
			entry.Set[key] = v
		}
	}
	var prev repo.Requirement
	if old != nil {
		prev = *old
		entry.Prev = []string{old.Log[len(old.Log)-1].ID}
	}
	set("status", cur.Status, cur.Status != prev.Status)
	set("group", stringList(cur.Group), !slices.Equal(cur.Group, prev.Group))
	set("labels", stringList(cur.Labels), !slices.Equal(cur.Labels, prev.Labels))
	set("rationale", cur.Rationale, cur.Rationale != prev.Rationale)
	for k, v := range cur.Fields {
		p, had := prev.Fields[k]
		set(k, v, !had || p != v)
	}
	for _, l := range cur.Links {
		if !slices.Contains(prev.Links, l) {
			entry.LinkAdd = append(entry.LinkAdd, l.String())
		}
	}
	for _, l := range prev.Links {
		if !slices.Contains(cur.Links, l) {
			entry.LinkRemove = append(entry.LinkRemove, l.String())
		}
	}
	slices.Sort(entry.LinkAdd)
	slices.Sort(entry.LinkRemove)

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
	m.files[repo.RequirementPath(cur.ID)] = repo.EncodeRequirement(cur)
	m.changed = append(m.changed, c)
	return nil
}

func stringList(s []string) []any {
	l := []any{}
	for _, v := range s {
		l = append(l, v)
	}
	return l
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

// assign applies "<field> <value>" pairs to a requirement.
func (in *invocation) assign(cfg *repo.Config, req *repo.Requirement, pairs []string) error {
	if len(pairs)%2 != 0 {
		return failf("field %q has no value", pairs[len(pairs)-1])
	}
	seen := map[string]bool{}
	for i := 0; i < len(pairs); i += 2 {
		name := pairs[i]
		if seen[name] {
			return failf("field %q is given twice", name)
		}
		seen[name] = true
		value, err := in.normalized(name, pairs[i+1])
		if err != nil {
			return err
		}
		if err := assignOne(cfg, req, name, value); err != nil {
			return err
		}
	}
	return nil
}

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
	case "labels":
		req.Labels = []string{}
		if value != "" {
			for _, l := range strings.Split(value, ",") {
				l = strings.TrimSpace(l)
				if slices.Contains(req.Labels, l) {
					return failf("label %q is given twice", l)
				}
				req.Labels = append(req.Labels, l)
			}
			slices.Sort(req.Labels)
		}
	case "rationale":
		req.Rationale = value
	case "content.text":
		req.Content["text"] = value
	case "content.formal", "content.formal-language":
		key := strings.TrimPrefix(name, "content.")
		if value == "" {
			delete(req.Content, key)
		} else {
			req.Content[key] = value
		}
	default:
		key, inContent := strings.CutPrefix(name, "content.")
		if !repo.ValidFieldName(key) {
			return failf("unknown field %q", name)
		}
		f, ok := cfg.Fields[key]
		if !ok {
			return &failure{message: "nothing was changed", errors: []repo.Finding{{
				Code: "undeclared", Message: fmt.Sprintf("field %q is not declared", key)}}}
		}
		if f.Content != inContent {
			if f.Content {
				return failf("%q is a content field, use content.%s", key, key)
			}
			return failf("%q is not a content field, use %s", key, key)
		}
		v, err := parseScalar(f.Type, value)
		if err != nil {
			return err
		}
		target := req.Fields
		if inContent {
			target = req.Content
		}
		// A missing field counts as its default, so writing that changes nothing.
		if _, had := target[key]; had || v != f.Default {
			target[key] = v
		}
	}
	return nil
}

func newUUID() string {
	var b [16]byte
	rand.Read(b[:]) // never fails, see crypto/rand
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// writeResult turns the outcome of a requirement command into output. The text
// form names the changed requirements only if show is set.
func writeResult(o *outcome, show bool) *result {
	res := newResult()
	res.json["commit"] = nil
	if o.commit != "" {
		res.json["commit"] = o.commit
	}
	res.json["changed"] = append([]change{}, o.changed...)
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

func addNotices(res *result, r *repo.Repository, notices []repo.Finding) {
	if len(notices) == 0 {
		return
	}
	res.json["notices"] = notices
	for _, n := range notices {
		res.printf("notice: %s  %s  %s\n", r.ShortID(n.ID), n.Code, n.Message)
	}
}

func (in *invocation) nothingToDo(o *outcome) {
	if o.commit == "" {
		fmt.Fprintln(in.env.Stderr, "shall: nothing to change")
	}
}

func runNew(ctx context.Context, in *invocation) (*result, error) {
	message, err := in.message(true)
	if err != nil {
		return nil, err
	}
	text, ok := in.flag("--text")
	if !ok {
		return nil, failf("usage: shall new --text <text> [<field> <value>]... -m <message>")
	}
	for i := 0; i < len(in.args); i += 2 {
		if in.args[i] == "content.text" {
			return nil, failf("content.text is already given with --text")
		}
	}
	o, err := in.write(ctx, message, func(m *mutation) error {
		req := &repo.Requirement{
			ID: newUUID(), Status: "draft", Group: []string{}, Labels: []string{},
			Fields: map[string]any{}, Content: map[string]any{},
		}
		if m.repo.Requirements[req.ID] != nil {
			return errors.New("the random ID is already in use, try again")
		}
		for name, f := range m.repo.Config.Fields {
			if f.Content {
				req.Content[name] = f.Default
			} else {
				req.Fields[name] = f.Default
			}
		}
		pairs := append([]string{"content.text", text}, in.args...)
		if err := in.assign(&m.repo.Config, req, pairs); err != nil {
			return err
		}
		return m.put(nil, req)
	})
	if err != nil {
		return nil, err
	}
	return writeResult(o, true), nil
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

func runModify(ctx context.Context, in *invocation) (*result, error) {
	if err := in.wantArgs(3, -1, "modify <id> <field> <value>... -m <message>"); err != nil {
		return nil, err
	}
	message, err := in.message(true)
	if err != nil {
		return nil, err
	}
	o, err := in.write(ctx, message, func(m *mutation) error {
		old, err := current(m.repo, in.args[0])
		if err != nil {
			return err
		}
		req := old.Clone()
		if err := in.assign(&m.repo.Config, req, in.args[1:]); err != nil {
			return err
		}
		return m.put(old, req)
	})
	if err != nil {
		return nil, err
	}
	in.nothingToDo(o)
	return writeResult(o, true), nil
}

func runLink(ctx context.Context, in *invocation) (*result, error) {
	return in.changeLink(ctx, false)
}

func runUnlink(ctx context.Context, in *invocation) (*result, error) {
	return in.changeLink(ctx, true)
}

func (in *invocation) changeLink(ctx context.Context, remove bool) (*result, error) {
	if err := in.wantArgs(3, 3, in.name+" <id> <type> <id> -m <message>"); err != nil {
		return nil, err
	}
	typ := in.args[1]
	if !slices.Contains(repo.LinkTypes, typ) {
		return nil, failf("unknown link type %q, use %s", typ, strings.Join(repo.LinkTypes, ", "))
	}
	message, err := in.message(true)
	if err != nil {
		return nil, err
	}
	o, err := in.write(ctx, message, func(m *mutation) error {
		old, err := current(m.repo, in.args[0])
		if err != nil {
			return err
		}
		target, version, err := m.repo.Resolve(in.args[2])
		if err != nil {
			return err
		}
		req := old.Clone()
		i := slices.IndexFunc(req.Links, func(l repo.Link) bool {
			return l.Type == typ && l.Target == target.ID
		})
		if remove {
			if i < 0 {
				return nil
			}
			if version != "" && version != req.Links[i].Version {
				return failf("the link points to %s, not to %s",
					m.repo.ShortAnchor(target.ID, req.Links[i].Version),
					m.repo.ShortAnchor(target.ID, version))
			}
			req.Links = slices.Delete(req.Links, i, i+1)
			return m.put(old, req)
		}
		if version != "" && version != target.Version() {
			return failf("a link is made to the current version, which is %s",
				m.repo.ShortAnchor(target.ID, target.Version()))
		}
		link := repo.Link{Type: typ, Target: target.ID, Version: target.Version()}
		if i < 0 {
			req.Links = append(req.Links, link)
		} else {
			req.Links[i] = link
		}
		return m.put(old, req)
	})
	if err != nil {
		return nil, err
	}
	in.nothingToDo(o)
	return writeResult(o, false), nil
}

// declaration runs group, label and field. apply returns false if the
// configuration already is as requested.
func (in *invocation) declaration(ctx context.Context, key string,
	view func(*repo.Config, *result),
	apply func(*repo.Config) (bool, error)) (*result, error) {

	res := newResult()
	if len(in.args) == 0 {
		if len(in.flags) > 0 {
			return nil, failf("shall %s without add or remove takes no flags", in.name)
		}
		_, r, err := in.load(ctx)
		if err != nil {
			return nil, err
		}
		view(&r.Config, res)
		return res, nil
	}
	message, err := in.message(false)
	if err != nil {
		return nil, err
	}
	o, err := in.write(ctx, message, func(m *mutation) error {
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
	if o.commit != "" {
		res.json["commit"] = o.commit
	}
	return res, nil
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
		if remove == (i < 0) {
			return false, nil
		}
		if remove {
			c.Groups = slices.Delete(c.Groups, i, i+1)
		} else {
			c.Groups = append(c.Groups, path)
			slices.SortFunc(c.Groups, slices.Compare)
		}
		return true, nil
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
		if remove == (i < 0) {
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
			res.printf("\n")
		}
	}
	return in.declaration(ctx, "field", view, func(c *repo.Config) (bool, error) {
		old, exists := c.Fields[name]
		switch {
		case remove && exists:
			delete(c.Fields, name)
			return true, nil
		case remove || (exists && old == field):
			return false, nil
		case exists:
			return false, failf("field %q is already declared differently", name)
		}
		c.Fields[name] = field
		return true, nil
	})
}

func runInit(ctx context.Context, in *invocation) (res *result, err error) {
	if err := in.wantArgs(0, 1, "init [<directory>]"); err != nil {
		return nil, err
	}
	dir := in.env.Dir
	if len(in.args) == 1 {
		if dir = in.args[0]; !filepath.IsAbs(dir) {
			dir = filepath.Join(in.env.Dir, dir)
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
		if err := git.Init(ctx); err != nil {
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
	unlock, err := git.Lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err := git.CheckClean(ctx); err != nil {
		return nil, err
	}

	res = newResult()
	if _, err := os.Stat(filepath.Join(dir, repo.ConfigFile)); err == nil {
		snap, err := repo.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		_, errs, _, err := repo.Load(snap)
		if err != nil {
			return nil, err
		}
		if len(errs) > 0 {
			return nil, &failure{message: "there is an invalid repository already", errors: errs}
		}
		fmt.Fprintln(in.env.Stderr, "shall: already a Shall repository, nothing to change")
		return res, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if _, err := os.Lstat(filepath.Join(dir, repo.RequirementsDir)); !errors.Is(err, fs.ErrNotExist) {
		return nil, failf("%s exists already, but there is no %s",
			repo.RequirementsDir, repo.ConfigFile)
	}
	if _, _, err := git.Author(ctx); err != nil {
		return nil, err
	}
	config := repo.Config{SpecVersion: repo.SpecVersion}
	commit, err := git.Commit(ctx,
		map[string][]byte{repo.ConfigFile: repo.EncodeConfig(&config)},
		"Initialize requirements repository\n")
	if err != nil {
		return nil, err
	}
	res.json["commit"] = commit
	return res, nil
}
