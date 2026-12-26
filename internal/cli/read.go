package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"shall/internal/partner"
	"shall/internal/repo"
)

type linkView struct {
	Type   string `json:"type"`
	Target string `json:"target"`
	State  string `json:"state"`

	link repo.Link
}

type backlinkView struct {
	Type   string `json:"type"`
	Source string `json:"source"`
	State  string `json:"state"`
}

func linkState(r *repo.Repository, l repo.Link) string {
	if t := r.Lookup(l.Target); t != nil && t.Version() == l.Version {
		return "current"
	}
	return "unresolved"
}

func links(r *repo.Repository, req *repo.Requirement) []linkView {
	out := []linkView{}
	for _, l := range req.Links {
		out = append(out, linkView{Type: l.Type, Target: l.Anchor(), State: linkState(r, l), link: l})
	}
	return out
}

func backlinks(r *repo.Repository, id string) []backlinkView {
	out := []backlinkView{}
	for _, source := range r.AllIDs() {
		for _, l := range r.Lookup(source).Links {
			if l.Target == id {
				out = append(out, backlinkView{Type: l.Type, Source: source, State: linkState(r, l)})
			}
		}
	}
	return out
}

type attachmentView struct {
	repo.Attachment
	Size *int `json:"size,omitempty"` // unknown if the file is missing
}

func views(req *repo.Requirement, list []repo.Attachment) []attachmentView {
	out := []attachmentView{}
	for _, a := range list {
		v := attachmentView{Attachment: a}
		if data, ok := req.Files[a.Hash]; ok {
			size := len(data)
			v.Size = &size
		}
		out = append(out, v)
	}
	return out
}

// contentView is a content table as output: its attachments also carry their
// size.
func contentView(req *repo.Requirement, content map[string]any) map[string]any {
	list := repo.ContentAttachments(content)
	if len(list) == 0 {
		return content
	}
	content = maps.Clone(content)
	content["attachment"] = views(req, list)
	return content
}

// object is the requirement object of 8.6 without the parts that can be left out.
func object(r *repo.Repository, req *repo.Requirement) map[string]any {
	o := map[string]any{
		"id":      req.ID,
		"version": req.Version(),
		"status":  req.Status,
		"group":   req.Group,
		"labels":  req.Labels,
		"content": contentView(req, req.Content),
	}
	for name, f := range r.ConfigOf(req.ID).Fields {
		if f.Content || f.Retired {
			continue
		}
		o[name] = f.Default
		if v, ok := req.Fields[name]; ok {
			o[name] = v
		}
	}
	return o
}

func logObject(e repo.Entry) map[string]any {
	o := e.Table()
	o["id"] = e.ID
	return o
}

func indent(res *result, key, value string) {
	if !strings.Contains(value, "\n") {
		res.printf("%s: %s\n", key, value)
		return
	}
	res.printf("%s:\n  %s\n", key, strings.ReplaceAll(value, "\n", "\n  "))
}

func printAttachments(res *result, req *repo.Requirement, list []repo.Attachment, kind string) {
	for _, a := range views(req, list) {
		size := "missing"
		if a.Size != nil {
			size = plural(*a.Size, "byte", "bytes")
		}
		indent(res, fmt.Sprintf("attachment %s (%s, %s, %s)", a.Name, kind, a.Type, size),
			a.Description)
	}
}

func printContent(res *result, req *repo.Requirement, c map[string]any) {
	if s, ok := c["text"].(string); ok {
		indent(res, "text", s)
	}
	if s, ok := c["formal"].(string); ok {
		language, _ := c["formal-language"].(string)
		indent(res, "formal ("+language+")", s)
	}
	for _, k := range slices.Sorted(maps.Keys(c)) {
		if strings.HasPrefix(k, "x-") {
			res.printf("%s: %v\n", k, c[k])
		}
	}
	printAttachments(res, req, repo.ContentAttachments(c), "binding")
}

// isText reports whether data can be shown on a terminal without harm.
func isText(data []byte) bool {
	return utf8.Valid(data) && !bytes.ContainsFunc(data, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
	})
}

