package cli

import (
	"strings"
	"unicode"

	"golang.org/x/text/width"
)

const (
	tableWidth = 100 // if the output is not a terminal
	minText    = 10  // characters of text that even a narrow terminal gets
	columnGap  = "  "
)

// runeWidth is the number of columns a terminal uses for a character.
func runeWidth(r rune) int {
	switch {
	// Combining marks, format characters and the second and third part of a
	// Hangul syllable take no column of their own.
	case unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf), r >= 0x1160 && r <= 0x11ff:
		return 0
	}
	switch width.LookupRune(r).Kind() {
	case width.EastAsianWide, width.EastAsianFullwidth:
		return 2
	}
	return 1
}

func textWidth(s string) int {
	n := 0
	for _, r := range s {
		n += runeWidth(r)
	}
	return n
}

// oneLine makes a value safe for a cell of a table: line breaks and control
// characters become a space, and what reorders text is dropped.
func oneLine(s string) string {
	var b strings.Builder
	gap := false
	for _, r := range s {
		switch {
		case unicode.IsControl(r), r == '\u2028', r == '\u2029':
			gap = true
			continue
		case unicode.Is(unicode.Bidi_Control, r):
			continue
		}
		if gap && b.Len() > 0 && r != ' ' && !strings.HasSuffix(b.String(), " ") {
			b.WriteByte(' ')
		}
		gap = false
		b.WriteRune(r)
	}
	return b.String()
}

// fit shortens s to at most columns, marked with "...".
func fit(s string, columns int) string {
	if textWidth(s) <= columns {
		return s
	}
	used, end := 0, 0
	for i, r := range s {
		if used += runeWidth(r); used > columns-3 {
			end = i
			break
		}
	}
	return strings.TrimRight(s[:end], " ") + "..."
}

// leastWidth is the width that shows minText characters and the mark that there
// are more.
func leastWidth(s string) int {
	used, characters := 0, 0
	for _, r := range s {
		w := runeWidth(r)
		if w > 0 {
			if characters++; characters > minText {
				break
			}
		}
		used += w
	}
	return used + len("...")
}

// table aligns the rows, whose first one is the heading, and shortens the last
// column so that a row has at most total columns. measure is the text of a cell
// as it will be printed.
func table(rows [][]string, total int, measure func(string) string) string {
	widths := make([]int, len(rows[0])-1)
	for _, row := range rows {
		for i := range widths {
			widths[i] = max(widths[i], textWidth(measure(row[i])))
		}
	}
	rest := total
	for _, w := range widths {
		rest -= w + len(columnGap)
	}
	var b strings.Builder
	for _, row := range rows {
		var line strings.Builder
		for i, w := range widths {
			line.WriteString(row[i] + strings.Repeat(" ", w-textWidth(measure(row[i]))) + columnGap)
		}
		text := row[len(widths)]
		line.WriteString(fit(text, max(rest, leastWidth(text))))
		b.WriteString(strings.TrimRight(line.String(), " ") + "\n")
	}
	return b.String()
}
