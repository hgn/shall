package cli

import (
	"context"
	_ "embed"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/hgn/shall/internal/repo"
)

// primeText is the part of "shall prime" that is the same for every repository.
//
//go:embed prime.txt
var primeText string

// runPrime prints the introduction for agents. It is made to be run by a hook
// at the start of a session, so no state of the repository makes it fail.
func runPrime(ctx context.Context, in *invocation) (*result, error) {
	if in.has("--json") {
		return nil, failf("shall prime prints text only")
	}
	if err := in.wantArgs(0, 0, "prime"); err != nil {
		return nil, err
	}
	res := newResult()
	res.printf("%s\n", primeText)
	git, err := root(ctx, in.env)
	if err != nil {
		res.printf("There is no Shall repository here.\n")
		return res, nil
	}
	res.printf("THIS REPOSITORY\n")
	r, errs, _, err := loadWorktree(ctx, git, true, true)
	// A partner that has not been fetched does not stop any work.
	if stop, _ := blocking(errs); err != nil || len(stop) > 0 {
		res.printf("  The repository is invalid, run shall check --json to see why.\n")
		return res, nil
	}
	primeRepository(res, r)
	return res, nil
}

// primeRepository prints what differs from one repository to the next.
func primeRepository(res *result, r *repo.Repository) {
	list := func(name string, values []string) {
		if len(values) == 0 {
			values = []string{"none"}
		}
		res.printf("  %-8s %s\n", name, strings.Join(values, ", "))
	}
	var groups, fields []string
	for _, g := range r.Config.Groups {
		groups = append(groups, repo.JoinGroup(g))
	}
	// A retired field cannot be set, so there is nothing to tell about it.
	for _, name := range slices.Sorted(maps.Keys(r.Config.Fields)) {
		f := r.Config.Fields[name]
		if f.Retired {
			continue
		}
		value := fmt.Sprint(f.Default)
		if s, ok := f.Default.(string); ok {
			value = strconv.Quote(s)
		}
		content := ""
		if f.Content {
			content = ", content"
		}
		fields = append(fields, fmt.Sprintf("%s (%s, default %s%s)", name, f.Type, value, content))
	}
	list("groups", groups)
	list("labels", r.Config.Labels)
	list("fields", fields)

	count := map[string]int{}
	for _, req := range r.Requirements {
		count[req.Status]++
	}
	res.printf("  %s", plural(len(r.Requirements), "requirement", "requirements"))
	if len(r.Requirements) > 0 {
		var parts []string
		for _, s := range repo.Statuses {
			parts = append(parts, fmt.Sprintf("%d %s", count[s], s))
		}
		res.printf(": %s", strings.Join(parts, ", "))
	}
	res.printf(". %s. ", plural(len(r.Snapshots), "snapshot", "snapshots"))

	own, theirs := 0, 0
	for _, t := range r.Terms {
		if t.Active() {
			own++
		}
	}
	for _, g := range r.PartnerTerms {
		for _, t := range g.Terms {
			if t.Active() {
				theirs++
			}
		}
	}
	res.printf("%s", plural(own, "term", "terms"))
	if theirs > 0 {
		res.printf(", %s of partners", plural(theirs, "term", "terms"))
	}
	res.printf(".\n")
}
