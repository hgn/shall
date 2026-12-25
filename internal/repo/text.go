package repo

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

var (
	namePattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	uuidPattern = regexp.MustCompile(
		`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	hashPattern   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	authorPattern = regexp.MustCompile(`^[^<>\n]+ <[^<>\n]*>$`)
)

// ValidName reports whether s may be used as a group name or label.
func ValidName(s string) bool { return namePattern.MatchString(s) }

// ValidFieldName reports whether s is a legal custom field name including "x-".
func ValidFieldName(s string) bool {
	rest, ok := strings.CutPrefix(s, "x-")
	return ok && ValidName(rest)
}

// Normalize applies the string rules of the specification (1.2) and rejects
// input that cannot be normalized.
func Normalize(s string) (string, error) {
	if !utf8.ValidString(s) {
		return "", errors.New("not valid UTF-8")
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	s = strings.TrimFunc(norm.NFC.String(s), func(r rune) bool {
		return unicode.Is(unicode.White_Space, r)
	})
	for _, r := range s {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return "", errors.New("contains a control character other than LF and tab")
		}
	}
	return s, nil
}

func isNormalized(s string) bool {
	n, err := Normalize(s)
	return err == nil && n == s
}
