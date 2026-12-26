package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/hgn/shall/internal/partner"
	"github.com/hgn/shall/internal/repo"
)

// snapshotView is a snapshot as output: meta.toml without refs, and the number
// of requirements.
type snapshotView struct {
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	Description  string        `json:"description,omitempty"`
	Date         string        `json:"date"`
	Author       string        `json:"author"`
	Agent        string        `json:"agent,omitempty"`
	Remotes      []repo.Remote `json:"remotes,omitempty"`
	Requirements int           `json:"requirements"`
}

func viewSnapshot(s *repo.Snapshot) snapshotView {
	return snapshotView{ID: s.ID, Name: s.Name, Description: s.Description,
		Date: s.Date.UTC().Format(repo.DateFormat), Author: s.Author, Agent: s.Agent,
		Remotes: s.Remotes, Requirements: len(s.Lines)}
}

// namedSnapshot returns the snapshot with this complete name or directory name,
// nil if there is none.
func namedSnapshot(r *repo.Repository, arg string) (*repo.Snapshot, error) {
	var found []*repo.Snapshot
	for _, s := range r.Snapshots {
		if s.Name == arg {
			found = append(found, s)
		}
	}
	if len(found) > 1 {
		return nil, ambiguousSnapshot("name", arg, found)
	}
	if len(found) == 1 {
		return found[0], nil
	}
	if i := slices.IndexFunc(r.Snapshots, func(s *repo.Snapshot) bool {
		return s.Dir == arg
	}); i >= 0 {
		return r.Snapshots[i], nil
	}
	return nil, nil
}

func ambiguousSnapshot(what, arg string, found []*repo.Snapshot) error {
	var lines []string
	for _, s := range found {
		lines = append(lines, fmt.Sprintf("%s  %s  %s", s.Dir, s.Name,
			s.Date.UTC().Format(repo.TextDate)))
	}
	slices.Sort(lines)
	return failf("ambiguous snapshot %s %q, it matches:\n  %s", what, arg,
		strings.Join(lines, "\n  "))
}

// findSnapshot resolves <snapshot>: a name, a directory name or an ID, which may
// be shortened.
func findSnapshot(r *repo.Repository, arg string) (*repo.Snapshot, error) {
	if s, err := namedSnapshot(r, arg); s != nil || err != nil {
		return s, err
	}
	var found []*repo.Snapshot
	if len(arg) >= 4 {
		for _, s := range r.Snapshots {
			if strings.HasPrefix(s.ID, arg) {
				found = append(found, s)
			}
		}
	}
	switch len(found) {
	case 0:
		return nil, failf("unknown snapshot %q (see shall snapshot)", arg)
	case 1:
		return found[0], nil
	}
	return nil, ambiguousSnapshot("ID", arg, found)
}

// repository is the working tree of a reading command, with its errors.
type repository struct {
	r    *repo.Repository
	errs []repo.Finding
}

// at returns the state a snapshot froze. Its errors are those of the files,
// with the partners missing at the snapshot instead of those missing today.
func (in *invocation) at(ctx context.Context, now repository, s *repo.Snapshot) (
	repository, error,
) {
	git, err := root(ctx, in.env)
	if err != nil {
		return repository{}, err
	}
	store, err := partner.Open(ctx, git)
	if err != nil {
		return repository{}, err
	}
	then, missing := now.r.At(s, store.Resolver(ctx))
	stop, _ := blocking(now.errs)
	return repository{then, append(stop, missing...)}, nil
}

func runSnapshot(ctx context.Context, in *invocation) (*result, error) {
	const form = "snapshot [new --name <name> [--description <text>]]"
	if len(in.args) > 0 {
		if len(in.args) != 1 || in.args[0] != "new" {
			return nil, failf("usage: shall %s", form)
		}
		return in.newSnapshot(ctx)
	}
	for name := range in.flags {
		if name != "--json" {
			return nil, failf("shall snapshot without new takes no options")
		}
	}
	r, errs, err := in.load(ctx)
	if err != nil {
		return nil, err
	}
	in.concern(errs)
	res := newResult()
	views, rows := snapshotRows(r)
	res.json["snapshots"] = views
	total := tableWidth
	if in.env.Width > 0 {
		total = in.env.Width
	}
	res.printf("%s%s\n", table(rows, total, repo.Expander()),
		plural(len(views), "snapshot", "snapshots"))
	return res, nil
}

func snapshotRows(r *repo.Repository) ([]snapshotView, [][]string) {
	views := []snapshotView{}
	rows := [][]string{{"SNAPSHOT", "NAME", "DATE", "REQUIREMENTS", "DESCRIPTION"}}
	for _, s := range r.Snapshots {
		views = append(views, viewSnapshot(s))
		rows = append(rows, []string{s.Dir, s.Name, s.Date.UTC().Format(repo.TextDate),
			strconv.Itoa(len(s.Lines)), oneLine(s.Description)})
	}
	return views, rows
}

