// Package gitx runs the git program for the few things Shall needs.
package gitx

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Repo is a Git working tree.
type Repo struct {
	Dir string
	// Unattended keeps Git from asking for a password, which would hang where
	// nobody can answer.
	Unattended bool
}

func (r Repo) run(ctx context.Context, stdin string, args ...string) ([]byte, error) {
	return r.runEnv(ctx, nil, stdin, args...)
}

func (r Repo) runEnv(ctx context.Context, env []string, stdin string, args ...string) (
	[]byte, error,
) {
	cmd := exec.CommandContext(ctx, "git",
		append([]string{"-C", r.Dir, "-c", "core.autocrlf=false"}, args...)...)
	// The hooks installed by shall let its own commits pass by this variable.
	cmd.Env = append(append(cmd.Environ(), "SHALL_COMMIT=1"), env...)
	cmd.Stdin = strings.NewReader(stdin)
	// Git removes its lock files when it is terminated, but not when it is killed.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = strings.TrimSpace(stdout.String())
		}
		return nil, fmt.Errorf("git %s: %w: %s", args[0], err, msg)
	}
	return stdout.Bytes(), nil
}

func (r Repo) line(ctx context.Context, args ...string) (string, error) {
	out, err := r.run(ctx, "", args...)
	return strings.TrimSpace(string(out)), err
}

// TopLevel returns the root of the working tree that contains dir.
func TopLevel(ctx context.Context, dir string) (Repo, error) {
	top, err := Repo{Dir: dir}.line(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return Repo{}, fmt.Errorf("not inside a Git working tree: %w", err)
	}
	return Repo{Dir: top}, nil
}

// Init creates a Git repository in the existing directory. The object format is
// always given, so that the user's configuration does not decide it.
func (r Repo) Init(ctx context.Context, objectFormat string) error {
	_, err := r.run(ctx, "", "init", "--quiet", "--object-format="+objectFormat)
	return err
}

// ObjectFormat returns the hash function of the repository.
func (r Repo) ObjectFormat(ctx context.Context) (string, error) {
	return r.line(ctx, "rev-parse", "--show-object-format")
}

// Identity is the author of the next commit.
type Identity struct {
	Author string // "Name <email>"
	Date   time.Time
	raw    string // the date as Git wrote it, with its time zone
}

// Env fixes the author date of a commit to the one of the identity.
func (i Identity) Env() []string { return []string{"GIT_AUTHOR_DATE=@" + i.raw} }

// Author returns the Git author and the author date.
func (r Repo) Author(ctx context.Context) (Identity, error) {
	ident, err := r.line(ctx, "var", "GIT_AUTHOR_IDENT")
	if err != nil {
		return Identity{}, fmt.Errorf("no Git author identity: %w", err)
	}
	end := strings.LastIndexByte(ident, '>')
	fields := strings.Fields(ident[end+1:])
	if end < 0 || len(fields) != 2 {
		return Identity{}, fmt.Errorf("cannot parse the Git identity %q", ident)
	}
	seconds, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil {
		return Identity{}, fmt.Errorf("cannot parse the Git date %q: %w", fields[0], err)
	}
	return Identity{Author: ident[:end+1], Date: time.Unix(seconds, 0).UTC(),
		raw: fields[0] + " " + fields[1]}, nil
}

// CommonDir returns the Git directory that all worktrees share.
func (r Repo) CommonDir(ctx context.Context) (string, error) {
	return r.line(ctx, "rev-parse", "--path-format=absolute", "--git-common-dir")
}

// Lock keeps other write commands out of the repository, including those in
// other worktrees, until unlock is called. waiting is called if it takes long.
func (r Repo) Lock(ctx context.Context, waiting func()) (unlock func(), err error) {
	dir, err := r.CommonDir(ctx)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "shall.lock"), os.O_CREATE|os.O_RDWR, 0o666)
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}
	long := time.After(5 * time.Second)
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			f.Close()
			return nil, fmt.Errorf("lock the repository: %w", err)
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-long:
			waiting()
		case <-time.After(10 * time.Millisecond):
		}
	}
	return func() { f.Close() }, nil
}

// CheckPending fails if a merge or a similar operation is unfinished.
func (r Repo) CheckPending(ctx context.Context) error {
	dir, err := r.line(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return err
	}
	for _, marker := range []string{
		"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply",
	} {
		_, err := os.Stat(filepath.Join(dir, marker))
		if err == nil {
			return fmt.Errorf("a merge or a similar operation is pending (%s)", marker)
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("look for a pending merge: %w", err)
		}
	}
	return nil
}

