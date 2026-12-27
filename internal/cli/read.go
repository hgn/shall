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

	"github.com/hgn/shall/internal/gitx"
	"github.com/hgn/shall/internal/partner"
	"github.com/hgn/shall/internal/repo"
)

type linkView struct {
	Type   string `json:"type"`
	Target string `json:"target"`
}

type backlinkView struct {
	Type   string `json:"type"`
	Source string `json:"source"`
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
	const form = "show <id or anchor> [--full] [--log] [--versions] | --attachment <name>\n" +
		"       shall show <id> --snapshot <snapshot> [--full | --attachment <name>]"
	if err := in.wantArgs(1, 1, form); err != nil {
		return nil, err
	}
	name, wantAttachment := in.flag("--attachment")
	if wantAttachment && (in.has("--full") || in.has("--log") || in.has("--versions")) {
		return nil, failf("usage: shall %s", form)
	}
	at, atSnapshot := in.flag("--snapshot")
	if atSnapshot && (in.has("--log") || in.has("--versions") ||
		strings.Contains(in.args[0], ":")) {
		return nil, failf("usage: shall %s", form)
	}
	r, errs, err := in.load(ctx)
	if err != nil {
		return nil, err
	}
	var req *repo.Requirement
	var version string
	var snapshot *repo.Snapshot
	if atSnapshot {
		if snapshot, err = findSnapshot(r, at); err != nil {
			return nil, err
		}
		then, err := in.at(ctx, repository{r, errs}, snapshot)
		if err != nil {
			return nil, err
		}
		r, errs = then.r, then.errs
		id, err := repo.MatchID(in.args[0], r.AllIDs())
		if err != nil {
			return nil, &failure{message: err.Error(), errors: errs}
		}
		if req = r.Lookup(id); req == nil {
			return nil, &failure{message: fmt.Sprintf("%s did not exist at the snapshot %s",
				r.ShortID(id), snapshot.Name), errors: errs}
		}
	} else if req, version, err = resolve(r, errs, in.args[0]); err != nil {
		return nil, err
	}
	in.concern(errs, req.ID)
	if version == "" {
		version = req.Version()
	}
	content, ok := req.ContentOf(version)
	if !ok {
		return nil, &failure{message: fmt.Sprintf("there is no content for version %s",
			r.ShortVersion(req.ID, version)),
			errors: in.warnings}
	}
	if wantAttachment {
		return in.showAttachment(req, content, name)
	}
	old := version != req.Version()

	res := newResult()
	o := requirementObject(r, req, version, content, shape{
		full: in.has("--full"), log: in.has("--log"), versions: in.has("--versions")})
	g := newGraph(r)

	res.printf("%s  %s\n", r.ShortAnchor(req.ID, version), req.Status)
	if snapshot != nil {
		res.printf("at snapshot %s  %s\n", snapshot.Name, snapshot.Dir)
	}
	res.printf("modified: %s\n", modified(req, repo.TextDate))
	if r.Requirements[req.ID] == nil {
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
		f := r.ConfigOf(req.ID).Fields[k]
		if v, ok := req.Fields[k]; !f.Retired && !f.Content {
			if !ok {
				v = f.Default
			}
			res.printf("%s: %v\n", k, v)
		}
	}
	printContent(res, req, content)
	printAttachments(res, req, req.Attachments, "illustration")
	if req.Rationale != "" {
		indent(res, "rationale", req.Rationale)
	}
	for _, l := range g.links(req) {
		res.printf("link: %s %s\n", l.Type, r.ShortID(l.Target))
	}
	for _, b := range g.backlinks(req.ID) {
		res.printf("backlink: %s by %s\n", b.Type, r.ShortID(b.Source))
	}

	if in.has("--log") {
		res.printf("log:\n")
		for _, e := range req.Log {
			printEntry(res, r, req.ID, e)
		}
	}
	older := len(req.LogVersions()) - 1
	if in.has("--versions") {
		for _, v := range req.LogVersions() {
			if c, ok := req.ContentOf(v); ok && v != version {
				res.printf("version %s:\n", r.ShortVersion(req.ID, v))
				printContent(res, req, c)
			}
		}
	}
	// A state from a snapshot comes without its log and older versions.
	var hints []string
	if !in.has("--log") && !atSnapshot {
		hints = append(hints, plural(len(req.Log), "log entry", "log entries")+" (--log)")
	}
	if !in.has("--versions") && older > 0 && !atSnapshot {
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
	anchor, short, from := req.ID+":"+version, r.ShortAnchor(req.ID, version), ""
	if snapshot != nil {
		anchor, short, from = req.ID, r.ShortID(req.ID), snapshot.Dir
	}
	if n := viewAttachments(r, req, content, anchor, from); n != nil {
		res.json["notices"] = []repo.Finding{*n}
		res.printf("notice: %s\n", viewAttachments(r, req, content, short, from).Message)
	}
	return res, nil
}

func printEntry(res *result, r *repo.Repository, id string, e repo.Entry) {
	who := e.Author
	if e.Agent != "" {
		who += " via " + e.Agent
	}
	var entries []string
	if req := r.Lookup(id); req != nil {
		for _, other := range req.Log {
			entries = append(entries, other.ID)
		}
	}
	res.printf("  %s  %s  %s  %s\n", repo.MarkHash(e.ID, entries),
		r.ShortVersion(id, e.Version), e.Date.UTC().Format(repo.TextDate), who)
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
					r.ShortID(l.Target))
			}
		}
	}
}

