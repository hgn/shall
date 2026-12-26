package cli

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"shall/internal/repo"
)

// ended reports whether a requirement no longer applies.
func ended(req *repo.Requirement) bool {
	return req.Status == "rejected" || req.Status == "retired"
}

// byGroup orders each group before its subgroups and those without a group
// last, then by ID.
func byGroup(a, b *repo.Requirement) int {
	none := func(req *repo.Requirement) int {
		if len(req.Group) == 0 {
			return 1
		}
		return 0
	}
	return cmp.Or(cmp.Compare(none(a), none(b)), slices.Compare(a.Group, b.Group),
		strings.Compare(a.ID, b.ID))
}

func runList(ctx context.Context, in *invocation) (*result, error) {
	const form = "list [--filter <expr>] [--group <group>] [--labels <labels>] [--all] [--full]"
	if err := in.wantArgs(0, 0, form); err != nil {
		return nil, err
	}
	var where *filter
	if expression, ok := in.flag("--filter"); ok {
		var err error
		if where, err = newFilter(expression); err != nil {
			return nil, err
		}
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

	g := newGraph(r)
	var matching []*repo.Requirement
	var ids []string // of all that the output says something about
	left := 0
	for _, id := range r.IDs() {
		req := r.Requirements[id]
		if len(req.Group) < len(group) || !slices.Equal(req.Group[:len(group)], group) ||
			slices.ContainsFunc(labels, func(l string) bool {
				return !slices.Contains(req.Labels, l)
			}) {
			continue
		}
		if where != nil {
			ok, err := where.match(ctx, g, req)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
		}
		ids = append(ids, id)
		if ended(req) && !in.has("--all") {
			left++
			continue
		}
		matching = append(matching, req)
	}
	slices.SortFunc(matching, byGroup)

	res := newResult()
	list := []map[string]any{}
	rows := [][]string{{"ID", "STATUS", "GROUP", "LABELS", "MODIFIED", "TEXT"}}
	for _, req := range matching {
		list = append(list, requirementObject(r, req, req.Version(), req.Content,
			shape{list: true, full: in.has("--full"), graph: g}))
		rows = append(rows, []string{
			r.ShortAnchor(req.ID, req.Version()), oneLine(req.Status),
			oneLine(repo.JoinGroup(req.Group)), oneLine(strings.Join(req.Labels, ",")),
			modified(req, repo.TextDate), oneLine(req.Text()),
		})
	}
	// A requirement that cannot be read at all is left out, which has to be said.
	for _, f := range errs {
		for _, id := range f.IDs {
			if r.Requirements[id] == nil {
				ids = append(ids, id)
			}
		}
	}
	in.concern(errs, ids...)
	res.json["requirements"] = list
	res.json["ended"] = left
	total := tableWidth
	if in.env.Width > 0 {
		total = in.env.Width
	}
	// The columns are aligned for the short forms of the whole output.
	var texts []string
	for _, row := range rows {
		texts = append(texts, row[0])
	}
	for _, f := range in.warnings {
		texts = append(texts, f.Message, findingText(f, in.ids))
	}
	res.printf("%s%s\n", table(rows, total, repo.Expander(texts...)),
		plural(len(matching), "requirement", "requirements"))
	return res, nil
}