// Change is one file with uncommitted changes.
type Change struct {
	State string // as git status writes it, or a description
	Path  string
}

func (c Change) String() string { return c.State + " " + c.Path }

// Changes lists the uncommitted changes below the paths, including new files,
// ignored ones too.
func (r Repo) Changes(ctx context.Context, paths ...string) ([]Change, error) {
	list := func(args ...string) ([]string, error) {
		out, err := r.run(ctx, "", append(append(args, "--"), paths...)...)
		if err != nil {
			return nil, err
		}
		var lines []string
		for _, l := range strings.Split(string(out), "\x00") {
			if l != "" {
				lines = append(lines, l)
			}
		}
		return lines, nil
	}
	status, err := list("status", "--porcelain", "-z", "--untracked-files=no", "--no-renames")
	if err != nil {
		return nil, err
	}
	var changes []Change
	for _, l := range status {
		changes = append(changes, Change{l[:2], l[3:]})
	}
	untracked, err := list("ls-files", "-z", "--others")
	if err != nil {
		return nil, err
	}
	for _, p := range untracked {
		changes = append(changes, Change{"??", p})
	}
	// Git does not report changes to files marked assume-unchanged (lowercase
	// tag) or skip-worktree (S), but restoring would overwrite them.
	tagged, err := list("ls-files", "-z", "-v")
	if err != nil {
		return nil, err
	}
	for _, l := range tagged {
		if tag := l[:1]; tag == "S" || tag != strings.ToUpper(tag) {
			changes = append(changes, Change{"hidden from git status:", l[2:]})
		}
	}
	return changes, nil
}

// HasCommits reports whether HEAD names a commit.
func (r Repo) HasCommits(ctx context.Context) bool {
	_, err := r.run(ctx, "", "rev-parse", "--verify", "--quiet", "HEAD")
	return err == nil
}

// FirstParents returns HEAD and its ancestors along the first parents.
func (r Repo) FirstParents(ctx context.Context) ([]string, error) {
	out, err := r.run(ctx, "", "rev-list", "--first-parent", "HEAD")
	return strings.Fields(string(out)), err
}

// Touching returns the commits after base that changed one of the paths, along
// the first parents, newest first.
func (r Repo) Touching(ctx context.Context, base string, paths ...string) ([]string, error) {
	out, err := r.run(ctx, "", append([]string{"log", "--first-parent", "--format=%H",
		base + "..HEAD", "--"}, paths...)...)
	return strings.Fields(string(out)), err
}

// Subject returns the first line of the message of a commit.
func (r Repo) Subject(ctx context.Context, commit string) (string, error) {
	return r.line(ctx, "show", "--no-patch", "--format=%s", commit)
}

// CommitFrom commits HEAD with the paths as they are in source. It works on an
// index of its own, so that neither the index nor the working tree change if
// the commit fails.
func (r Repo) CommitFrom(ctx context.Context, source, message string, paths ...string) (
	string, error,
) {
	dir, err := r.line(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", err
	}
	index := filepath.Join(dir, "shall-index")
	// Only a command holding the lock uses this file.
	defer os.Remove(index)
	env := []string{"GIT_INDEX_FILE=" + index}
	entries, err := r.run(ctx, "", append([]string{"ls-tree", "-r", "-z", "--full-tree", source,
		"--"}, paths...)...)
	if err != nil {
		return "", err
	}
	steps := []struct {
		stdin string
		args  []string
	}{
		{"", []string{"read-tree", "HEAD"}},
		{"", append([]string{"rm", "-r", "-f", "--cached", "--quiet", "--ignore-unmatch", "--"},
			paths...)},
		{string(entries), []string{"update-index", "-z", "--index-info"}},
		{message, []string{"commit", "--quiet", "--cleanup=verbatim", "-F", "-"}},
	}
	for _, s := range steps {
		if _, err := r.runEnv(ctx, env, s.stdin, s.args...); err != nil {
			return "", err
		}
	}
	return r.line(context.WithoutCancel(ctx), "rev-parse", "HEAD")
}

