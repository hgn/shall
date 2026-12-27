package cli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/hgn/shall/internal/merge"
	"github.com/hgn/shall/internal/repo"
)

// termValues returns the state of a term by the names it is edited under. A
// missing abbreviation is left out.
func termValues(t *repo.Term) map[string]string {
	v := map[string]string{"term": t.Term, "status": t.Status, "description": t.Description}
	if t.Abbreviation != "" {
		v["abbreviation"] = t.Abbreviation
	}
	return v
}

// termDiffering returns the names of the values that are not the same.
func termDiffering(c merge.TermConflict) []string {
	mine, theirs := termValues(c.Mine), termValues(c.Theirs)
	return slices.DeleteFunc([]string{"term", "abbreviation", "status", "description"},
		func(name string) bool { return mine[name] == theirs[name] })
}

// termDifferences shows one conflict about a term.
func termDifferences(c merge.TermConflict) string {
	var b strings.Builder
	mine, theirs := termValues(c.Mine), termValues(c.Theirs)
	row := func(side, name string, values map[string]string) {
		value := "(none)"
		if v, ok := values[name]; ok {
			value = quoted(v)
		}
		fmt.Fprintf(&b, "  %-6s  %s  %s\n", side, name, value)
	}
	for _, name := range termDiffering(c) {
		row("mine", name, mine)
		row("theirs", name, theirs)
	}
	return b.String()
}

func termEditorFile(c merge.TermConflict) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Both sides changed the term %q. Keep what shall stay under each\n"+
		"# heading and remove the markers. A term cannot be renamed.\n", c.Mine.Term)
	mine, theirs := termValues(c.Mine), termValues(c.Theirs)
	for _, name := range termDiffering(c) {
		fmt.Fprintf(&b, "%s%s\n", heading, name)
		block(&b, lines(mine[name]), lines(theirs[name]))
	}
	return b.String()
}

// parseEditedTerm reads the edited file and returns the change it describes.
func parseEditedTerm(text string, c merge.TermConflict) (func(*repo.Term) error, error) {
	names := termDiffering(c)
	found, err := sections(text, c.Mine.Description, c.Theirs.Description)
	if err != nil {
		return nil, err
	}
	if err := headings(found, names); err != nil {
		return nil, err
	}
	set := map[string]string{}
	for _, name := range names {
		v, err := repo.Normalize(strings.Join(found[name], "\n"))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		switch name {
		case "term":
			err = repo.CheckTermName(v)
			if err == nil && repo.Fold(v) != c.Key {
				err = errors.New("a term cannot be renamed, only its spelling can change")
			}
		case "abbreviation":
			if v != "" {
				err = repo.CheckAbbreviation(v)
			}
		case "status":
			if v != repo.TermActive && v != repo.TermRemoved {
				err = fmt.Errorf("unknown status %q", v)
			}
		case "description":
			err = repo.CheckDescription(v)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		set[name] = v
	}
	return func(t *repo.Term) error {
		for name, v := range set {
			switch name {
			case "term":
				t.Term = v
			case "abbreviation":
				t.Abbreviation = v
			case "status":
				t.Status = v
			case "description":
				t.Description = v
			}
		}
		return nil
	}, nil
}

func (d *deciding) termQuestion(p *plan, c merge.TermConflict,
	open []merge.TermConflict) question {

	record := func(decision merge.TermDecision) func(string) {
		return func(message string) {
			decision.Message = message
			d.askedTerms[c.Key] = termAnswer{decision, fingerprint(p.mine.side.Repo, c.Key),
				fingerprint(p.other.side.Repo, c.Key)}
		}
	}
	return question{
		shown:  "term " + oneLine(c.Mine.Term) + "\n" + termDifferences(c),
		key:    "term " + c.Key,
		editor: func() string { return termEditorFile(c) },
		choose: func(theirs bool) func(string) {
			return record(merge.TermDecision{Theirs: theirs})
		},
		edit: func(ctx context.Context, text string) (func(string), error) {
			change, err := parseEditedTerm(text, c)
			if err != nil {
				return nil, err
			}
			decision := merge.TermDecision{Change: change}
			return record(decision), d.validTermEdit(ctx, p, c.Key, decision, open)
		},
	}
}

// validTermEdit is validEdit for a term. A name that is used twice may still be
// resolved by a conflict that has not been decided.
func (d *deciding) validTermEdit(ctx context.Context, p *plan, key string,
	decision merge.TermDecision, open []merge.TermConflict) error {

	decision.Message = "check"
	errs, err := d.check(ctx, p, func(all decided) { all.terms[key] = decision })
	if err != nil {
		return err
	}
	pending := func(name string) bool {
		k := repo.Fold(name)
		_, answered := d.askedTerms[k]
		return k != key && !answered &&
			slices.ContainsFunc(open, func(c merge.TermConflict) bool { return c.Key == k })
	}
	var problems []string
	for _, f := range errs {
		if slices.ContainsFunc(f.Terms, func(t string) bool { return repo.Fold(t) == key }) &&
			!(f.Code == "term-duplicate" && slices.ContainsFunc(f.Terms, pending)) {
			problems = append(problems, f.Code+": "+f.Message)
		}
	}
	return invalidEdit(problems)
}
