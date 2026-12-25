package repo

import (
	"crypto/sha256"
	"encoding/hex"
	"path"
	"regexp"
	"slices"
	"strings"
)

const (
	attachmentsDir = "attachments"
	attachmentKey  = "attachment"
)

// RFC 6838, 4.2: restricted names, here lowercase and without parameters.
var mediaTypePattern = regexp.MustCompile(
	`^[a-z0-9][a-z0-9!#$&^_.+-]{0,126}/[a-z0-9][a-z0-9!#$&^_.+-]{0,126}$`)

// ValidMediaType reports whether s may be used as the type of an attachment.
func ValidMediaType(s string) bool { return mediaTypePattern.MatchString(s) }

// Attachment describes one attached file.
type Attachment struct {
	Name        string `json:"name"`
	Type        string `json:"type"`
	Hash        string `json:"hash"`
	Description string `json:"description"`
}

// FileHash returns the hash under which the bytes of an attachment are stored.
func FileHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// AttachmentPath returns the path of a file in attachments/.
func AttachmentPath(id, hash string) string {
	return path.Join(RequirementsDir, id, attachmentsDir, hash)
}

func (a Attachment) table() map[string]any {
	return map[string]any{
		"name": a.Name, "type": a.Type, "hash": a.Hash, "description": a.Description,
	}
}

// AttachmentList returns the list in the form used in content and in set.
func AttachmentList(list []Attachment) []any {
	out := []any{}
	for _, a := range list {
		out = append(out, a.table())
	}
	return out
}

func toAttachments(v any) []Attachment {
	list, _ := v.([]any)
	var out []Attachment
	for _, e := range list {
		m, _ := e.(map[string]any)
		s := func(k string) string { v, _ := m[k].(string); return v }
		out = append(out, Attachment{
			Name: s("name"), Type: s("type"), Hash: s("hash"), Description: s("description")})
	}
	return out
}

// ContentAttachments returns the binding attachments of a content table.
func ContentAttachments(content map[string]any) []Attachment {
	return toAttachments(content[attachmentKey])
}

// SetContentAttachments stores the binding attachments. The key is absent if
// there are none, so that the version of the content without them comes back.
func SetContentAttachments(content map[string]any, list []Attachment) {
	if len(list) == 0 {
		delete(content, attachmentKey)
		return
	}
	content[attachmentKey] = AttachmentList(list)
}

// SortAttachments orders a list by name.
func SortAttachments(list []Attachment) {
	slices.SortFunc(list, func(a, b Attachment) int { return strings.Compare(a.Name, b.Name) })
}

func (t *table) attachments(key string) []Attachment {
	out := []Attachment{}
	for _, m := range t.tables(key, true) {
		at := newTable(m, t.where+": "+key, t.errs)
		a := Attachment{
			Name: at.str("name", true), Type: at.str("type", true),
			Hash: at.str("hash", true), Description: at.str("description", true),
		}
		at.done()
		switch {
		case !ValidName(a.Name):
			at.fail("invalid name %q", a.Name)
		case !ValidMediaType(a.Type):
			at.fail("invalid media type %q", a.Type)
		case !hashPattern.MatchString(a.Hash):
			at.fail("hash of %q is not a hash", a.Name)
		case a.Description == "":
			at.fail("description of %q must not be empty", a.Name)
		case len(out) > 0 && out[len(out)-1].Name >= a.Name:
			at.fail("attachments must be sorted by name and unique")
		}
		out = append(out, a)
	}
	return out
}
