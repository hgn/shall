package cli

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"shall/internal/repo"
)

// mediaTypes is a fixed table, because what the system knows about extensions
// differs from machine to machine.
var mediaTypes = map[string]string{
	".csv": "text/csv", ".gif": "image/gif", ".html": "text/html", ".jpeg": "image/jpeg",
	".jpg": "image/jpeg", ".json": "application/json", ".md": "text/markdown",
	".mp3": "audio/mpeg", ".mp4": "video/mp4", ".pdf": "application/pdf", ".png": "image/png",
	".svg": "image/svg+xml", ".txt": "text/plain", ".wav": "audio/wav", ".webm": "video/webm",
	".webp": "image/webp", ".xml": "application/xml", ".zip": "application/zip",
}

var notNameRun = regexp.MustCompile(`[^a-z0-9]+`)

// attachmentName derives a name from a file name. Runs of characters that are
// not allowed become one hyphen, and none is left at either end.
func attachmentName(file string) string {
	base := filepath.Base(file)
	base = strings.ToLower(strings.TrimSuffix(base, filepath.Ext(base)))
	return strings.Trim(notNameRun.ReplaceAllString(base, "-"), "-")
}

// attachmentRequest reads everything attach needs from the command line.
func (in *invocation) attachmentRequest(file string) (repo.Attachment, []byte, error) {
	var a repo.Attachment
	description, ok := in.flag("--description")
	if !ok {
		return a, nil, failf("--description is required, it says what the file shows")
	}
	var err error
	if a.Description, err = in.normalized("--description", description); err != nil {
		return a, nil, err
	}
	if a.Description == "" {
		return a, nil, failf("the description must not be empty")
	}
	name, hasName := in.flag("--name")
	typ, hasType := in.flag("--type")
	if file == "-" && !(hasName && hasType) {
		return a, nil, failf("reading the file from standard input needs --name and --type")
	}
	if !hasName {
		name = attachmentName(file)
	}
	if !repo.ValidName(name) {
		return a, nil, failf("invalid attachment name %q, use --name", name)
	}
	if !hasType {
		if typ, ok = mediaTypes[strings.ToLower(filepath.Ext(file))]; !ok {
			return a, nil, failf("the type of %q is unknown, use --type", file)
		}
	}
	if !repo.ValidMediaType(typ) {
		return a, nil, failf("invalid media type %q, use lowercase without parameters", typ)
	}
	a.Name, a.Type = name, typ

	var data []byte
	if file == "-" {
		if in.stdin {
			return a, nil, failf("standard input can only be read once per command")
		}
		in.stdin = true
		data, err = io.ReadAll(in.env.Stdin)
	} else {
		if !filepath.IsAbs(file) {
			file = filepath.Join(in.env.Dir, file)
		}
		data, err = os.ReadFile(file)
	}
	if err != nil {
		return a, nil, failf("read the file to attach: %v", err)
	}
	a.Hash = repo.FileHash(data)
	return a, data, nil
}

func named(name string) func(repo.Attachment) bool {
	return func(a repo.Attachment) bool { return a.Name == name }
}

// put replaces the attachment of the same name or adds it.
func put(list []repo.Attachment, a repo.Attachment) []repo.Attachment {
	if i := slices.IndexFunc(list, named(a.Name)); i >= 0 {
		list[i] = a
		return list
	}
	list = append(list, a)
	repo.SortAttachments(list)
	return list
}

func runAttach(ctx context.Context, in *invocation) (*result, error) {
	const form = "attach <id> <file> --description <text> [--content] [--name <name>] " +
		"[--type <type>] -m <message>"
	if err := in.wantArgs(2, 2, form); err != nil {
		return nil, err
	}
	message, err := in.message(true)
	if err != nil {
		return nil, err
	}
	attachment, data, err := in.attachmentRequest(in.args[1])
	if err != nil {
		return nil, err
	}
	binding := in.has("--content")
	o, err := in.write(ctx, message, func(m *mutation) error {
		old, err := current(m.repo, in.args[0])
		if err != nil {
			return err
		}
		req := old.Clone()
		content := repo.ContentAttachments(req.Content)
		// A binding attachment must never turn into an illustration by accident.
		switch {
		case binding && slices.ContainsFunc(req.Attachments, named(attachment.Name)):
			return failf("%q is an illustration, detach it first or attach without --content",
				attachment.Name)
		case !binding && slices.ContainsFunc(content, named(attachment.Name)):
			return failf("%q is a binding attachment, detach it first or add --content",
				attachment.Name)
		case binding:
			repo.SetContentAttachments(req.Content, put(content, attachment))
		default:
			req.Attachments = put(req.Attachments, attachment)
		}
		// A file in attachments/ is never written twice.
		if _, ok := req.Files[attachment.Hash]; !ok {
			m.files[repo.AttachmentPath(req.ID, attachment.Hash)] = data
		}
		return m.put(old, req)
	})
	if err != nil {
		return nil, err
	}
	in.nothingToDo(o)
	return writeResult(o, true), nil
}

func runDetach(ctx context.Context, in *invocation) (*result, error) {
	if err := in.wantArgs(2, 2, "detach <id> <name> -m <message>"); err != nil {
		return nil, err
	}
	message, err := in.message(true)
	if err != nil {
		return nil, err
	}
	name := in.args[1]
	o, err := in.write(ctx, message, func(m *mutation) error {
		old, err := current(m.repo, in.args[0])
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(repo.ContentAttachments(old.Content), named(name)) &&
			!slices.ContainsFunc(old.Attachments, named(name)) {
			return failf("there is no attachment %q", name)
		}
		req := old.Clone()
		repo.SetContentAttachments(req.Content,
			slices.DeleteFunc(repo.ContentAttachments(req.Content), named(name)))
		req.Attachments = slices.DeleteFunc(req.Attachments, named(name))
		return m.put(old, req)
	})
	if err != nil {
		return nil, err
	}
	in.nothingToDo(o)
	return writeResult(o, true), nil
}
