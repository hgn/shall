package cli

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"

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
	if t := r.Requirements[l.Target]; t != nil && t.Version() == l.Version {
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
	for _, source := range r.IDs() {
		for _, l := range r.Requirements[source].Links {
			if l.Target == id {
				out = append(out, backlinkView{Type: l.Type, Source: source, State: linkState(r, l)})
			}
		}
	}
	return out
}

// object is the requirement object of 8.6 without the parts that can be left out.
func object(r *repo.Repository, req *repo.Requirement) map[string]any {
	o := map[string]any{
		"id":      req.ID,
		"version": req.Version(),
		"status":  req.Status,
		"group":   req.Group,
		"labels":  req.Labels,
		"content": req.Content,
	}
	for name, f := range r.Config.Fields {
		if !f.Content {
			o[name] = f.Default
		}
	}
	maps.Copy(o, req.Fields)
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

func printContent(res *result, c map[string]any) {
	if s, ok := c["text"].(string); ok {
		indent(res, "text", s)
	}
	if s, ok := c["formal"].(string); ok {
		language, _ := c["formal-language"].(string)
		indent(res, "formal ("+language+")", s)
	}
	for _, k := range slices.Sorted(maps.Keys(c)) {
		if strings.HasPrefix(k, "x-") {
			res.printf("content.%s: %v\n", k, c[k])
		}
	}
}

func runShow(ctx context.Context, in *invocation) (*result, error) {
	if err := in.wantArgs(1, 1, "show <id or anchor> [--log] [--versions]"); err != nil {
		return nil, err
	}
	_, r, err := in.load(ctx)
	if err != nil {
		return nil, err
	}
	req, version, err := r.Resolve(in.args[0])
	if err != nil {
		return nil, err
	}
	if version == "" {
		version = req.Version()
	}
	content, ok := req.ContentOf(version)
	if !ok {
		return nil, failf("there is no content for version %.8s", version)
	}
	old := version != req.Version()

	res := newResult()
	o := object(r, req)
	o["version"], o["content"] = version, content
	if old {
		o["current"] = false
	}
	o["rationale"] = req.Rationale
	out := links(r, req)
	back := backlinks(r, req.ID)
	o["links"], o["backlinks"] = out, back
	omitted := []string{}

	res.printf("%s  %s\n", r.ShortAnchor(req.ID, version), req.Status)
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
	for _, k := range slices.Sorted(maps.Keys(r.Config.Fields)) {
		if !r.Config.Fields[k].Content {
			res.printf("%s: %v\n", k, o[k])
		}
	}
	printContent(res, content)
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
			who := e.Author
			if e.Agent != "" {
				who += " via " + e.Agent
			}
			res.printf("  %.4s  %s  %s  %s\n", e.ID, r.ShortVersion(req.ID, e.Version),
				e.Date.Format(repo.DateFormat), who)
			res.printf("        %s\n", strings.ReplaceAll(e.Message, "\n", "\n        "))
			for _, k := range slices.Sorted(maps.Keys(e.Set)) {
				format := "        set %s = %v\n"
				if _, ok := e.Set[k].(string); ok {
					format = "        set %s = %q\n"
				}
				res.printf(format, k, e.Set[k])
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
			versions[v] = c
			if v != version {
				res.printf("version %s:\n", r.ShortVersion(req.ID, v))
				printContent(res, c)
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
	if len(hints) > 0 {
		res.printf("omitted: %s\n", strings.Join(hints, ", "))
	}
	res.json["requirement"] = o
	return res, nil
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
	if err := in.wantArgs(0, 0, "list [--group <group>] [--label <label>]..."); err != nil {
		return nil, err
	}
	_, r, err := in.load(ctx)
	if err != nil {
		return nil, err
	}
	var groups [][]string
	for _, g := range in.flags["--group"] {
		path := strings.Split(g, ":")
		if !r.Config.HasGroup(path) {
			return nil, failf("group %q is not declared", g)
		}
		groups = append(groups, path)
	}
	labels := in.flags["--label"]
	for _, l := range labels {
		if !slices.Contains(r.Config.Labels, l) {
			return nil, failf("label %q is not declared", l)
		}
	}

	res := newResult()
	list := []map[string]any{}
	for _, id := range r.IDs() {
		req := r.Requirements[id]
		if slices.ContainsFunc(groups, func(g []string) bool {
			return len(req.Group) < len(g) || !slices.Equal(req.Group[:len(g)], g)
		}) || slices.ContainsFunc(labels, func(l string) bool {
			return !slices.Contains(req.Labels, l)
		}) {
			continue
		}
		o := object(r, req)
		o["omitted"] = []string{"rationale", "links", "backlinks", "log", "versions"}
		list = append(list, o)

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
	res.json["requirements"] = list
	if len(list) > 0 {
		res.printf("omitted: formal, fields, rationale, links, log, versions (shall show <id>)\n")
	}
	return res, nil
}

func runDiff(ctx context.Context, in *invocation) (*result, error) {
	if err := in.wantArgs(2, 2, "diff <anchor> <anchor>"); err != nil {
		return nil, err
	}
	_, r, err := in.load(ctx)
	if err != nil {
		return nil, err
	}
	res := newResult()
	var contents [2]map[string]any
	var anchors [2]string
	for i, arg := range in.args {
		req, version, err := r.Resolve(arg)
		if err != nil {
			return nil, err
		}
		if version == "" {
			version = req.Version()
		}
		c, ok := req.ContentOf(version)
		if !ok {
			return nil, failf("there is no content for version %.8s", version)
		}
		contents[i], anchors[i] = c, r.ShortAnchor(req.ID, version)
		key := []string{"from", "to"}[i]
		res.json[key] = map[string]any{"anchor": req.ID + ":" + version, "content": c}
	}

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
	if err := in.wantArgs(0, 0, "check"); err != nil {
		return nil, err
	}
	git, err := root(ctx, in.env)
	if err != nil {
		return nil, err
	}
	snap, err := repo.ReadDir(git.Dir)
	if err != nil {
		return nil, err
	}
	r, errs, notices, err := repo.Load(snap)
	if err != nil {
		return nil, err
	}
	res := newResult()
	res.json["errors"] = append([]repo.Finding{}, errs...)
	for _, e := range errs {
		id := ""
		if e.ID != "" {
			id = r.ShortID(e.ID) + "  "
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

// judge compares one anchor with a state. The second result is the short form
// for text output.
func judge(r *repo.Repository, anchor string) (*outdatedView, string, error) {
	id, short, isAnchor := strings.Cut(anchor, ":")
	if id == "" || (isAnchor && short == "") || strings.Contains(short, ":") {
		return nil, "", failf("%q is not an anchor", anchor)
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
	version := req.Version()
	if isAnchor {
		if _, version, err = r.Resolve(anchor); err != nil {
			return unknown(err)
		}
	}
	v := &outdatedView{Anchor: req.ID + ":" + version, Results: []string{}}
	if version != req.Version() {
		v.Results = append(v.Results, "changed")
		messages := repo.ContentMessages(req, version)
		v.Messages = &messages
	}
	if req.Status != "active" {
		v.Results = append(v.Results, "inactive")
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
	snap, err := git.Tree(ctx, commit, repo.ConfigFile, repo.RequirementsDir)
	if err != nil {
		return nil, err
	}
	r, err := in.decode(snap)
	if err != nil {
		return nil, err
	}

	res := newResult()
	list := []*outdatedView{}
	current := 0
	for _, a := range anchors {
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
			case "inactive":
				res.printf("  %s", v.Status)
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
	res.printf("%d of %d current, not listed\n", current, len(anchors))
	res.json["compared-with"] = commit
	res.json["current"] = current
	res.json["outdated"] = list
	return res, nil
}
