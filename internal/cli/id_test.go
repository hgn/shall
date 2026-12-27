package cli

import (
	"bytes"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hgn/shall/internal/repo"
)

// See grjmxsxskwqmwmpj:ee8c03ceb67bd043caadc1b2469e4140891272acd83cf1e4ebd24942df21817d.
func TestNewIDSkipsTaken(t *testing.T) {
	t.Parallel()
	random := bytes.NewReader(append(make([]byte, 8), 0x01, 0x23, 0x45, 0x67,
		0x89, 0xab, 0xcd, 0xef))
	var asked []string
	id, err := newID(random, func(id string) bool {
		asked = append(asked, id)
		return len(asked) == 1
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{strings.Repeat("g", 16), repo.IDLetters}
	if id != repo.IDLetters || !slices.Equal(asked, want) {
		t.Errorf("id %q, asked %v", id, asked)
	}
	if _, err := newID(random, func(string) bool { return false }); err == nil {
		t.Error("no error without random bytes")
	}
}

// See vjmpvzymgwmypswv:5e248095edfea3d6808a162713a4ebce7b781e84c2c72a930f56a94927bf4870.
func TestIDForm(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	id, _ := s.new("a")
	if !regexp.MustCompile(`^[ghjkmnpqrstvwxyz]{16}$`).MatchString(id) {
		t.Errorf("ID %q", id)
	}
	for _, n := range []int{4, 9, 16} {
		s.ok("show", id[:n])
	}
	s.fails("too short", "show", id[:3])
	s.fails("unknown requirement ID", "show", strings.ToUpper(id))
	// A UUID is simply no ID.
	s.fails("unknown requirement ID", "show", "3f9a6c1e-52d7-4b08-9e3a-7c15d0f2a864")
	s.fails("", "link", id, "refines", "3f9a6c1e-52d7-4b08-9e3a-7c15d0f2a864", "-m", "m")
}