func runDiff(ctx context.Context, in *invocation) (*result, error) {
	const form = "diff <anchor> <anchor> | diff <snapshot> [<snapshot>]"
	if err := in.wantArgs(1, 2, form); err != nil {
		return nil, err
	}
	r, errs, err := in.load(ctx)
	if err != nil {
		return nil, err
	}
	snapshots, err := comparesSnapshots(r, in.args)
	if err != nil {
		return nil, err
	}
	if snapshots {
		return in.diffSnapshots(ctx, repository{r, errs}, in.args)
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
				message: fmt.Sprintf("there is no content for version %s",
					r.ShortVersion(req.ID, version)), errors: errs}
		}
		ids = append(ids, req.ID)
		contents[i], anchors[i] = c, r.ShortAnchor(req.ID, version)
		key := []string{"from", "to"}[i]
		res.json[key] = map[string]any{"anchor": req.ID + ":" + version,
			"content": contentView(req, c)}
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
					res.printf("%s %s  %s  %s  %q\n", sign, a.Name, a.Type,
						repo.MarkOther(a.Hash), a.Description)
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

// comparesSnapshots tells the two forms of diff apart. Every argument is taken
// as a complete snapshot name or directory name first, then as an anchor, then
// as a shortened snapshot ID.
func comparesSnapshots(r *repo.Repository, args []string) (bool, error) {
	anchors, snapshots := 0, 0
	for _, a := range args {
		s, err := namedSnapshot(r, a)
		switch {
		case err != nil:
			return false, err
		case s != nil:
			snapshots++
		case strings.Contains(a, ":"):
			anchors++
		default:
			// Ambiguous and too short prefixes of requirements are anchors
			// too, so that they are reported as such.
			if _, err := r.ResolveID(a); !errors.Is(err, repo.ErrUnknown) && len(a) >= 4 {
				anchors++
			} else if _, err := findSnapshot(r, a); err == nil {
				snapshots++
			}
		}
	}
	switch {
	case anchors > 0 && (snapshots > 0 || len(args) == 1):
		return false, failf("diff compares two anchors, or a snapshot with another one " +
			"or with the current state")
	case anchors > 0:
		return false, nil
	}
	// An argument that is nothing at all is reported by the form it is meant for.
	return snapshots > 0 || len(args) == 1, nil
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
		head, err := git.Resolve(ctx, "HEAD")
		if err != nil {
			return nil, err
		}
		h, err := walkHistory(ctx, git, head, nil)
		if err != nil {
			return nil, err
		}
		historyErrs, historyNotices := historyFindings(ctx, git, h)
		// The working tree can be repaired while the commit is not.
		if len(errs)+len(historyErrs) == 0 && !h.Head.Ignored && !h.Head.Sound {
			if historyErrs, err = commitErrors(ctx, git, head); err != nil {
				return nil, err
			}
		}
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

// against reads the state anchors are compared with: a snapshot, a commit or a
// branch. The second result from the end is its ID.
func (in *invocation) against(ctx context.Context, git gitx.Repo, rev string, given bool) (
	*repo.Repository, []repo.Finding, string, error,
) {
	var s *repo.Snapshot
	var now repository
	if given {
		var err error
		if now.r, now.errs, err = in.load(ctx); err != nil {
			return nil, nil, "", err
		}
		if s, err = namedSnapshot(now.r, rev); err != nil {
			return nil, nil, "", err
		}
	}
	var commit string
	if s == nil {
		var err error
		if commit, err = git.Resolve(ctx, rev); err != nil {
			// A shortened ID of a snapshot comes after what Git knows.
			if !given {
				return nil, nil, "", err
			}
			if s, _ = findSnapshot(now.r, rev); s == nil {
				return nil, nil, "", err
			}
		}
	}
	if s != nil {
		then, err := in.at(ctx, now, s)
		return then.r, then.errs, s.ID, err
	}
	snap, err := git.Tree(ctx, commit, repo.Files...)
	if err != nil {
		return nil, nil, "", err
	}
	store, err := partner.Open(ctx, git)
	if err != nil {
		return nil, nil, "", err
	}
	r, errs, _, err := repo.Load(snap, store.Resolver(ctx))
	return r, errs, commit, err
}

// judge compares one anchor with a state. The second result is the form for text
// output.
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
		view, text, err := unknown(err)
		if err == nil {
			// The requirement exists, see 3aef482e-c619-402a-9b36-2bdc5b0af05d:
			// aeced08ea90ad76e141e6512677c672085e137fe380e2b5dd4152542ac993762.
			view.Current, view.Status = req.Anchor(), req.Status
		}
		return view, text, err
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
	const form = "outdated [--against <snapshot, commit or branch>] <anchor>..."
	if err := in.wantArgs(1, -1, form); err != nil {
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
	r, errs, compared, err := in.against(ctx, git, rev, ok)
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
	res.json["compared-with"] = compared
	res.json["current"] = current
	res.json["outdated"] = list
	return res, nil
}