func (in *invocation) showAttachment(req *repo.Requirement, content map[string]any,
	name string) (*result, error) {

	// The shown version comes first; outside of content there is only today's.
	list := append(repo.ContentAttachments(content), req.Attachments...)
	i := slices.IndexFunc(list, named(name))
	if i < 0 {
		return nil, failf("there is no attachment %q", name)
	}
	a := views(req, list[i:i+1])[0]
	data, ok := req.Files[a.Hash]
	if !ok {
		return nil, &failure{message: "the file of the attachment does not exist",
			errors: in.warnings}
	}
	if repo.FileHash(data) != a.Hash {
		return nil, &failure{message: fmt.Sprintf("the file of attachment %q does not match "+
			"its hash", name), errors: in.warnings}
	}
	if in.env.Terminal && !in.has("--json") && !isText(data) {
		return nil, failf("%q is binary, redirect the output to a file", name)
	}
	res := newResult()
	res.raw = data
	res.json["attachment"] = struct {
		attachmentView
		Data []byte `json:"data"`
	}{a, data}
	return res, nil
}

func runShow(ctx context.Context, in *invocation) (*result, error) {
	const form = "show <id or anchor> [--log] [--versions] | --attachment <name>"
	if err := in.wantArgs(1, 1, form); err != nil {
		return nil, err
	}
	name, wantAttachment := in.flag("--attachment")
	if wantAttachment && (in.has("--log") || in.has("--versions")) {
		return nil, failf("usage: shall %s", form)
	}
	r, errs, err := in.load(ctx)
	if err != nil {
		return nil, err
	}
	req, version, err := resolve(r, errs, in.args[0])
	if err != nil {
		return nil, err
	}
	in.concern(errs, req.ID)
	if version == "" {
		version = req.Version()
	}
	content, ok := req.ContentOf(version)
	if !ok {
		return nil, &failure{message: fmt.Sprintf("there is no content for version %.8s", version),
			errors: in.warnings}
	}
	if wantAttachment {
		return in.showAttachment(req, content, name)
	}
	old := version != req.Version()

	res := newResult()
	o := object(r, req)
	o["version"], o["content"] = version, contentView(req, content)
	o["rationale"] = req.Rationale
	o["attachment"] = views(req, req.Attachments)
	out := links(r, req)
	back := backlinks(r, req.ID)
	o["links"], o["backlinks"] = out, back
	omitted := []string{}

	res.printf("%s  %s\n", r.ShortAnchor(req.ID, version), req.Status)
	if r.Requirements[req.ID] == nil {
		o["partner"] = r.Foreign[req.ID].Partner
		res.printf("from partner %s, read-only\n", r.Foreign[req.ID].Partner)
	}
	if old {
		res.printf("not current, the current version is %s\n",
			r.ShortAnchor(req.ID, req.Version()))
	}
	if len(req.Group) > 0 {
		res.printf("group: %s\n", repo.JoinGroup(req.Group))
	}
	if len(req.Labels) > 0 {
		res.printf("labels: %s\n", strings.Join(req.Labels, ", "))
	}
	for _, k := range slices.Sorted(maps.Keys(r.ConfigOf(req.ID).Fields)) {
		if v, ok := o[k]; ok && strings.HasPrefix(k, "x-") {
			res.printf("%s: %v\n", k, v)
		}
	}
	printContent(res, req, content)
	printAttachments(res, req, req.Attachments, "illustration")
	if req.Rationale != "" {
		indent(res, "rationale", req.Rationale)
	}
	for _, l := range out {
		res.printf("link: %s %s  %s\n", l.Type,
			r.ShortAnchor(l.link.Target, l.link.Version), l.State)
	}
	for _, b := range back {
		res.printf("backlink: %s by %s  %s\n", b.Type, r.ShortID(b.Source), b.State)
	}

	if in.has("--log") {
		entries := []map[string]any{}
		res.printf("log:\n")
		for _, e := range req.Log {
			entries = append(entries, logObject(e))
			printEntry(res, r, req.ID, e)
		}
		o["log"] = entries
	} else {
		omitted = append(omitted, "log")
	}
	older := len(req.LogVersions()) - 1
	if in.has("--versions") {
		versions := map[string]any{}
		for _, v := range req.LogVersions() {
			c, ok := req.ContentOf(v)
			if !ok {
				continue
			}
			versions[v] = contentView(req, c)
			if v != version {
				res.printf("version %s:\n", r.ShortVersion(req.ID, v))
				printContent(res, req, c)
			}
		}
		o["versions"] = versions
	} else {
		omitted = append(omitted, "versions")
	}
	o["omitted"] = omitted
	var hints []string
	if !in.has("--log") {
		hints = append(hints, plural(len(req.Log), "log entry", "log entries")+" (--log)")
	}
	if !in.has("--versions") && older > 0 {
		hints = append(hints, plural(older, "other version", "other versions")+" (--versions)")
	}
	if len(views(req, req.Attachments))+len(repo.ContentAttachments(content)) > 0 {
		hints = append(hints, "attached data (--attachment <name>)")
	}
	if len(hints) > 0 {
		res.printf("omitted: %s\n", strings.Join(hints, ", "))
	}
	res.json["requirement"] = o
	res.json["current"] = !old
	return res, nil
}

