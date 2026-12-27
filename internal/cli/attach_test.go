package cli

import (
	"encoding/base64"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hgn/shall/internal/repo"
)

// picture holds bytes that any line ending or encoding conversion would damage.
const picture = "\x89PNG\r\n\x1a\n\x00\xffline\r\nline\n"

func TestAttachments(t *testing.T) {
	s := newSandbox(t)
	// A user who lets Git convert line endings must still get the bytes back.
	global := filepath.Join(filepath.Dir(s.dir), "gitconfig")
	if err := os.WriteFile(global, []byte("[core]\n\tautocrlf = true\n"), 0o666); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	s.ok("init", s.dir)
	a, anchor := s.new("a")
	s.ok("modify", a, "--status", "active", "-m", "m")
	s.write("Main View (v2).PNG", picture)
	s.write("second.png", "other\r\n")

	get := func(ref, name string) string {
		t.Helper()
		return s.ok("show", ref, "--attachment", name)
	}

	// An illustration leaves the version alone.
	r := s.json(ExitOK, "attach", a, "Main View (v2).PNG", "--description", "sketch", "-m", "m")
	if r.Changed[0].To != *r.Changed[0].From {
		t.Error("an illustration changed the version")
	}
	if got := get(a, "main-view-v2"); got != picture {
		t.Errorf("bytes %q", got)
	}
	s.ok("outdated", anchor)
	s.fails("is an illustration", "attach", a, "second.png", "--name", "main-view-v2",
		"--content", "--description", "d", "-m", "m")
	s.ok("attach", a, "second.png", "--name", "main-view-v2", "--description", "sketch 2",
		"-m", "replace")
	if got := get(a, "main-view-v2"); got != "other\r\n" {
		t.Errorf("bytes %q", got)
	}
	s.ok("outdated", anchor)

	// A binding attachment is part of the version.
	r = s.json(ExitOK, "attach", a, "Main View (v2).PNG", "--content", "--name", "mockup",
		"--description", "layout", "-m", "bind")
	first := a + ":" + r.Changed[0].To
	if r.Changed[0].To == *r.Changed[0].From {
		t.Error("a binding attachment did not change the version")
	}
	s.fails("is a binding attachment", "attach", a, "second.png", "--name", "mockup",
		"--description", "d", "-m", "m")
	if r := s.json(ExitOK, "attach", a, "Main View (v2).PNG", "--content", "--name", "mockup",
		"--description", "layout", "-m", "again"); r.Commit != nil {
		t.Error("the same attachment was committed again")
	}
	s.ok("attach", a, "second.png", "--content", "--name", "mockup", "--description", "layout",
		"-m", "new picture")
	out := s.json(ExitFindings, "outdated", first)
	if got := strings.Join(*out.Outdated[0].Messages, ","); got != "new picture" {
		t.Errorf("messages %q", got)
	}
	if get(a, "mockup") != "other\r\n" || get(first, "mockup") != picture {
		t.Error("old and new version do not give their own bytes")
	}

	got := s.json(ExitOK, "show", a, "--versions", "--log")
	binding := got.Requirement["content"].(map[string]any)["attachment"].([]any)[0].(map[string]any)
	outer := got.Requirement["attachment"].([]any)[0].(map[string]any)
	if binding["size"] != 7.0 || outer["size"] != 7.0 ||
		binding["name"] != "mockup" || outer["name"] != "main-view-v2" {
		t.Errorf("sizes: %v %v", binding, outer)
	}
	data := s.json(ExitOK, "show", first, "--attachment", "mockup").Attachment
	if data["data"] != base64.StdEncoding.EncodeToString([]byte(picture)) ||
		data["type"] != "image/png" || data["size"] != float64(len(picture)) {
		t.Errorf("attachment object %v", data)
	}
	text := s.ok("show", a)
	if !strings.Contains(text, "attachment mockup (binding, image/png, 7 bytes): layout") ||
		strings.Contains(text, "other\r") {
		t.Errorf("show:\n%s", text)
	}
	s.ok("diff", first, a)

	s.ok("detach", a, "main-view-v2", "-m", "m")
	r = s.json(ExitOK, "detach", a, "mockup", "-m", "m")
	if a+":"+r.Changed[0].To != anchor {
		t.Error("detaching did not restore the version")
	}
	s.ok("check")

	s.stdin = "from stdin\n"
	s.fails("needs --name and --type", "attach", a, "-", "--description", "d", "-m", "m")
	s.ok("attach", a, "-", "--name", "note", "--type", "text/plain", "--description", "d",
		"-m", "m")
	if got := get(a, "note"); got != "from stdin\n" {
		t.Errorf("stdin bytes %q", got)
	}
	s.write("x.unknownext", "x")
	s.fails("use --type", "attach", a, "x.unknownext", "--description", "d", "-m", "m")
	s.fails("invalid media type", "attach", a, "x.unknownext", "--type", "Text/Plain",
		"--description", "d", "-m", "m")
	s.fails("--description is required", "attach", a, "second.png", "-m", "m")
	s.fails("read the file", "attach", a, "missing.png", "--description", "d", "-m", "m")
}

