package repo

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// RequirementPath returns the path of requirement.toml.
func RequirementPath(id string) string {
	return path.Join(RequirementsDir, id, requirementFile)
}

// LogPath returns the path of log.toml.
func LogPath(id string) string {
	return path.Join(RequirementsDir, id, logFile)
}

// VersionPath returns the path of a file in versions/.
func VersionPath(id, version string) string {
	return path.Join(RequirementsDir, id, versionsDir, version+".toml")
}

func quote(s string) string {
	multi := strings.Contains(s, "\n")
	var b strings.Builder
	if multi {
		// TOML drops a newline that directly follows the opening quotes.
		b.WriteString("\"\"\"\n")
	} else {
		b.WriteByte('"')
	}
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\t' || (r == '\n' && multi):
			b.WriteRune(r)
		case unicode.IsControl(r):
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	if multi {
		b.WriteString(`"""`)
	} else {
		b.WriteByte('"')
	}
	return b.String()
}

func inline(v any) string {
	switch v := v.(type) {
	case string:
		return quote(v)
	case bool:
		return strconv.FormatBool(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case []string:
		parts := make([]string, len(v))
		for i, s := range v {
			parts[i] = quote(s)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case []any:
		parts := make([]string, len(v))
		for i, e := range v {
			parts[i] = inline(e)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	panic(fmt.Sprintf("unsupported TOML value %T", v))
}

type writer struct{ strings.Builder }

func (w *writer) kv(k string, v any) { fmt.Fprintf(w, "%s = %s\n", k, inline(v)) }

// lines writes a list with one element per line, for long hashes and anchors.
func (w *writer) lines(k string, v []string) {
	if len(v) == 0 {
		w.kv(k, v)
		return
	}
	fmt.Fprintf(w, "%s = [\n", k)
	for _, s := range v {
		fmt.Fprintf(w, "    %s,\n", quote(s))
	}
	w.WriteString("]\n")
}

// keys writes the given keys first and everything else in sorted order.
func (w *writer) keys(m map[string]any, first ...string) {
	for _, k := range first {
		if v, ok := m[k]; ok {
			w.kv(k, v)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(m)) {
		if !slices.Contains(first, k) {
			w.kv(k, m[k])
		}
	}
}

// attachments writes one table per attachment under the given header.
func (w *writer) attachments(header string, list []Attachment) {
	for _, a := range list {
		fmt.Fprintf(w, "\n[[%s]]\n", header)
		w.kv("name", a.Name)
		w.kv("type", a.Type)
		w.kv("hash", a.Hash)
		w.kv("description", a.Description)
	}
}

// without returns m without the attachment list, which needs tables of its own.
func without(m map[string]any) map[string]any {
	m = maps.Clone(m)
	delete(m, attachmentKey)
	return m
}

// EncodeContent renders a file in versions/.
func EncodeContent(content map[string]any) []byte {
	var w writer
	w.WriteString("[content]\n")
	w.keys(without(content), "text", "formal", "formal-language")
	w.attachments("content."+attachmentKey, ContentAttachments(content))
	return []byte(w.String())
}

// EncodeRequirement renders requirement.toml.
func EncodeRequirement(r *Requirement) []byte {
	var w writer
	w.kv("id", r.ID)
	w.kv("status", r.Status)
	w.kv("group", r.Group)
	w.kv("labels", r.Labels)
	w.kv("rationale", r.Rationale)
	w.keys(r.Fields)
	w.WriteString("\n")
	w.Write(EncodeContent(r.Content))
	w.attachments(attachmentKey, r.Attachments)
	for _, l := range SortLinks(r.Links) {
		w.WriteString("\n[[link]]\n")
		w.kv("type", l.Type)
		w.kv("target", l.Target)
	}
	return []byte(w.String())
}

// AppendLog returns log.toml with the entries added. The bytes that are there
// stay as they are.
func AppendLog(data []byte, entries ...Entry) []byte {
	var w writer
	w.Write(data)
	for _, e := range entries {
		if w.Len() > 0 {
			// An editor may have dropped the last line break.
			if !strings.HasSuffix(w.String(), "\n") {
				w.WriteString("\n")
			}
			w.WriteString("\n")
		}
		w.entry(e)
	}
	return []byte(w.String())
}

func (w *writer) entry(e Entry) {
	w.WriteString("[[entry]]\n")
	w.kv("id", e.ID)
	w.lines("prev", e.Prev)
	w.kv("version", e.Version)
	fmt.Fprintf(w, "date = %s\n", e.Date.UTC().Format(DateFormat))
	w.kv("author", e.Author)
	if e.Agent != "" {
		w.kv("agent", e.Agent)
	}
	w.kv("message", e.Message)
	if len(e.LinkAdd) > 0 {
		w.lines("link-add", e.LinkAdd)
	}
	if len(e.LinkRemove) > 0 {
		w.lines("link-remove", e.LinkRemove)
	}
	if len(e.Set) > 0 {
		w.WriteString("\n[entry.set]\n")
		w.keys(without(e.Set), "status", "group", "labels", "rationale")
		if v, ok := e.Set[attachmentKey]; ok {
			list := toAttachments(v)
			if len(list) == 0 {
				w.kv(attachmentKey, []any{})
			}
			w.attachments("entry.set."+attachmentKey, list)
		}
	}
}

// EncodeConfig renders shall.toml.
func EncodeConfig(c *Config) []byte {
	var w writer
	w.kv("spec-version", c.SpecVersion)
	if len(c.Groups) > 0 {
		groups := make([]any, len(c.Groups))
		for i, g := range c.Groups {
			groups[i] = anyList(g)
		}
		w.kv("groups", groups)
	}
	if len(c.Labels) > 0 {
		w.kv("labels", c.Labels)
	}
	for _, name := range slices.Sorted(maps.Keys(c.Fields)) {
		f := c.Fields[name]
		fmt.Fprintf(&w, "\n[field.%s]\n", name)
		w.kv("type", f.Type)
		w.kv("default", f.Default)
		w.kv("content", f.Content)
		if f.Retired {
			w.kv("retired", true)
		}
	}
	for _, r := range c.Remotes {
		w.WriteString("\n[[remote]]\n")
		w.kv("name", r.Name)
		w.kv("url", r.URL)
		w.kv("commit", r.Commit)
	}
	return []byte(w.String())
}
