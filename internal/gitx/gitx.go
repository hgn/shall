// Package gitx runs the git program for the few things Shall needs.
package gitx

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Repo is a Git working tree.
type Repo struct{ Dir string }

func (r Repo) run(ctx context.Context, stdin string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", r.Dir}, args...)...)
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
	top, err := Repo{dir}.line(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return Repo{}, fmt.Errorf("not inside a Git working tree: %w", err)
	}
	return Repo{top}, nil
}

// Init creates a Git repository in the existing directory.
func (r Repo) Init(ctx context.Context) error {
	_, err := r.run(ctx, "", "init", "--quiet")
	return err
}

// Author returns the Git author as "Name <email>" and the author date.
func (r Repo) Author(ctx context.Context) (string, time.Time, error) {
	ident, err := r.line(ctx, "var", "GIT_AUTHOR_IDENT")
	if err != nil {
		return "", time.Time{}, fmt.Errorf("no Git author identity: %w", err)
	}
	end := strings.LastIndexByte(ident, '>')
	fields := strings.Fields(ident[end+1:])
	if end < 0 || len(fields) != 2 {
		return "", time.Time{}, fmt.Errorf("cannot parse the Git identity %q", ident)
	}
	seconds, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("cannot parse the Git date %q: %w", fields[0], err)
	}
	return ident[:end+1], time.Unix(seconds, 0).UTC(), nil
}

const lockTimeout = 10 * time.Second

// Lock keeps other write commands out of the repository until unlock is called.
func (r Repo) Lock(ctx context.Context) (unlock func(), err error) {
	dir, err := r.line(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "shall.lock"), os.O_CREATE|os.O_RDWR, 0o666)
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}
	// Agents work in parallel, so wait a moment for the other command to finish.
	deadline := time.After(lockTimeout)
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
		case <-deadline:
			f.Close()
			return nil, errors.New("another shall command is writing to this repository")
		case <-time.After(20 * time.Millisecond):
		}
	}
	return func() { f.Close() }, nil
}

// CheckClean fails if a write command must not run.
func (r Repo) CheckClean(ctx context.Context) error {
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
	// Tracked changes anywhere would end up in the commit. Untracked files only
	// matter where Shall keeps its data.
	tracked, err := r.run(ctx, "", "status", "--porcelain", "--untracked-files=no")
	if err != nil {
		return err
	}
	untracked, err := r.run(ctx, "", "ls-files", "--others", "--", "shall.toml", "requirements")
	if err != nil {
		return err
	}
	if len(tracked) > 0 || len(untracked) > 0 {
		var files []string
		for _, l := range strings.Split(strings.TrimRight(string(tracked), "\n"), "\n") {
			if l != "" {
				files = append(files, strings.TrimSpace(l))
			}
		}
		for _, l := range strings.Fields(string(untracked)) {
			files = append(files, "?? "+l)
		}
		return fmt.Errorf("the working tree has uncommitted changes:\n  %s",
			strings.Join(files, "\n  "))
	}
	return nil
}

// Commit writes the files and commits exactly them. On failure the files and the
// index are put back as they were.
func (r Repo) Commit(ctx context.Context, files map[string][]byte, message string) (
	commit string, err error,
) {
	paths := make([]string, 0, len(files))
	previous := map[string][]byte{}
	var createdDirs []string
	staged, committed := false, false
	for p := range files {
		paths = append(paths, p)
	}
	defer func() {
		if err == nil || committed {
			return
		}
		// The rollback has to run even if ctx was cancelled.
		ctx := context.WithoutCancel(ctx)
		var errs []error
		if staged {
			_, e := r.run(ctx, "", append([]string{"reset", "--quiet", "--"}, paths...)...)
			if e != nil {
				// There is no HEAD to reset to before the first commit.
				_, e2 := r.run(ctx, "", append([]string{"rm", "--cached", "--quiet",
					"--ignore-unmatch", "--"}, paths...)...)
				if e2 != nil {
					errs = append(errs, e, e2)
				}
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
	if _, err = r.run(ctx, message, "commit", "--quiet", "--cleanup=verbatim", "-F", "-"); err != nil {
		return "", err
	}
	committed = true
	return r.line(context.WithoutCancel(ctx), "rev-parse", "HEAD")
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