// Rules outside of the repository can still make Git change what it stores.
func TestConversionOutsideOfTheRepository(t *testing.T) {
	t.Parallel()
	for name, setup := range map[string]func(s *sandbox){
		"info attributes": func(s *sandbox) {
			s.write(".git/info/attributes", "* text eol=lf\n")
		},
		"filter": func(s *sandbox) {
			s.write(".git/info/attributes", "requirements/*/attachments/* filter=upper\n")
			s.git("config", "filter.upper.clean", "tr a-z A-Z")
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := initialized(t)
			a, _ := s.new("a")
			setup(s)
			s.write("t.txt", "one\r\ntwo\r\n")
			s.fails("git would store", "attach", a, "t.txt", "--description", "d", "-m", "m")
		})
	}
}

func TestAttachmentDamage(t *testing.T) {
	t.Parallel()
	s := initialized(t)
	a, _ := s.new("a")
	s.write("p.png", picture)
	s.ok("attach", a, "p.png", "--content", "--description", "d", "-m", "m")
	path := repo.AttachmentPath(a, repo.FileHash([]byte(picture)))

	s.write(path, "tampered")
	s.git("commit", "-qam", "bypass")
	if r := s.json(ExitFindings, "check"); r.Errors[0].Code != "attachment-hash" {
		t.Errorf("check: %+v", r.Errors)
	}
	// Reading still succeeds, but says so.
	s.fails("does not match its hash", "show", a, "--attachment", "p")
	for _, args := range [][]string{{"show", a}, {"list"}} {
		r := s.json(ExitOK, args...)
		if len(r.Errors) != 1 || r.Errors[0].Code != "attachment-hash" || r.Errors[0].IDs[0] != a {
			t.Errorf("%v: %+v", args, r.Errors)
		}
	}
	s.fails("attachment-hash", "modify", a, "--status", "active", "-m", "m")

	if err := os.Remove(filepath.Join(s.dir, path)); err != nil {
		t.Fatal(err)
	}
	if r := s.json(ExitFindings, "check"); r.Errors[0].Code != "attachment-missing" {
		t.Errorf("check: %+v", r.Errors)
	}
	s.fails("does not exist", "show", a, "--attachment", "p")
}

func TestBinaryNotToTerminal(t *testing.T) {
	t.Parallel()
	for data, want := range map[string]bool{
		"<svg>\n\t</svg>\r\n": true, "a\x1b[2J": false, "\x89PNG": false, "": true,
	} {
		if got := isText([]byte(data)); got != want {
			t.Errorf("isText(%q) = %v", data, got)
		}
	}
	for name, want := range map[string]string{
		"Main View (v2).PNG": "main-view-v2", "dir/a_b.tar.gz": "a-b-tar", ".png": "",
		"Übersicht.svg": "bersicht",
	} {
		if got := attachmentName(name); got != want {
			t.Errorf("attachmentName(%q) = %q, want %q", name, got, want)
		}
	}
}

// The built in table is the one of the requirement, quoted here. See
// nhtgmvjqpthnwzxv:0e7aa9b05b4dd0de64d363577472827e03ebca509043de118783ec9fc72cfd8e.
func TestMediaTypesByExtension(t *testing.T) {
	t.Parallel()
	const list = "png image/png, jpg and jpeg image/jpeg, gif image/gif, webp image/webp, " +
		"svg image/svg+xml, pdf application/pdf, txt text/plain, md text/markdown, " +
		"csv text/csv, html text/html, json application/json, mp4 video/mp4, " +
		"webm video/webm, mp3 audio/mpeg, wav audio/wav, xml application/xml, " +
		"zip application/zip"
	want := map[string]string{}
	for _, item := range strings.Split(list, ", ") {
		words := strings.Fields(item)
		for _, ext := range words[:len(words)-1] {
			if ext != "and" {
				want["."+ext] = words[len(words)-1]
			}
		}
	}
	if !maps.Equal(want, mediaTypes) {
		t.Errorf("table %v, requirement %v", mediaTypes, want)
	}
}
