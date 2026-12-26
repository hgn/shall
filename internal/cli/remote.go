package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hgn/shall/internal/partner"
	"github.com/hgn/shall/internal/repo"
)

type remoteView struct {
	repo.Remote
	Newest string `json:"newest,omitempty"`
}

func remoteViews(ctx context.Context, store *partner.Store, remotes []repo.Remote) []remoteView {
	out := []remoteView{}
	for _, r := range remotes {
		out = append(out, remoteView{r, store.Newest(ctx, r.URL)})
	}
	return out
}

func runRemote(ctx context.Context, in *invocation) (*result, error) {
	const form = "remote [add <name> <url> | remove <name> | " +
		"update <name> [<commit>] [--accept-rewritten]]"
	accept := in.has("--accept-rewritten")
	if len(in.args) == 0 {
		for name := range in.flags {
			if name != "--json" {
				return nil, failf("shall remote without an action takes no options")
			}
		}
		git, err := root(ctx, in.env)
		if err != nil {
			return nil, err
		}
		store, err := partner.Open(ctx, git)
		if err != nil {
			return nil, err
		}
		r, errs, err := in.load(ctx)
		if err != nil {
			return nil, err
		}
		in.concern(errs)
		res := newResult()
		views := remoteViews(ctx, store, r.Config.Remotes)
		res.json["remotes"] = views
		for _, v := range views {
			copy := store.Repo(v.URL)
			commit := markCommit(ctx, copy, v.Commit)
			res.printf("%s  %s  %s", v.Name, v.URL, commit)
			if v.Newest != "" && v.Newest != v.Commit {
				res.printf("  newer fetched: %s",
					markCommit(ctx, copy, v.Newest))
			}
			res.printf("\n")
		}
		return res, nil
	}

	action := in.args[0]
	if len(in.args) < 2 || (action == "add" && len(in.args) != 3) ||
		(action == "remove" && len(in.args) != 2) || (action == "update" && len(in.args) > 3) ||
		!slices.Contains([]string{"add", "remove", "update"}, action) {
		return nil, failf("usage: shall %s", form)
	}
	if accept && action != "update" {
		return nil, failf("--accept-rewritten belongs to remote update")
	}
	name := in.args[1]
	if !repo.ValidName(name) {
		return nil, failf("invalid partner name %q", name)
	}
	message, err := in.message(false)
	if err != nil {
		return nil, err
	}
	var store *partner.Store
	var accepted func() error
	o, err := in.write(ctx, message, func(m *mutation) error {
		store = m.partners
		cfg := m.repo.Config
		cfg.Remotes = slices.Clone(cfg.Remotes)
		i := slices.IndexFunc(cfg.Remotes, func(r repo.Remote) bool { return r.Name == name })
		switch action {
		case "remove":
			if i < 0 {
				return notDeclared("partner", name)
			}
			removed := cfg.Remotes[i]
			cfg.Remotes = slices.Delete(cfg.Remotes, i, i+1)
			if err := m.stillNeeded(ctx, removed, cfg.Remotes); err != nil {
				return err
			}
			m.refusal = "cannot remove the partner, links still need it"
		case "add":
			url, err := repo.Normalize(in.args[2])
			if err != nil || url == "" || strings.HasPrefix(url, "-") {
				return failf("%q is not an address", in.args[2])
			}
			// The address is stored for every copy. Relative paths are relative
			// to the top of the repository, which only works from there.
			if !strings.Contains(url, ":") && !filepath.IsAbs(url) && in.env.Dir != m.git.Dir {
				return failf("give a relative path from %s, the top of the repository", m.git.Dir)
			}
			if i >= 0 {
				if cfg.Remotes[i].URL == url {
					return nil
				}
				return failf("there is a partner %q already, with %s", name, cfg.Remotes[i].URL)
			}
			incoming, rewritten, err := m.partners.Fetch(ctx, url)
			if err != nil {
				return failf("fetch the partner: %v", err)
			}
			// Nothing is recorded yet that a rewritten history could contradict.
			if rewritten {
				accepted = func() error { return m.partners.Accept(ctx, url, incoming) }
			}
			remote := repo.Remote{Name: name, URL: url, Commit: incoming}
			m.partners.FetchAll(ctx, []repo.Remote{remote})
			cfg.Remotes = append(cfg.Remotes, remote)
		case "update":
			if i < 0 {
				return failf("there is no partner %q", name)
			}
			commit, err := m.moveTo(ctx, cfg.Remotes[i], in.args[2:], accept, &accepted)
			if err != nil || commit == cfg.Remotes[i].Commit {
				return err
			}
			cfg.Remotes[i].Commit = commit
			m.partners.FetchAll(ctx, []repo.Remote{cfg.Remotes[i]})
		}
		m.files[repo.ConfigFile] = repo.EncodeConfig(&cfg)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if accepted != nil {
		if err := accepted(); err != nil {
			return nil, err
		}
	}
	in.nothingToDo(o)
	res := newResult()
	res.remind = true
	res.json["commit"] = commitValue(o.commit)
	res.json["remotes"] = remoteViews(ctx, store, o.repo.Config.Remotes)
	addNotices(res, o.repo, o.notices)
	return res, nil
}

// stillNeeded refuses to remove a partner while a partner is missing and it
// cannot be told whether links need the removed one. The checks of the result
// cannot, they pass over unknown targets then.
func (m *mutation) stillNeeded(ctx context.Context, removed repo.Remote,
	remaining []repo.Remote) error {

	resolve := m.partners.Resolver(ctx)
	gone := resolve(&repo.Config{Remotes: []repo.Remote{removed}})
	kept := resolve(&repo.Config{Remotes: remaining})
	if len(gone.Errors)+len(kept.Errors) == 0 {
		return nil // the checks of the result find every link that needs it
	}
	var findings []repo.Finding
	for _, id := range m.repo.IDs() {
		for _, l := range m.repo.Requirements[id].Links {
			if m.repo.Requirements[l.Target] != nil || kept.Foreign[l.Target] != nil {
				continue
			}
			what := "needs the partner"
			switch {
			case gone.Foreign[l.Target] != nil:
			case len(gone.Errors) > 0:
				what = "may need the partner, its target cannot be determined"
			default:
				continue // fetched as a whole, and it does not have the target
			}
			findings = append(findings, repo.NewFinding("link-target", fmt.Sprintf("%s %s %s %s",
				m.repo.ShortID(id), l.Type, m.repo.ShortID(l.Target), what), id))
		}
	}
	if len(findings) == 0 {
		return nil
	}
	return &failure{message: fmt.Sprintf("cannot remove the partner %q, links may still need it "+
		"(fetch the missing partners with shall sync, or remove the links with shall unlink)",
		removed.Name), errors: findings}
}

// moveTo returns the commit a partner is to be moved to: the given one or the
// newest.
func (m *mutation) moveTo(ctx context.Context, r repo.Remote, given []string, accept bool,
	accepted *func() error) (string, error) {

	incoming, rewritten, err := m.partners.Fetch(ctx, r.URL)
	if err != nil {
		return "", failf("fetch the partner: %v", err)
	}
	m.partners.FetchAll(ctx, []repo.Remote{r}) // makes sure of the recorded commit
	copy := m.partners.Repo(r.URL)
	var commit string
	if len(given) == 1 {
		if len(given[0]) < 4 {
			return "", failf("commit %q is too short", given[0])
		}
		if commit, err = copy.Resolve(ctx, given[0]); err != nil {
			return "", err
		}
	} else {
		if rewritten && !accept {
			return "", failf("the history of %q was rewritten, --accept-rewritten takes over "+
				"the new one", r.Name)
		}
		commit = m.partners.Newest(ctx, r.URL)
		if accept {
			commit = incoming
		}
	}
	if !accept {
		related := false
		for _, pair := range [][2]string{{r.Commit, commit}, {commit, r.Commit}} {
			ok, err := copy.IsAncestor(ctx, pair[0], pair[1])
			if err != nil {
				return "", failf("compare with the recorded commit: %v", err)
			}
			related = related || ok
		}
		if !related {
			return "", failf("%s is neither before nor after the recorded commit, "+
				"--accept-rewritten takes it anyway", markCommit(ctx, copy, commit))
		}
	} else if rewritten {
		*accepted = func() error { return m.partners.Accept(ctx, r.URL, incoming) }
	}
	return commit, nil
}
