package cli

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"github.com/hgn/shall/internal/repo"
)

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

// selection is what the options of list and graph choose.
type selection struct {
	r        *repo.Repository
	errs     []repo.Finding
	matching []*repo.Requirement // in the order of list
	// ids names all requirements that the output says something about, for
	// their errors.
	ids      []string
	left     int // ended ones that are left out
	snapshot bool
}

// selectRequirements applies --filter, --group, --labels, --snapshot and --all,
// which mean the same for list and graph, see
// kqzpjxkwtjhxxwjm:a779c1fdacb168354ec7c5f868de91a065aa5140ab4df74231dd402ca9821707.
func (in *invocation) selectRequirements(ctx context.Context) (selection, error) {
	var none selection
	var where *filter
	if expression, ok := in.flag("--filter"); ok {
		var err error
		if where, err = newFilter(expression); err != nil {
			return none, err
		}
	}
	r, errs, err := in.load(ctx)
	if err != nil {
		return none, err
	}
	at, atSnapshot := in.flag("--snapshot")
	if atSnapshot {
		s, err := findSnapshot(r, at)
		if err != nil {
			return none, err
		}
		then, err := in.at(ctx, repository{r, errs}, s)
		if err != nil {
			return none, err
		}
		r, errs = then.r, then.errs
	}
	var group []string
	if g, ok := in.flag("--group"); ok {
		group = strings.Split(g, ":")
		if !r.Config.HasGroup(group) {
			return none, failf("group %q is not declared", g)
		}
	}
	var labels []string
	if l, ok := in.flag("--labels"); ok {
		for _, label := range strings.Split(l, ",") {
			label = strings.TrimSpace(label)
			if !slices.Contains(r.Config.Labels, label) {
				return none, failf("label %q is not declared", label)
			}
			// See rvzhhkjyqvnvwpqp:
			// 25e5dad0276a98b03901e74954d41fa7827d88b14918aabf5388ccc70d8b436f.
			if slices.Contains(labels, label) {
				return none, failf("label %q is given twice", label)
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
				return none, err
			}
			if !ok {
				continue
			}
		}
		ids = append(ids, id)
		if req.Ended() && !in.has("--all") {
			left++
			continue
		}
		matching = append(matching, req)
	}
	slices.SortFunc(matching, byGroup)

	// A requirement that cannot be read at all is left out, which has to be said.
	for _, f := range errs {
		for _, id := range f.IDs {
			if r.Requirements[id] == nil {
				ids = append(ids, id)
			}
		}
	}
	// So is one that the filters may only drop because of the damage, see
	// yjvwjkypxzzrnzpq:
	// b283f042ad8c231684c6632946762cd4b36d584ec40d569370329ff7c6265915.
	for _, f := range errs {
		for _, id := range f.IDs {
			if f.Code == "format" && strings.HasPrefix(f.Message, repo.RequirementPath(id)) {
				ids = append(ids, id)
			}
		}
	}
	return selection{r: r, errs: errs, matching: matching, ids: ids, left: left,
		snapshot: atSnapshot}, nil
}

func runList(ctx context.Context, in *invocation) (*result, error) {
	const form = "list [--filter <expr>] [--group <group>] [--labels <labels>] [--snapshot <snapshot>]" +
		" [--all] [--full]"
	if err := in.wantArgs(0, 0, form); err != nil {
		return nil, err
	}
	s, err := in.selectRequirements(ctx)
	if err != nil {
		return nil, err
	}
	r, matching, left, atSnapshot := s.r, s.matching, s.left, s.snapshot
	in.concern(s.errs, s.ids...)
	g := newGraph(r)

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
	var snapshots [][]string
	_, filtered := in.flag("--filter")
	_, grouped := in.flag("--group")
	_, labelled := in.flag("--labels")
	if in.has("--all") && !atSnapshot && !filtered && !grouped && !labelled {
		res.json["snapshots"], snapshots = snapshotRows(r)
	}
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
	if snapshots != nil {
		res.printf("\n%s%s\n", table(snapshots, total, repo.Expander()),
			plural(len(snapshots)-1, "snapshot", "snapshots"))
	}
	return res, nil
}
