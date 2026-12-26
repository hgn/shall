package gitx

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

func (r Repo) remoteEnv() []string {
	if r.Unattended {
		return []string{"GIT_TERMINAL_PROMPT=0"}
	}
	return nil
}

// exitCode returns the exit code of a failed git process, or -1.
func exitCode(err error) int {
	var e *exec.ExitError
	if errors.As(err, &e) {
		return e.ExitCode()
	}
	return -1
}

// InitBare creates a bare repository in the existing directory.
func (r Repo) InitBare(ctx context.Context, objectFormat string) error {
	_, err := r.run(ctx, "", "init", "--quiet", "--bare", "--object-format="+objectFormat)
	return err
}

// Clone copies the repository at url into target, which r.Dir is the base of.
func (r Repo) Clone(ctx context.Context, url, target string) error {
	_, err := r.run(ctx, "", "clone", "--quiet", "--origin=origin", "--no-recurse-submodules",
		"--config=core.autocrlf=false", "--end-of-options", url, target)
	return err
}

// LsRemote returns the commit of a ref at url, "" if it does not exist there.
func (r Repo) LsRemote(ctx context.Context, url, ref string) (string, error) {
	out, err := r.runEnv(ctx, r.remoteEnv(), "", "ls-remote", "--end-of-options", url, ref)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(out), "\n") {
		if id, name, ok := strings.Cut(line, "\t"); ok && name == ref {
			return id, nil
		}
	}
	return "", nil
}

// Fetch gets the refspecs from url without touching any other ref.
func (r Repo) Fetch(ctx context.Context, url string, refspecs ...string) error {
	_, err := r.runEnv(ctx, r.remoteEnv(), "", append([]string{"fetch", "--quiet", "--no-tags", "--prune",
		"--no-recurse-submodules", "--no-write-fetch-head", "--refmap=", "--end-of-options", url},
		refspecs...)...)
	return err
}

// Push sends a commit to a branch at url. It never overwrites anything there.
func (r Repo) Push(ctx context.Context, url, commit, branch string) error {
	_, err := r.runEnv(ctx, r.remoteEnv(), "", "push", "--quiet", "--no-follow-tags", "--end-of-options", url,
		commit+":refs/heads/"+branch)
	return err
}

// Refs returns the commits of all refs below prefix, keyed by the rest of the
// name.
func (r Repo) Refs(ctx context.Context, prefix string) (map[string]string, error) {
	out, err := r.run(ctx, "", "for-each-ref", "--format=%(objectname) %(refname)", prefix)
	if err != nil {
		return nil, err
	}
	refs := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		id, name, ok := strings.Cut(line, " ")
		if rest, below := strings.CutPrefix(name, prefix); ok && below && rest != "HEAD" {
			refs[rest] = id
		}
	}
	return refs, nil
}

// Ref returns the commit of a ref, "" if there is none.
func (r Repo) Ref(ctx context.Context, name string) (string, error) {
	out, err := r.line(ctx, "rev-parse", "--verify", "--quiet", "--end-of-options", name)
	if exitCode(err) == 1 {
		return "", nil
	}
	return out, err
}

// SetRef points a ref to a commit, or deletes it if the commit is "".
func (r Repo) SetRef(ctx context.Context, name, commit string) error {
	args := []string{"update-ref", name, commit}
	if commit == "" {
		args = []string{"update-ref", "-d", name}
	}
	_, err := r.run(ctx, "", args...)
	return err
}

// Has reports whether the commit is in the repository.
func (r Repo) Has(ctx context.Context, commit string) bool {
	_, err := r.run(ctx, "", "cat-file", "-e", commit+"^{commit}")
	return err == nil
}

// IsAncestor reports whether a is b or one of its ancestors.
func (r Repo) IsAncestor(ctx context.Context, a, b string) (bool, error) {
	_, err := r.run(ctx, "", "merge-base", "--is-ancestor", a, b)
	if exitCode(err) == 1 {
		return false, nil
	}
	return err == nil, err
}

// MergeBase returns a common ancestor of a and b, "" if they have none.
func (r Repo) MergeBase(ctx context.Context, a, b string) (string, error) {
	out, err := r.line(ctx, "merge-base", a, b)
	if exitCode(err) == 1 {
		return "", nil
	}
	return out, err
}

// Count returns the number of commits that rev-list names for the arguments.
func (r Repo) Count(ctx context.Context, args ...string) (int, error) {
	out, err := r.line(ctx, append([]string{"rev-list", "--count"}, args...)...)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(out)
}

// Branch returns the name of the current branch, "" if HEAD is detached.
func (r Repo) Branch(ctx context.Context) (string, error) {
	out, err := r.line(ctx, "symbolic-ref", "--quiet", "--short", "HEAD")
	if exitCode(err) == 1 {
		return "", nil
	}
	return out, err
}

// Config returns a value of the Git configuration, "" if it is not set.
func (r Repo) Config(ctx context.Context, key string) (string, error) {
	out, err := r.line(ctx, "config", "--get", key)
	if exitCode(err) == 1 {
		return "", nil
	}
	return out, err
}

// SetConfig sets a value in the configuration of the repository.
func (r Repo) SetConfig(ctx context.Context, key, value string) error {
	_, err := r.run(ctx, "", "config", key, value)
	return err
}

// SetOrigin makes url the address of the remote origin.
func (r Repo) SetOrigin(ctx context.Context, url string) error {
	old, err := r.Config(ctx, "remote.origin.url")
	if err != nil {
		return err
	}
	if old == "" {
		if err := r.SetConfig(ctx, "remote.origin.fetch",
			"+refs/heads/*:refs/remotes/origin/*"); err != nil {
			return err
		}
	}
	return r.SetConfig(ctx, "remote.origin.url", url)
}

