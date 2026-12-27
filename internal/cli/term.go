package cli

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/hgn/shall/internal/repo"
)

// termObject is a term in JSON output.
func termObject(t *repo.Term, partner string, log bool) map[string]any {
	o := map[string]any{"term": t.Term, "status": t.Status, "description": t.Description,
		"modified": t.Modified().UTC().Format(repo.DateFormat)}
	if t.Abbreviation != "" {
		o["abbreviation"] = t.Abbreviation
	}
	if partner != "" {
		o["partner"] = partner
	}
	if !log {
		return o
	}
	entries := []map[string]any{}
	for _, e := range t.Log {
		entry := map[string]any{"date": e.Date.UTC().Format(repo.DateFormat), "author": e.Author,
			"message": e.Message, "term": e.Term, "status": e.Status,
			"description": e.Description}
		if e.Agent != "" {
			entry["agent"] = e.Agent
		}
		if e.Abbreviation != "" {
			entry["abbreviation"] = e.Abbreviation
		}
		entries = append(entries, entry)
	}
	o["log"] = entries
	return o
}

// shownTerm is a term of the output with where it comes from.
type shownTerm struct {
	term    *repo.Term
	partner string // empty for an own one
}

const (
	termAddForm    = "term add <term> --description <text> [--abbreviation <text>] -m <message>"
	termModifyForm = "term modify <term> [--description <text>] [--abbreviation <text>] " +
		"-m <message>"
	termRemoveForm = "term remove <term> -m <message>"
)

// termActions names the options of each form of shall term.
var termActions = map[string][]string{
	"":       {"--all"},
	"show":   {"--log"},
	"add":    {"--description", "--abbreviation", "-m"},
	"modify": {"--description", "--abbreviation", "-m"},
	"remove": {"-m"},
}

func runTerm(ctx context.Context, in *invocation) (*result, error) {
	action := ""
	if len(in.args) > 0 {
		action = in.args[0]
	}
	options, ok := termActions[action]
	if !ok || action == "" && len(in.args) > 0 {
		return nil, failf("unknown action %q, use show, add, modify or remove", action)
	}
	for _, name := range slices.Sorted(maps.Keys(in.flags)) {
		if name != "--json" && !slices.Contains(options, name) {
			return nil, failf("%s is not an option of shall %s", name,
				joined("term", action))
		}
	}
	switch action {
	case "":
		return in.listTerms(ctx)
	case "show":
		return in.showTerm(ctx)
	}
	return in.changeTerm(ctx, action)
}

func joined(command, action string) string {
	if action == "" {
		return command
	}
	return command + " " + action
}

// termTable prints terms as a table, see nkvqtstywwkngyjx:
// bf9b3b3208cca005b5982eb5b9a1d29eb471826d93fdf07306be77d04a2365a1.
func (in *invocation) termTable(res *result, shown []shownTerm) {
	status := in.has("--all")
	partners := slices.ContainsFunc(shown, func(s shownTerm) bool { return s.partner != "" })
	row := func(term, abbreviation, state, partner, description string) []string {
		out := []string{term, abbreviation}
		if status {
			out = append(out, state)
		}
		if partners {
			out = append(out, partner)
		}
		return append(out, description)
	}
	rows := [][]string{row("TERM", "ABBREVIATION", "STATUS", "PARTNER", "DESCRIPTION")}
	for _, s := range shown {
		rows = append(rows, row(oneLine(s.term.Term), oneLine(s.term.Abbreviation), s.term.Status,
			oneLine(s.partner), oneLine(s.term.Description)))
	}
	total := tableWidth
	if in.env.Width > 0 {
		total = in.env.Width
	}
	res.printf("%s%s\n", table(rows, total, repo.Expander()), plural(len(shown), "term", "terms"))
}

// listTerms lists the own terms first, then those of the partners, see
// mttpmgjzrrgryqyn:
// a0472b147040cdb4d197e6794495e16b9d00ec3da5a67b55eb24a164766c7353.
func (in *invocation) listTerms(ctx context.Context) (*result, error) {
	r, errs, err := in.loadFiles(ctx, true)
	if err != nil {
		return nil, err
	}
	var shown []shownTerm
	removed := 0
	add := func(partner string, terms []*repo.Term) {
		for _, t := range terms {
			if !t.Complete() {
				continue // damaged, which is reported
			}
			if !t.Active() && !in.has("--all") {
				removed++
				continue
			}
			shown = append(shown, shownTerm{t, partner})
		}
	}
	add("", r.SortedTerms())
	for _, g := range r.PartnerTerms {
		add(g.Partner, g.Terms)
	}
	var own []string
	list := []map[string]any{}
	for _, s := range shown {
		if s.partner == "" {
			own = append(own, s.term.Term)
		}
		list = append(list, termObject(s.term, s.partner, false))
	}
	all := func(string) bool { return true }
	in.concernTerms(r, errs, own, all)
	in.warnings = append(in.warnings, partnerTermErrors(r, shown, all)...)
	res := newResult()
	res.json["terms"] = list
	res.json["removed"] = removed
	in.termTable(res, shown)
	return res, nil
}

