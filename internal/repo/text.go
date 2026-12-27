package repo

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// The form of the ID of a requirement. None of the letters is a hexadecimal
// digit, so that a shortened ID is never taken for a hash.
const (
	IDLetters = "ghjkmnpqrstvwxyz"
	IDLength  = 16
)

var (
	namePattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	// See vjmpvzymgwmypswv:
	// 5e248095edfea3d6808a162713a4ebce7b781e84c2c72a930f56a94927bf4870.
	idPattern     = regexp.MustCompile("^[" + IDLetters + "]{" + strconv.Itoa(IDLength) + "}$")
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

// Normalize applies the rules for strings and rejects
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
