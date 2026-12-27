package repo

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// AttributesLine is the line .gitattributes has to contain.
const AttributesLine = "* -text"

// samplePaths stand for files that may not exist yet, so that a rule for them
// is found before the first such file is written.
var samplePaths = []string{
	ConfigFile, IndexFile, AttributesFile,
	RequirementPath("00000000-0000-4000-8000-000000000000"),
	LogPath("00000000-0000-4000-8000-000000000000"),
	VersionPath("00000000-0000-4000-8000-000000000000", strings.Repeat("0", 64)),
	AttachmentPath("00000000-0000-4000-8000-000000000000", strings.Repeat("0", 64)),
	SnapshotsDir + "/2000-01-01-00000000/" + metaFile,
	SnapshotsDir + "/2000-01-01-00000000/" + refsFile,
	SnapshotsDir + "/2000-01-01-00000000/" + ConfigFile,
	TermPath("term"),
}

// HasAttributesLine reports whether data contains the required line.
func HasAttributesLine(data []byte) bool {
	return slices.ContainsFunc(strings.Split(string(data), "\n"), func(l string) bool {
		return strings.TrimRight(l, " \t\r") == AttributesLine
	})
}

// checkAttributes applies the rules of section 2. It only looks at the file of
// the repository, so that the result does not depend on the user's setup.
func checkAttributes(snap Tree) []Finding {
	var out []Finding
	add := func(format string, args ...any) {
		out = append(out, finding("gitattributes",
			AttributesFile+": "+fmt.Sprintf(format, args...)))
	}
	data := snap[AttributesFile]
	if data == nil {
		add("missing or not a regular file")
		return out
	}
	if !HasAttributesLine(data) {
		add("the line %q is missing", AttributesLine)
	}
	paths := slices.Concat(samplePaths, slices.Sorted(maps.Keys(snap)))
	macros := map[string][]string{}
	for i, line := range strings.Split(string(data), "\n") {
		pattern, attributes := splitAttributes(line)
		if name, ok := strings.CutPrefix(pattern, "[attr]"); ok {
			macros[name] = attributes
			continue
		}
		set := converting(attributes, macros, 0)
		if pattern == "" || set == "" {
			continue
		}
		matcher := compilePattern(pattern)
		if matcher != nil && slices.ContainsFunc(paths, matcher) {
			add("line %d sets %q for files of the repository", i+1, set)
		}
	}
	return out
}

// splitAttributes returns the pattern and the attributes of one line.
func splitAttributes(line string) (string, []string) {
	line = strings.TrimSpace(line)
	if line == "" || line[0] == '#' {
		return "", nil
	}
	if line[0] == '"' {
		if quoted, err := strconv.QuotedPrefix(line); err == nil {
			pattern, err := strconv.Unquote(quoted)
			if err == nil {
				return pattern, strings.Fields(line[len(quoted):])
			}
		}
	}
	fields := strings.Fields(line)
	return fields[0], fields[1:]
}

// converting returns the first attribute that lets Git change a file, or "".
func converting(attributes []string, macros map[string][]string, depth int) string {
	for _, a := range attributes {
		if strings.HasPrefix(a, "-") {
			continue // the only state the specification allows
		}
		name, unspecified := strings.CutPrefix(a, "!")
		name, _, _ = strings.Cut(name, "=")
		switch {
		case name == "text" || name == "eol" || name == "filter" || name == "ident" ||
			name == "working-tree-encoding":
			return a
		case !unspecified && depth < 8:
			if found := converting(macros[name], macros, depth+1); found != "" {
				return found
			}
		}
	}
	return ""
}

// compilePattern translates a gitattributes pattern. It returns nil for one that
// cannot match any file.
func compilePattern(pattern string) func(string) bool {
	if strings.HasSuffix(pattern, "/") {
		return nil // only directories, and attributes are not inherited
	}
	anchored := strings.Contains(pattern, "/")
	pattern = strings.TrimPrefix(pattern, "/")
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(pattern); i++ {
		rest := pattern[i:]
		switch {
		case strings.HasPrefix(rest, "**/") && (i == 0 || pattern[i-1] == '/'):
			b.WriteString("(?:.*/)?")
			i += 2
		case rest == "**" && i > 0 && pattern[i-1] == '/':
			b.WriteString(".*")
			i++
		case rest[0] == '*':
			b.WriteString("[^/]*")
		case rest[0] == '?':
			b.WriteString("[^/]")
		case rest[0] == '[' && strings.IndexByte(rest[1:], ']') > 0:
			end := strings.IndexByte(rest[2:], ']') + 2
			class := rest[1:end]
			if class != "" && (class[0] == '!' || class[0] == '^') {
				class = "^/" + class[1:]
			}
			b.WriteString("[" + class + "]")
			i += end
		case rest[0] == '\\' && len(rest) > 1:
			b.WriteString(regexp.QuoteMeta(rest[1:2]))
			i++
		default:
			b.WriteString(regexp.QuoteMeta(rest[:1]))
		}
	}
	b.WriteString("$")
	re, err := regexp.Compile(b.String())
	if err != nil {
		return nil
	}
	return func(path string) bool {
		if !anchored {
			path = path[strings.LastIndexByte(path, '/')+1:]
		}
		return re.MatchString(path)
	}
}