// partnerTermErrors is concernTerms for the terms of partners: the errors of
// those that are output and of the damaged ones that hidden accepts. See
// yjvwjkypxzzrnzpq:
// b283f042ad8c231684c6632946762cd4b36d584ec40d569370329ff7c6265915.
func partnerTermErrors(r *repo.Repository, shown []shownTerm,
	hidden func(term string) bool) []repo.Finding {

	var out []repo.Finding
	for _, g := range r.PartnerTerms {
		concerns := func(name string) bool {
			t := repo.FindTerm(g.Terms, name)
			if t != nil && slices.ContainsFunc(shown, func(s shownTerm) bool {
				return s.term == t && t.Complete()
			}) {
				return true
			}
			damaged := t == nil || !t.Sound() || !t.Complete()
			return damaged && hidden(name)
		}
		for _, f := range g.Errors {
			if len(f.Terms) == 0 || slices.ContainsFunc(f.Terms, concerns) {
				f.Message = fmt.Sprintf("partner %q: %s", g.Partner, f.Message)
				out = append(out, f)
			}
		}
	}
	return out
}

// findTerms returns every match of a name, the own term first.
func findTerms(r *repo.Repository, name string) []shownTerm {
	var out []shownTerm
	if t := repo.FindTerm(r.SortedTerms(), name); t != nil {
		out = append(out, shownTerm{term: t})
	}
	for _, g := range r.PartnerTerms {
		if t := repo.FindTerm(g.Terms, name); t != nil {
			out = append(out, shownTerm{t, g.Partner})
		}
	}
	return out
}

func unknownTerm(name string, errs []repo.Finding) error {
	return &failure{message: fmt.Sprintf("there is no term %q (see shall term --all)", name),
		errors: errs}
}

func (in *invocation) showTerm(ctx context.Context) (*result, error) {
	if err := in.wantArgs(2, 2, "term show <term> [--log]"); err != nil {
		return nil, err
	}
	name, err := in.normalized("term", in.args[1])
	if err != nil {
		return nil, err
	}
	r, errs, err := in.loadFiles(ctx, true)
	if err != nil {
		return nil, err
	}
	named := func(t string) bool { return repo.Fold(t) == repo.Fold(name) }
	shown := findTerms(r, name)
	if len(shown) == 0 {
		return nil, unknownTerm(name, append(errs, partnerTermErrors(r, nil, named)...))
	}
	res := newResult()
	list := []map[string]any{}
	var own []string
	for i, s := range shown {
		t := s.term
		if s.partner == "" {
			own = append(own, t.Term)
		}
		if !t.Complete() {
			continue // damaged, which is reported
		}
		list = append(list, termObject(t, s.partner, in.has("--log")))
		if i > 0 && len(list) > 1 {
			res.printf("\n")
		}
		printTerm(res, s)
		if !in.has("--log") {
			continue
		}
		res.printf("log:\n")
		for _, e := range t.Log {
			res.printf("  %s  %s  %s\n      %s  %s", e.Date.UTC().Format(repo.TextDate),
				oneLine(e.Author), oneLine(e.Message), e.Status, oneLine(e.Term))
			if e.Abbreviation != "" {
				res.printf(" (%s)", oneLine(e.Abbreviation))
			}
			res.printf(": %s\n", oneLine(e.Description))
		}
	}
	in.concernTerms(r, errs, own, named)
	in.warnings = append(in.warnings, partnerTermErrors(r, shown, named)...)
	res.json["terms"] = list
	return res, nil
}

func printTerm(res *result, s shownTerm) {
	line := func(name, value string) {
		if value != "" {
			res.printf("%-13s %s\n", name+":", oneLine(value))
		}
	}
	line("term", s.term.Term)
	line("abbreviation", s.term.Abbreviation)
	line("status", s.term.Status)
	line("partner", s.partner)
	line("modified", s.term.Modified().UTC().Format(repo.TextDate))
	line("description", s.term.Description)
}