func printEntry(res *result, r *repo.Repository, id string, e repo.Entry) {
	who := e.Author
	if e.Agent != "" {
		who += " via " + e.Agent
	}
	res.printf("  %.4s  %s  %s  %s\n", e.ID, r.ShortVersion(id, e.Version),
		e.Date.Format(repo.DateFormat), who)
	res.printf("        %s\n", strings.ReplaceAll(e.Message, "\n", "\n        "))
	for _, k := range slices.Sorted(maps.Keys(e.Set)) {
		switch v := e.Set[k].(type) {
		case string:
			res.printf("        set %s = %q\n", k, v)
		default:
			if k != "attachment" {
				res.printf("        set %s = %v\n", k, v)
				continue
			}
			var names []string
			list, _ := v.([]any)
			for _, a := range list {
				m, _ := a.(map[string]any)
				names = append(names, fmt.Sprintf("%v %.8v", m["name"], m["hash"]))
			}
			res.printf("        set attachment = [%s]\n", strings.Join(names, ", "))
		}
	}
	for _, pair := range []struct {
		sign  string
		links []string
	}{{"-", e.LinkRemove}, {"+", e.LinkAdd}} {
		for _, s := range pair.links {
			if l, ok := repo.ParseLink(s); ok {
				res.printf("        link %s %s %s\n", pair.sign, l.Type,
					r.ShortAnchor(l.Target, l.Version))
			}
		}
	}
}

const listWidth = 60

// shorten returns the beginning of the first line and whether text is missing.
func shorten(s string) (string, bool) {
	line, _, cut := strings.Cut(s, "\n")
	if r := []rune(line); len(r) > listWidth {
		return string(r[:listWidth]), true
	}
	return line, cut
}

func runList(ctx context.Context, in *invocation) (*result, error) {
	if in.has("--filter") {
		return nil, failf("list --filter is not implemented in this prototype")
	}
	if err := in.wantArgs(0, 0, "list [--group <group>] [--labels <labels>]"); err != nil {
		return nil, err
	}
	r, errs, err := in.load(ctx)
	if err != nil {
		return nil, err
	}
	var group []string
	if g, ok := in.flag("--group"); ok {
		group = strings.Split(g, ":")
		if !r.Config.HasGroup(group) {
			return nil, failf("group %q is not declared", g)
		}
	}
	var labels []string
	if l, ok := in.flag("--labels"); ok {
		for _, label := range strings.Split(l, ",") {
			label = strings.TrimSpace(label)
			if !slices.Contains(r.Config.Labels, label) {
				return nil, failf("label %q is not declared", label)
			}
			labels = append(labels, label)
		}
	}

	res := newResult()
	list := []map[string]any{}
	var output []string
	for _, id := range r.IDs() {
		req := r.Requirements[id]
		if len(req.Group) < len(group) || !slices.Equal(req.Group[:len(group)], group) ||
			slices.ContainsFunc(labels, func(l string) bool {
				return !slices.Contains(req.Labels, l)
			}) {
			continue
		}
		o := object(r, req)
		o["omitted"] = []string{"rationale", "attachment", "links", "backlinks", "log", "versions"}
		list = append(list, o)
		output = append(output, id)

		text, cut := shorten(req.Text())
		if cut {
			text += "... (shortened)"
		}
		res.printf("%s  %s", r.ShortAnchor(id, req.Version()), req.Status)
		if len(req.Group) > 0 {
			res.printf("  %s", repo.JoinGroup(req.Group))
		}
		if len(req.Labels) > 0 {
			res.printf("  [%s]", strings.Join(req.Labels, ","))
		}
		res.printf("  %s\n", text)
	}
	// A requirement that cannot be read at all is left out, which has to be said.
	for _, f := range errs {
		for _, id := range f.IDs {
			if r.Requirements[id] == nil {
				output = append(output, id)
			}
		}
	}
	in.concern(errs, output...)
	res.json["requirements"] = list
	if len(list) > 0 {
		res.printf("omitted: formal, fields, rationale, attachments, links, log, versions " +
			"(shall show <id>)\n")
	}
	return res, nil
}