// Restore makes the index and the working tree below the paths equal to HEAD.
// With discard, new files below the paths are removed as well. Nothing outside
// of the paths is touched.
func (r Repo) Restore(ctx context.Context, discard bool, paths ...string) error {
	if discard {
		// Also removes a symbolic link that took the place of a directory,
		// without following it.
		args := append([]string{"clean", "--quiet", "-f", "-d", "-x", "--"}, paths...)
		if _, err := r.run(ctx, "", args...); err != nil {
			return err
		}
	}
	// One path at a time, in the given order, so that attributes can be put back
	// before the files they apply to.
	for _, p := range paths {
		inIndex, err := r.run(ctx, "", "ls-files", "--", p)
		if err != nil {
			return err
		}
		inHead, err := r.run(ctx, "", "ls-tree", "--name-only", "HEAD", "--", p)
		if err != nil {
			return err
		}
		if len(inIndex) == 0 && len(inHead) == 0 {
			continue // git restore rejects a path that matches nothing
		}
		_, err = r.run(ctx, "", "restore", "--quiet", "--source=HEAD", "--staged", "--worktree",
			"--", p)
		if err != nil {
			return err
		}
	}
	return nil
}

// Commit writes the files and commits exactly them. On failure the files and the
// index are put back as they were.
func (r Repo) Commit(ctx context.Context, files map[string][]byte, message string, env []string) (
	commit string, err error,
) {
	paths := make([]string, 0, len(files))
	previous := map[string][]byte{}
	var createdDirs []string
	staged, committed := false, false
	for p := range files {
		paths = append(paths, p)
	}
	// The index entries as they are now, to put them back exactly.
	entries, err := r.run(ctx, "", append([]string{"ls-files", "--stage", "-z", "--"}, paths...)...)
	if err != nil {
		return "", err
	}
	defer func() {
		if err == nil || committed {
			return
		}
		// The rollback has to run even if ctx was cancelled.
		ctx := context.WithoutCancel(ctx)
		var errs []error
		if staged {
			_, e := r.run(ctx, "", append([]string{"update-index", "--force-remove", "--"},
				paths...)...)
			if e == nil && len(entries) > 0 {
				_, e = r.run(ctx, string(entries), "update-index", "-z", "--index-info")
			}
			if e != nil {
				errs = append(errs, e)
			}
		}
		for p, old := range previous {
			full := filepath.Join(r.Dir, p)
			if old == nil {
				if e := os.Remove(full); e != nil && !errors.Is(e, fs.ErrNotExist) {
					errs = append(errs, e)
				}
			} else if e := os.WriteFile(full, old, 0o666); e != nil {
				errs = append(errs, e)
			}
		}
		for i := len(createdDirs) - 1; i >= 0; i-- {
			if e := os.Remove(createdDirs[i]); e != nil {
				errs = append(errs, e)
			}
		}
		if len(errs) > 0 {
			err = fmt.Errorf("%w (and the rollback failed: %w)", err, errors.Join(errs...))
		}
	}()

	for p, data := range files {
		full := filepath.Join(r.Dir, p)
		old, e := os.ReadFile(full)
		if e != nil && !errors.Is(e, fs.ErrNotExist) {
			return "", e
		}
		made, e := MkdirAll(filepath.Dir(full))
		createdDirs = append(createdDirs, made...)
		if e != nil {
			return "", e
		}
		previous[p] = old
		if e := os.WriteFile(full, data, 0o666); e != nil {
			return "", e
		}
	}
	if _, err = r.run(ctx, "", append([]string{"add", "--force", "--"}, paths...)...); err != nil {
		return "", err
	}
	staged = true
	if err = r.verifyStaged(ctx, files); err != nil {
		return "", err
	}
	// Naming the paths keeps anything else that is staged out of the commit.
	args := append([]string{"commit", "--quiet", "--cleanup=verbatim", "-F", "-", "--"}, paths...)
	if _, err = r.runEnv(ctx, env, message, args...); err != nil {
		return "", err
	}
	committed = true
	return r.line(context.WithoutCancel(ctx), "rev-parse", "HEAD")
}

// verifyStaged fails if Git changed a file on the way into the index, which a
// filter or a rule outside of .gitattributes can still make it do.
func (r Repo) verifyStaged(ctx context.Context, files map[string][]byte) error {
	// One call for all files: a command can write thousands of them.
	out, err := r.run(ctx, "", append([]string{"ls-files", "--stage", "-z", "--"},
		slices.Collect(maps.Keys(files))...)...)
	if err != nil {
		return err
	}
	staged := map[string]string{} // path -> object ID
	for _, record := range strings.Split(string(out), "\x00") {
		info, p, _ := strings.Cut(record, "\t")
		if fields := strings.Fields(info); len(fields) == 3 {
			staged[p] = fields[1]
		}
	}
	for p, data := range files {
		if staged[p] != blobID(data, len(staged[p])) {
			return fmt.Errorf("git would store %s changed, look for filters and attributes "+
				"outside of the repository", p)
		}
	}
	return nil
}

