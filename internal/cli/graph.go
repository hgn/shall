package cli

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/hgn/shall/internal/repo"
)

// The page is put together from these files. It has to work on its own, so that
// style, script and data are all part of it, see
// tyxstpsmpjwktznm:b82e951aa5b19701eb32b5eec6ec34ddec6dd83ee327979981fd196e7cfe3be9.
var (
	//go:embed graph/page.html
	pageHTML string
	//go:embed graph/page.css
	pageCSS string
	//go:embed graph/page.js
	pageJS string
)

// graphData is what the page shows. Requirements are the selected ones, in the
// order of list. Outside are those that the page only names, or shows in a
// chain: linked ones that are not selected, those of partners and all that a
// selected one builds on. Nothing else of the repository gets into the page.
type graphData struct {
	// Short is the number of characters of a shortened ID.
	Short        int                `json:"short"`
	Requirements []graphRequirement `json:"requirements"`
	Outside      []graphOutside     `json:"outside"`
}

type graphRequirement struct {
	ID             string            `json:"id"`
	Version        string            `json:"version"`
	Status         string            `json:"status"`
	Group          string            `json:"group"`
	Labels         []string          `json:"labels"`
	Text           string            `json:"text"`
	Formal         string            `json:"formal,omitempty"`
	FormalLanguage string            `json:"formalLanguage,omitempty"`
	Rationale      string            `json:"rationale,omitempty"`
	Modified       string            `json:"modified,omitempty"`
	Fields         []graphField      `json:"fields"`
	Attachments    []graphAttachment `json:"attachments"`
	Links          []linkView        `json:"links"`
	// Count is how many selected requirements refine this one or depend on it,
	// directly or indirectly.
	Count int `json:"count"`
}

type graphField struct {
	Name  string `json:"name"`
	Value any    `json:"value"`
}

type graphAttachment struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Description string `json:"description"`
	// Binding is set for an attachment that is part of the content.
	Binding bool `json:"binding"`
}

type graphOutside struct {
	ID      string     `json:"id"`
	Status  string     `json:"status,omitempty"`
	Group   string     `json:"group,omitempty"`
	Text    string     `json:"text,omitempty"`
	Partner string     `json:"partner,omitempty"`
	Missing bool       `json:"missing,omitempty"`
	Links   []linkView `json:"links"`
}

// buildsOn reports whether a link makes its source build on its target. A
// requirement that replaces another one does not build on it, see
// pmqkrvpwxwgnmnwh:d5dfce0697809130c905644e1474fe73989f55caffb4d294a0b8b06cdb82700c.
func buildsOn(linkType string) bool { return linkType != "replaces" }

// runGraph writes the page, see
// pzhstpwmnsjzshnk:ef4a53a5db9b2e48c51e21da9028897c448bd9daab0e87d2c69b7c0298c32dbd.
func runGraph(ctx context.Context, in *invocation) (*result, error) {
	const form = "graph [--filter <expr>] [--group <group>] [--labels <labels>] " +
		"[--snapshot <snapshot>] [--all]"
	// See pynthvrmqjvmrwvw:
	// 8ee6a740fdf6e337d9df63a7d95644dac7b2d2da36ed017e493804ae634e38d4.
	if in.has("--json") {
		return nil, failf("shall graph writes HTML only, use shall list --full --json for data")
	}
	if err := in.wantArgs(0, 0, form); err != nil {
		return nil, err
	}
	s, err := in.selectRequirements(ctx)
	if err != nil {
		return nil, err
	}
	data := newGraphData(s.r, s.matching)
	ids := s.ids
	for _, o := range data.Outside {
		ids = append(ids, o.ID)
	}
	in.concern(s.errs, ids...)
	page, err := renderGraph(data)
	if err != nil {
		return nil, err
	}
	res := newResult()
	res.raw = page
	return res, nil
}