func (in *invocation) newSnapshot(ctx context.Context) (*result, error) {
	raw, ok := in.flag("--name")
	if !ok {
		return nil, failf("--name <name> is required")
	}
	name, err := in.normalized("--name", raw)
	if err != nil {
		return nil, err
	}
	if !repo.ValidSnapshotName(name) {
		return nil, failf("invalid snapshot name %q, use lowercase letters and digits, "+
			"separated by . or -", name)
	}
	description := ""
	if raw, ok := in.flag("--description"); ok {
		if description, err = in.normalized("--description", raw); err != nil {
			return nil, err
		}
		if description == "" {
			return nil, failf("the description must not be empty")
		}
	}
	message, err := in.message(false)
	if err != nil {
		return nil, err
	}
	var s *repo.Snapshot
	o, err := in.write(ctx, message, func(m *mutation) error {
		if slices.ContainsFunc(m.repo.Snapshots, func(o *repo.Snapshot) bool {
			return o.Name == name
		}) {
			return failf("there is a snapshot named %q already", name)
		}
		refs := m.repo.EncodeRefs()
		s = &repo.Snapshot{Name: name, Description: description, Date: m.date,
			Author: m.author, Agent: m.agent, Remotes: m.repo.Config.Remotes}
		files, err := s.Seal(refs)
		if err != nil {
			return err
		}
		for p, data := range files {
			if _, taken := m.snap[p]; taken {
				return errors.New("the directory of the snapshot is in use, try again")
			}
			m.files[p] = data
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	res := newResult()
	res.remind = true
	res.json["commit"] = commitValue(o.commit)
	res.json["snapshot"] = viewSnapshot(s)
	res.printf("%s  %s\n", s.Dir, s.Name)
	addNotices(res, o.repo, o.notices)
	return res, nil
}

// changedView is one requirement that differs between two states.
type changedView struct {
	ID     string   `json:"id"`
	From   string   `json:"from"`
	To     string   `json:"to"`
	Fields []string `json:"fields"`
}

type affectedView struct {
	ID    string     `json:"id"`
	Links []linkView `json:"links"`
}

// diffSnapshots compares a snapshot with a later one, or with the current state
// if args names only one.
func (in *invocation) diffSnapshots(ctx context.Context, now repository, args []string) (
	*result, error,
) {
	var states [2]repository
	var ids [2]any
	states[1] = now
	for i, arg := range args {
		s, err := findSnapshot(now.r, arg)
		if err != nil {
			return nil, err
		}
		if states[i], err = in.at(ctx, now, s); err != nil {
			return nil, err
		}
		ids[i] = s.ID
	}
	before, after := states[0].r, states[1].r

	added, missed := []string{}, []string{}
	changed := []changedView{}
	affected := []affectedView{}
	causes := repo.Affected(before, after)
	all := slices.Concat(before.IDs(), after.IDs())
	slices.Sort(all)

	res := newResult()
	var listed []string
	line := func(what, id, detail string) {
		listed = append(listed, id)
		res.printf("%-8s  %s  %s\n", what, after.ShortID(id), detail)
	}
	for _, id := range slices.Compact(all) {
		a, b := before.Requirements[id], after.Requirements[id]
		switch {
		case a == nil:
			added = append(added, id)
			line("new", id, shortText(b))
		case b == nil:
			missed = append(missed, id)
			line("missing", id, shortText(a))
		default:
			from, to := a.Version(), b.Version()
			fields := now.r.Config.Differences(a, b)
			if from != to || len(fields) > 0 {
				changed = append(changed, changedView{id, from, to, fields})
				// The versions of the JSON tell it, text has to say it.
				what := fields
				if from != to {
					what = append([]string{"content"}, fields...)
				}
				line("changed", id, "("+strings.Join(what, ", ")+")  "+shortText(b))
			}
		}
		if links := causes[id]; len(links) > 0 {
			v := affectedView{ID: id, Links: []linkView{}}
			for _, l := range links {
				v.Links = append(v.Links, linkView{Type: l.Type, Target: l.Target})
			}
			affected = append(affected, v)
			line("affected", id, linkText(after, links))
		}
	}
	if len(listed) == 0 {
		res.printf("no differences\n")
	}
	res.json["from"], res.json["to"] = ids[0], ids[1]
	res.json["new"], res.json["missing"] = added, missed
	res.json["changed"], res.json["affected"] = changed, affected

	// A partner missing on either side matters, the same one only once.
	errs := states[1].errs
	seen := map[string]bool{}
	for _, f := range errs {
		seen[f.Message] = true
	}
	for _, f := range states[0].errs {
		if !seen[f.Message] {
			errs = append(errs, f)
		}
	}
	in.concern(errs, listed...)
	return res, nil
}

// shortText is the start of the text.
func shortText(req *repo.Requirement) string { return fit(oneLine(req.Text()), 60) }

// declaredOr returns the names declared today together with those the listed
// state uses: declarations are not part of a snapshot.
func declaredOr(declared []string, used map[string]bool) []string {
	return slices.Concat(declared, slices.Collect(maps.Keys(used)))
}
