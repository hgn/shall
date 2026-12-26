package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	"cel.dev/cel-go/cel"

	"shall/internal/repo"
)

// The limits of a filter expression. The cost limit is per requirement and
// stops comprehensions that are nested in each other.
const (
	filterSize = 4096
	filterCost = 1_000_000
)

// filter is a compiled --filter expression.
type filter struct{ program cel.Program }

func newFilter(expression string) (*filter, error) {
	env, err := cel.NewEnv(
		cel.Variable("req", cel.MapType(cel.StringType, cel.DynType)),
		cel.ParserExpressionSizeLimit(filterSize),
	)
	if err != nil {
		return nil, fmt.Errorf("set up CEL: %w", err)
	}
	ast, issues := env.Compile(expression)
	if issues.Err() != nil {
		hint := ""
		if strings.Contains(expression, ".x-") {
			hint = "\na name with a hyphen is written req[\"x-name\"]"
		}
		return nil, failf("invalid --filter: %v%s", issues.Err(), hint)
	}
	if t := ast.OutputType(); !t.IsExactType(cel.BoolType) && !t.IsExactType(cel.DynType) {
		return nil, failf("invalid --filter: it yields %v, not a boolean", t)
	}
	program, err := env.Program(ast, cel.CostLimit(filterCost), cel.InterruptCheckFrequency(100))
	if err != nil {
		return nil, failf("invalid --filter: %v", err)
	}
	return &filter{program}, nil
}

func (f *filter) match(ctx context.Context, r *repo.Repository, req *repo.Requirement) (bool, error) {
	variable, err := filterVariable(r, req)
	if err != nil {
		return false, err
	}
	out, _, err := f.program.ContextEval(ctx, map[string]any{"req": variable})
	if err != nil {
		hint := ""
		if strings.Contains(err.Error(), "no such key") {
			hint = " (has(req.<key>) tests whether a key is there)"
		}
		return false, failf("--filter fails for requirement %.8s: %v%s", req.ID, err, hint)
	}
	result, ok := out.Value().(bool)
	if !ok {
		return false, failf("--filter yields %s for requirement %.8s, not a boolean",
			out.Type().TypeName(), req.ID)
	}
	return result, nil
}

// filterVariable is the requirement as --full yields it, with the value types of
// CEL.
func filterVariable(r *repo.Repository, req *repo.Requirement) (map[string]any, error) {
	content := maps.Clone(req.Content)
	// A requirement older than a field has its default (section 3.4).
	for name, f := range r.ConfigOf(req.ID).Fields {
		if _, ok := content[name]; !ok && f.Content && !f.Retired {
			content[name] = f.Default
		}
	}
	o := requirementObject(r, req, req.Version(), content, shape{full: true})
	for _, key := range []string{"links", "backlinks", "omitted"} {
		delete(o, key)
	}
	data, err := json.Marshal(o)
	if err != nil {
		return nil, fmt.Errorf("encode requirement %.8s: %w", req.ID, err)
	}
	var out map[string]any
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if err := d.Decode(&out); err != nil {
		return nil, fmt.Errorf("decode requirement %.8s: %w", req.ID, err)
	}
	return integers(out).(map[string]any), nil
}

// integers turns the numbers of decoded JSON into int64, all there are here.
func integers(v any) any {
	switch v := v.(type) {
	case json.Number:
		n, err := v.Int64()
		if err != nil {
			return v.String()
		}
		return n
	case map[string]any:
		for k := range v {
			v[k] = integers(v[k])
		}
	case []any:
		for i := range v {
			v[i] = integers(v[i])
		}
	}
	return v
}