// MergeTree merges the trees of two commits without touching anything and
// returns the tree and the files with conflicts.
func (r Repo) MergeTree(ctx context.Context, ours, theirs string) (string, []string, error) {
	cmd := exec.CommandContext(ctx, "git", "-C", r.Dir, "-c", "core.autocrlf=false",
		"-c", "merge.renames=false", "merge-tree", "--write-tree", "--name-only", "--no-messages",
		"-z", ours, theirs)
	out, err := cmd.Output()
	// Exit code 1 means that there are conflicts, the tree is written anyway.
	if err != nil && exitCode(err) != 1 {
		return "", nil, fmt.Errorf("git merge-tree: %w", err)
	}
	fields := strings.Split(strings.TrimRight(string(out), "\x00"), "\x00")
	return fields[0], slices.Compact(fields[1:]), nil
}

// BuildTree returns base with everything below paths replaced by files.
func (r Repo) BuildTree(ctx context.Context, base string, files map[string][]byte,
	paths ...string) (string, error) {

	dir, err := r.line(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", err
	}
	index := filepath.Join(dir, "shall-index")
	// Only a command holding the lock uses this file.
	defer os.Remove(index)
	env := []string{"GIT_INDEX_FILE=" + index}
	if _, err := r.runEnv(ctx, env, "", "read-tree", base); err != nil {
		return "", err
	}
	// The blobs base has already, so that only new files need a process each.
	known := map[string]string{}
	listing, err := r.runEnv(ctx, env, "", "ls-files", "--stage", "-z")
	if err != nil {
		return "", err
	}
	for _, record := range strings.Split(string(listing), "\x00") {
		if meta, name, ok := strings.Cut(record, "\t"); ok {
			known[name] = strings.Fields(meta)[1]
		}
	}
	old, err := r.Tree(ctx, base, paths...)
	if err != nil {
		return "", err
	}
	if _, err := r.runEnv(ctx, env, "", append([]string{"rm", "-r", "-f", "--cached", "--quiet",
		"--ignore-unmatch", "--"}, paths...)...); err != nil {
		return "", err
	}
	var entries strings.Builder
	for name, data := range files {
		id := known[name]
		if before, ok := old[name]; !ok || before == nil || string(before) != string(data) {
			out, err := r.run(ctx, string(data), "hash-object", "-w", "--no-filters", "--stdin")
			if err != nil {
				return "", err
			}
			id = strings.TrimSpace(string(out))
		}
		fmt.Fprintf(&entries, "100644 %s\t%s\x00", id, name)
	}
	if _, err := r.runEnv(ctx, env, entries.String(), "update-index", "-z",
		"--index-info"); err != nil {
		return "", err
	}
	out, err := r.runEnv(ctx, env, "", "write-tree")
	return strings.TrimSpace(string(out)), err
}

// CommitTree creates a commit for a tree without moving any branch.
func (r Repo) CommitTree(ctx context.Context, tree, message string, env []string,
	parents ...string) (string, error) {

	args := []string{"commit-tree", tree, "-F", "-"}
	for _, p := range parents {
		args = append(args, "-p", p)
	}
	out, err := r.runEnv(ctx, env, message, args...)
	return strings.TrimSpace(string(out)), err
}

// CanMoveTo fails if FastForward to the commit would overwrite local files.
func (r Repo) CanMoveTo(ctx context.Context, commit string) error {
	// Refresh, or files with a new time stamp would look changed.
	if _, err := r.run(ctx, "", "status", "--porcelain", "--untracked-files=no"); err != nil {
		return err
	}
	_, err := r.run(ctx, "", "read-tree", "--dry-run", "-m", "-u", "HEAD", commit)
	return err
}

// FastForward moves the current branch and the working tree to a descendant of
// HEAD. Git leaves both alone if it cannot do that completely.
func (r Repo) FastForward(ctx context.Context, commit string) error {
	_, err := r.run(ctx, "", "merge", "--quiet", "--ff-only", "--no-autostash",
		"--no-verify-signatures", "--no-stat", commit)
	return err
}

// Switch checks out a branch, which is created if create is set.
func (r Repo) Switch(ctx context.Context, branch string, create bool) error {
	args := []string{"switch", "--quiet"}
	if create {
		args = append(args, "--create")
	}
	_, err := r.run(ctx, "", append(args, branch)...)
	return err
}

// AddWorktree checks out a branch in a directory of its own.
func (r Repo) AddWorktree(ctx context.Context, dir, branch string, create bool) error {
	args := []string{"worktree", "add", "--quiet"}
	if create {
		args = append(args, "-b", branch, dir)
	} else {
		args = append(args, dir, branch)
	}
	_, err := r.run(ctx, "", args...)
	return err
}

// ValidBranch reports whether name can be the name of a branch.
func (r Repo) ValidBranch(ctx context.Context, name string) bool {
	_, err := r.run(ctx, "", "check-ref-format", "--branch", name)
	return err == nil && !strings.HasPrefix(name, "-")
}

// RevList returns the commits that rev-list names for the arguments.
func (r Repo) RevList(ctx context.Context, args ...string) ([]string, error) {
	out, err := r.run(ctx, "", append([]string{"rev-list"}, args...)...)
	return strings.Fields(string(out)), err
}

// MergeBases returns all best common ancestors of a and b.
func (r Repo) MergeBases(ctx context.Context, a, b string) ([]string, error) {
	out, err := r.run(ctx, "", "merge-base", "--all", a, b)
	if exitCode(err) == 1 {
		return nil, nil
	}
	return strings.Fields(string(out)), err
}