func runDiff(ctx context.Context, in *invocation) (*result, error) {
	if err := in.wantArgs(2, 2, "diff <anchor> <anchor>"); err != nil {
		return nil, err
	}
	r, errs, err := in.load(ctx)
	if err != nil {
		return nil, err
	}
	res := newResult()
	var ids []string
	var contents [2]map[string]any
	var anchors [2]string
	for i, arg := range in.args {
		req, version, err := resolve(r, errs, arg)
		if err != nil {
			return nil, err
		}
		if version == "" {
			version = req.Version()
		}
		c, ok := req.ContentOf(version)
		if !ok {
			return nil, &failure{
				message: fmt.Sprintf("there is no content for version %.8s", version), errors: errs}
		}
		ids = append(ids, req.ID)
		contents[i], anchors[i] = c, r.ShortAnchor(req.ID, version)
		key := []string{"from", "to"}[i]
		res.json[key] = map[string]any{"anchor": req.ID + ":" + version, "content": c}
	}

	in.concern(errs, ids...)

	res.printf("--- %s\n+++ %s\n", anchors[0], anchors[1])
	keys := map[string]any{}
	maps.Copy(keys, contents[0])
	maps.Copy(keys, contents[1])
	same := true
	for _, k := range slices.Sorted(maps.Keys(keys)) {
		if reflect.DeepEqual(contents[0][k], contents[1][k]) {
			continue
		}
		same = false
		res.printf("%s:\n", k)
		for i, sign := range []string{"-", "+"} {
			if k == "attachment" {
				for _, a := range repo.ContentAttachments(contents[i]) {
					res.printf("%s %s  %s  %.8s  %q\n", sign, a.Name, a.Type, a.Hash, a.Description)
				}
				continue
			}
			if v, ok := contents[i][k]; ok {
				if s, isString := v.(string); isString {
					v = strings.ReplaceAll(s, "\n", "\n"+sign+" ")
				}
				res.printf("%s %v\n", sign, v)
			}
		}
	}
	if same {
		res.printf("the content is identical\n")
	}
	return res, nil
}

func runCheck(ctx context.Context, in *invocation) (*result, error) {
	if err := in.wantArgs(0, 0, "check [--history]"); err != nil {
		return nil, err
	}
	git, err := root(ctx, in.env)
	if err != nil {
		return nil, err
	}
	r, errs, notices, err := loadWorktree(ctx, git)
	if err != nil {
		return nil, err
	}
	if in.has("--history") && git.HasCommits(ctx) {
		h, err := walkHistory(ctx, git)
		if err != nil {
			return nil, err
		}
		historyErrs, historyNotices := historyFindings(h)
		errs = append(errs, historyErrs...)
		notices = append(notices, historyNotices...)
	}
	res := newResult()
	res.remind = true
	res.json["errors"] = append([]repo.Finding{}, errs...)
	for _, e := range errs {
		id := ""
		if len(e.IDs) > 0 {
			id = shortIDs(r, e.IDs) + "  "
		}
		res.printf("error: %s%s  %s\n", id, e.Code, e.Message)
		res.code = ExitFindings
	}
	addNotices(res, r, notices)
	res.printf("%s, %s in %s\n", plural(len(errs), "error", "errors"),
		plural(len(notices), "notice", "notices"),
		plural(len(r.Requirements), "requirement", "requirements"))
	return res, nil
}

type outdatedView struct {
	Anchor   string    `json:"anchor"`
	Results  []string  `json:"results"`
	Current  string    `json:"current,omitempty"`
	Status   string    `json:"status,omitempty"`
	Messages *[]string `json:"messages,omitempty"`
}