// blobID is the object ID of a file with these bytes. The length of another ID
// of the repository tells its hash function.
func blobID(data []byte, length int) string {
	h := sha1.New()
	if length == 2*sha256.Size {
		h = sha256.New()
	}
	fmt.Fprintf(h, "blob %d\x00", len(data))
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil))
}

// MkdirAll is os.MkdirAll that returns the directories it created, outermost
// first.
func MkdirAll(dir string) ([]string, error) {
	var missing []string
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(d); err == nil {
			break
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		missing = append([]string{d}, missing...)
	}
	for i, d := range missing {
		if err := os.Mkdir(d, 0o777); err != nil {
			return missing[:i], err
		}
	}
	return missing, nil
}

// Resolve returns the complete ID of the commit that rev names.
func (r Repo) Resolve(ctx context.Context, rev string) (string, error) {
	id, err := r.line(ctx, "rev-parse", "--verify", "--quiet", "--end-of-options", rev+"^{commit}")
	if err != nil {
		return "", fmt.Errorf("unknown or ambiguous commit or branch %q", rev)
	}
	return id, nil
}

// CommitsByID returns the commits whose ID is or starts with id. Nothing else
// that Git understands counts, no name and no expression, see
// 6c424574-2fa8-413f-99dd-69c2ebdfe540:
// 78989a239e42ddbf4b3f3a5342e7e7d69de527361eb019b9238c97039bd585bb.
func (r Repo) CommitsByID(ctx context.Context, id string) ([]string, error) {
	if len(id) < 4 || strings.Trim(id, "0123456789abcdef") != "" {
		return nil, nil
	}
	out, err := r.run(ctx, "", "rev-parse", "--disambiguate="+id)
	if err != nil {
		return nil, err
	}
	var commits []string
	for _, object := range strings.Fields(string(out)) {
		kind, err := r.line(ctx, "cat-file", "-t", object)
		if err != nil {
			return nil, err
		}
		if kind == "commit" {
			commits = append(commits, object)
		}
	}
	return commits, nil
}

// Short returns the abbreviation Git finds unique for a commit, of at least four
// characters. For a commit that is not there these are the first four.
func (r Repo) Short(ctx context.Context, commit string) string {
	short, err := r.line(ctx, "rev-parse", "--verify", "--quiet", "--short=4", commit+"^{commit}")
	if err != nil {
		return commit[:min(4, len(commit))]
	}
	return short
}

// Tree returns the files of a commit below the given paths. Anything that is not
// a regular file has a nil value.
func (r Repo) Tree(ctx context.Context, commit string, paths ...string) (map[string][]byte, error) {
	out, err := r.run(ctx, "", append([]string{"ls-tree", "-r", "-z", "--full-tree", commit, "--"},
		paths...)...)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	var names []string
	var objects strings.Builder
	for _, record := range strings.Split(string(out), "\x00") {
		meta, name, ok := strings.Cut(record, "\t")
		if !ok {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) != 3 || !strings.HasPrefix(fields[0], "100") {
			files[name] = nil
			continue
		}
		names = append(names, name)
		objects.WriteString(fields[2] + "\n")
	}
	if len(names) == 0 {
		return files, nil
	}
	blobs, err := r.run(ctx, objects.String(), "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	br := bufio.NewReader(bytes.NewReader(blobs))
	for _, name := range names {
		header, err := br.ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("git cat-file: %w", err)
		}
		fields := strings.Fields(header)
		if len(fields) != 3 {
			return nil, fmt.Errorf("git cat-file: unexpected header %q", header)
		}
		size, err := strconv.Atoi(fields[2])
		if err != nil {
			return nil, fmt.Errorf("git cat-file: %w", err)
		}
		data := make([]byte, size+1) // followed by a newline
		if _, err := io.ReadFull(br, data); err != nil {
			return nil, fmt.Errorf("git cat-file: %w", err)
		}
		files[name] = data[:size]
	}
	return files, nil
}