func newGraphData(r *repo.Repository, selected []*repo.Requirement) graphData {
	data := graphData{Short: repo.ShortIDLength, Requirements: []graphRequirement{},
		Outside: []graphOutside{}}
	shown := map[string]bool{}
	for _, req := range selected {
		shown[req.ID] = true
	}

	// Who links to whom, over all that is known.
	sources := map[string][]string{} // target -> sources of any link
	dependents := map[string][]string{}
	for _, id := range r.AllIDs() {
		req := r.Lookup(id)
		if req == nil {
			continue
		}
		for _, l := range req.Links {
			sources[l.Target] = append(sources[l.Target], id)
			if buildsOn(l.Type) {
				dependents[l.Target] = append(dependents[l.Target], id)
			}
		}
	}

	// Outside are the neighbors of the selected ones, and everything that one of
	// them builds on.
	outside := map[string]bool{}
	seen := maps.Clone(shown)
	var queue []string
	for _, req := range selected {
		queue = append(queue, req.ID)
		for _, id := range sources[req.ID] {
			outside[id] = true
		}
		for _, l := range req.Links {
			outside[l.Target] = true
		}
	}
	for len(queue) > 0 {
		req := r.Lookup(queue[0])
		queue = queue[1:]
		if req == nil {
			continue
		}
		for _, l := range req.Links {
			if buildsOn(l.Type) && !seen[l.Target] {
				seen[l.Target], outside[l.Target] = true, true
				queue = append(queue, l.Target)
			}
		}
	}
	maps.DeleteFunc(outside, func(id string, _ bool) bool { return shown[id] })

	// See rhpqwxqnsvszpjpt:
	// 94ac12020bdbdb61748dac622df2347d15894aa80299f4c3b9850b551ca2c713.
	count := func(id string) int {
		reached := map[string]bool{id: true}
		n := 0
		for queue := []string{id}; len(queue) > 0; {
			next := queue[0]
			queue = queue[1:]
			for _, d := range dependents[next] {
				if !reached[d] {
					reached[d] = true
					queue = append(queue, d)
					if shown[d] {
						n++
					}
				}
			}
		}
		return n
	}

	all := r.AllIDs()
	short := func(id string) {
		data.Short = max(data.Short, repo.UniqueLength(id, all, repo.ShortIDLength))
	}
	for _, req := range selected {
		short(req.ID)
		g := graphRequirementOf(r, req)
		g.Count = count(req.ID)
		data.Requirements = append(data.Requirements, g)
	}
	for _, id := range slices.Sorted(maps.Keys(outside)) {
		short(id)
		o := graphOutside{ID: id, Links: []linkView{}}
		if req := r.Lookup(id); req == nil {
			o.Missing = true
		} else {
			o.Status, o.Group, o.Text = req.Status, repo.JoinGroup(req.Group), req.Text()
			if r.Requirements[id] == nil {
				o.Partner = r.Foreign[id].Partner
			}
			// Only the links that end at something that is in the page.
			for _, l := range repo.SortLinks(req.Links) {
				if shown[l.Target] || outside[l.Target] {
					o.Links = append(o.Links, linkView{Type: l.Type, Target: l.Target})
				}
			}
		}
		data.Outside = append(data.Outside, o)
	}
	return data
}

// graphRequirementOf collects all fields of a requirement, see
// rhmgwpqphxqrtqyg:4294d70b542b3567c7cbc007863b6278c211efa2a88e4169cf5f8957c91d1cae.
func graphRequirementOf(r *repo.Repository, req *repo.Requirement) graphRequirement {
	out := graphRequirement{ID: req.ID, Version: req.Version(), Status: req.Status,
		Group: repo.JoinGroup(req.Group), Labels: append([]string{}, req.Labels...),
		Text: req.Text(), Rationale: req.Rationale, Modified: modified(req, repo.DateFormat),
		Fields: []graphField{}, Attachments: []graphAttachment{}, Links: []linkView{}}
	out.Formal, _ = req.Content["formal"].(string)
	out.FormalLanguage, _ = req.Content["formal-language"].(string)

	fields := r.ConfigOf(req.ID).Fields
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		f := fields[name]
		value, ok := req.Content[name]
		if !f.Content {
			if f.Retired {
				continue
			}
			if value, ok = req.Fields[name]; !ok {
				value, ok = f.Default, true
			}
		}
		if ok {
			out.Fields = append(out.Fields, graphField{Name: name, Value: value})
		}
	}
	add := func(list []repo.Attachment, binding bool) {
		for _, a := range list {
			out.Attachments = append(out.Attachments, graphAttachment{Name: a.Name,
				Type: a.Type, Description: a.Description, Binding: binding})
		}
	}
	add(repo.ContentAttachments(req.Content), true)
	add(req.Attachments, false)
	for _, l := range repo.SortLinks(req.Links) {
		out.Links = append(out.Links, linkView{Type: l.Type, Target: l.Target})
	}
	return out
}

// renderGraph puts the page together. The same data gives the same bytes. No
// text of a requirement can end the script element that holds the data, since
// encoding/json writes <, > and & as escapes, see
// pwpzjwygxghxwykq:69ec05c9a27fcac43f80042c600ca6c6d2dd7bf197918faaa22d5d24370c4eb1.
func renderGraph(data graphData) ([]byte, error) {
	encoded, err := json.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("encode the data of the page: %w", err)
	}
	// The policy lets only the own script run and nothing be loaded.
	sum := sha256.Sum256([]byte(pageJS))
	page := strings.NewReplacer(
		"@SCRIPTHASH@", base64.StdEncoding.EncodeToString(sum[:]),
		"@STYLE@", pageCSS,
		"@DATA@", string(encoded),
		"@SCRIPT@", pageJS,
	).Replace(pageHTML)
	return []byte(page), nil
}