// unreadable returns the requirements that match prefix but could not be read.
func unreadable(r *repo.Repository, errs []repo.Finding, prefix string) []string {
	var out []string
	for _, f := range errs {
		for _, id := range f.IDs {
			if r.Requirements[id] == nil && strings.HasPrefix(id, prefix) {
				out = append(out, id)
			}
		}
	}
	return out
}

// judge compares one anchor with a state. The second result is the short form
// for text output.
func judge(r *repo.Repository, anchor string) (*outdatedView, string, error) {
	id, short, _ := strings.Cut(anchor, ":")
	if id == "" || short == "" || strings.Contains(short, ":") {
		return nil, "", failf("%q is not an anchor <id>:<version>, a bare ID always means "+
			"the current version", anchor)
	}
	unknown := func(err error) (*outdatedView, string, error) {
		if errors.Is(err, repo.ErrUnknown) {
			return &outdatedView{Anchor: anchor, Results: []string{"unknown"}}, anchor, nil
		}
		return nil, "", err
	}
	req, err := r.ResolveID(id)
	if err != nil {
		return unknown(err)
	}
	_, version, err := r.Resolve(anchor)
	if err != nil {
		return unknown(err)
	}
	v := &outdatedView{Anchor: req.ID + ":" + version, Results: []string{}}
	if version != req.Version() {
		v.Results = append(v.Results, "changed")
		messages := repo.ContentMessages(req, version)
		v.Messages = &messages
	}
	if req.Status == "rejected" || req.Status == "retired" {
		v.Results = append(v.Results, "ended")
	}
	if len(v.Results) == 0 {
		return nil, "", nil
	}
	v.Current, v.Status = req.Anchor(), req.Status
	return v, r.ShortAnchor(req.ID, version), nil
}

func runOutdated(ctx context.Context, in *invocation) (*result, error) {
	if err := in.wantArgs(1, -1, "outdated [--against <commit or branch>] <anchor>..."); err != nil {
		return nil, err
	}
	var anchors []string
	for _, a := range in.args {
		v, err := in.value(a)
		if err != nil {
			return nil, err
		}
		anchors = append(anchors, strings.Fields(v)...)
	}
	if len(anchors) == 0 {
		return nil, failf("at least one anchor is required")
	}
	git, err := root(ctx, in.env)
	if err != nil {
		return nil, err
	}
	rev, ok := in.flag("--against")
	if !ok {
		rev = "HEAD"
	}
	commit, err := git.Resolve(ctx, rev)
	if err != nil {
		return nil, err
	}
	snap, err := git.Tree(ctx, commit, repo.Files...)
	if err != nil {
		return nil, err
	}
	store, err := partner.Open(ctx, git)
	if err != nil {
		return nil, err
	}
	r, errs, _, err := repo.Load(snap, store.Resolver(ctx))
	if err != nil {
		return nil, err
	}

	res := newResult()
	list := []*outdatedView{}
	current := 0
	var ids []string
	for _, a := range anchors {
		id, _, _ := strings.Cut(a, ":")
		if req, err := r.ResolveID(id); err == nil {
			ids = append(ids, req.ID)
		} else {
			ids = append(ids, unreadable(r, errs, id)...)
		}
		v, shown, err := judge(r, a)
		if err != nil {
			return nil, err
		}
		if v == nil {
			current++
			continue
		}
		list = append(list, v)
		res.code = ExitFindings
		res.printf("%s", shown)
		if v.Messages != nil {
			id, version, _ := strings.Cut(v.Current, ":")
			res.printf("  changed  -> %s", r.ShortVersion(id, version))
		}
		for _, what := range v.Results {
			switch what {
			case "ended":
				res.printf("  ended  %s", v.Status)
			case "unknown":
				res.printf("  unknown")
			}
		}
		if v.Messages != nil {
			for _, m := range *v.Messages {
				first, _, _ := strings.Cut(m, "\n")
				res.printf("  %q", first)
			}
		}
		res.printf("\n")
	}
	in.concern(errs, ids...)
	res.printf("%d of %d current, not listed\n", current, len(anchors))
	res.json["compared-with"] = commit
	res.json["current"] = current
	res.json["outdated"] = list
	return res, nil
}