// termValue reads and checks one value of a term. An empty one is left to the
// caller if empty is set.
func (in *invocation) termValue(what, raw string, empty bool,
	check func(string) error) (string, error) {

	v, err := in.normalized(what, raw)
	if err != nil || v == "" && empty {
		return v, err
	}
	if err := check(v); err != nil {
		return "", failf("%v", err)
	}
	return v, nil
}

// changeTerm is add, modify and remove. Each adds one entry to the log, or
// none if nothing changes, see xkyzqjxskzgzjzkt:
// 322e63ee1c4256cd06566ae070403f1749ef6ae5150d5d4cd442a4815fb345fc.
func (in *invocation) changeTerm(ctx context.Context, action string) (*result, error) {
	form := map[string]string{"add": termAddForm, "modify": termModifyForm,
		"remove": termRemoveForm}[action]
	if err := in.wantArgs(2, 2, form); err != nil {
		return nil, err
	}
	switch {
	case action == "add" && !in.has("--description"),
		action == "modify" && !in.has("--description") && !in.has("--abbreviation"):
		return nil, failf("usage: shall %s", form)
	}
	message, err := in.message(true)
	if err != nil {
		return nil, err
	}
	name, err := in.normalized("term", in.args[1])
	if err != nil {
		return nil, err
	}
	if action == "add" {
		if err := repo.CheckTermName(name); err != nil {
			return nil, failf("%v", err)
		}
	}
	var description, abbreviation string
	raw, hasDescription := in.flag("--description")
	if hasDescription {
		if description, err = in.termValue("description", raw, false,
			repo.CheckDescription); err != nil {
			return nil, err
		}
	}
	raw, hasAbbreviation := in.flag("--abbreviation")
	if hasAbbreviation {
		if abbreviation, err = in.termValue("abbreviation", raw, action == "modify",
			repo.CheckAbbreviation); err != nil {
			return nil, err
		}
	}
	// Such a term is invalid wherever it is added, so there is nothing to tell
	// about the repository, see strtpqmtksjmhvgn:
	// 13885ae64716e7089146670e5036ca6bccac3abf9685cfc403c6b20dbcc5e99a.
	if action == "add" && repo.Fold(abbreviation) == repo.Fold(name) {
		return nil, failf("the abbreviation %q is the term itself", abbreviation)
	}

	var after *repo.Term
	o, err := in.write(ctx, message, func(m *mutation) error {
		var old *repo.Term
		if action == "add" {
			old = m.repo.Terms[repo.Fold(name)]
			if old != nil && old.Active() {
				return failf("the term %q exists already, see shall term modify", old.Term)
			}
		} else {
			var err error
			if old, err = changeable(m.repo, name); err != nil {
				return err
			}
		}
		t := &repo.Term{}
		if old != nil {
			t = old.Clone()
		}
		switch action {
		case "add":
			// A removed term comes back with what is given now, see
			// rqrkzwwxxjyqgmpr:
			// ee0eaf204db2613d397602f87cab7aca4e336a57e5dcb49d306eef64bdb61d86.
			t.TermState = repo.TermState{Term: name, Status: repo.TermActive,
				Description: description, Abbreviation: abbreviation}
		case "modify":
			if hasDescription {
				t.Description = description
			}
			if hasAbbreviation {
				t.Abbreviation = abbreviation
			}
		case "remove":
			t.Status = repo.TermRemoved
		}
		after = t
		if old != nil && old.TermState == t.TermState {
			return nil
		}
		t.Record(m.date, m.author, m.agent, m.message)
		m.files[repo.TermPath(t.Term)] = repo.EncodeTerm(t)
		return nil
	})
	if err != nil {
		return nil, err
	}
	in.nothingToDo(o)
	res := newResult()
	res.remind = true
	res.json["commit"] = commitValue(o.commit)
	res.json["term"] = termObject(after, "", false)
	printTerm(res, shownTerm{term: after})
	return res, nil
}

// changeable returns the own active term that name means, see
// qpnxzxrwyhtwhzrh:
// c04dcce30bb261220142eed56b74d9baff08dff0dc1397b1f8713b6af3d69011.
func changeable(r *repo.Repository, name string) (*repo.Term, error) {
	t := repo.FindTerm(r.SortedTerms(), name)
	switch {
	case t != nil && t.Active():
		return t, nil
	case t != nil:
		return nil, failf("the term %q is removed, shall term add brings it back", t.Term)
	}
	if found := findTerms(r, name); len(found) > 0 {
		return nil, failf("the term %q belongs to the partner %q, it is read-only",
			found[0].term.Term, found[0].partner)
	}
	return nil, unknownTerm(name, nil)
}
