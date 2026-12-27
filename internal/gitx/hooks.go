package gitx

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
)

// hook rejects commits of the files of shall made with plain Git. Commits that
// do not touch them, a README for example, pass.
const hook = `#!/bin/sh
# Installed by shall: change requirements with shall only.
[ -n "$SHALL_COMMIT" ] && exit 0
git diff --cached --quiet -- shall.toml shall.index .gitattributes requirements snapshots terms && exit 0
echo "shall: the requirements must be committed and merged with shall, not with git" >&2
exit 1
`

// earlierHooks are the hooks that earlier versions installed. Only a file that
// is one of them byte for byte may be replaced, see
// 0d484b02-7b80-4796-9e58-b919947b3d30:
// 5181163a7c85eb05207779a9cd1b2194666905e1b2fcb88eed87a8c9e6ca20a7.
var earlierHooks = []string{
	`#!/bin/sh
# Installed by shall: change requirements with shall only.
[ -n "$SHALL_COMMIT" ] && exit 0
git diff --cached --quiet -- shall.toml shall.index .gitattributes requirements && exit 0
echo "shall: the requirements must be committed and merged with shall, not with git" >&2
exit 1
`,
	`#!/bin/sh
# Installed by shall: change requirements with shall only.
[ -n "$SHALL_COMMIT" ] && exit 0
git diff --cached --quiet -- shall.toml shall.index .gitattributes requirements snapshots && exit 0
echo "shall: the requirements must be committed and merged with shall, not with git" >&2
exit 1
`,
}

var hookNames = []string{"pre-commit", "pre-merge-commit"}

// RenewHooks replaces the hooks that an earlier version installed. A hook
// directory or hook that is a link may be shared and is left alone.
func (r Repo) RenewHooks(ctx context.Context) error {
	common, err := r.CommonDir(ctx)
	if err != nil {
		return err
	}
	dir := filepath.Join(common, "hooks")
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return nil // nothing that was installed
	}
	for _, name := range hookNames {
		if err := renewHook(filepath.Join(dir, name)); err != nil {
			return fmt.Errorf("renew the %s hook: %w", name, err)
		}
	}
	return nil
}

// renewHook replaces one hook at once, so that it is never half written. Its
// mode stays, a hook may have been switched off with it.
func renewHook(path string) (err error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !info.Mode().IsRegular() {
		return nil
	}
	if err != nil {
		return err
	}
	old, err := os.ReadFile(path)
	if err != nil || !slices.Contains(earlierHooks, string(old)) {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".shall-hook-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(f.Name()))
		}
	}()
	_, err = f.WriteString(hook)
	if err := errors.Join(err, f.Chmod(info.Mode().Perm()), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// InstallHooks installs the hooks and returns why it left one out. It never
// overwrites a hook, and never writes into a hook directory that other
// repositories may share.
func (r Repo) InstallHooks(ctx context.Context) ([]string, error) {
	// See b69b853f-5fe9-4a0d-b840-cd2b8d0d45a1:
	// 642717f8f2f3fec2ed89a51f06620ca046e9412fdb515332e578f77ebfc4b22f.
	super, err := r.line(ctx, "rev-parse", "--show-superproject-working-tree")
	if err != nil {
		return nil, err
	}
	if super != "" {
		return []string{"hooks not installed in a Git submodule"}, nil
	}
	configured, err := r.Config(ctx, "core.hooksPath")
	if err != nil {
		return nil, err
	}
	if configured != "" {
		return []string{"hooks not installed, core.hooksPath is set to " + configured}, nil
	}
	common, err := r.CommonDir(ctx)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(common, "hooks")
	if err := os.MkdirAll(dir, 0o777); err != nil {
		return nil, err
	}
	if err := r.RenewHooks(ctx); err != nil {
		return nil, err
	}
	var skipped []string
	for _, name := range hookNames {
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o777)
		if errors.Is(err, fs.ErrExist) {
			if old, e := os.ReadFile(filepath.Join(dir, name)); e != nil || string(old) != hook {
				skipped = append(skipped, "the existing "+name+" hook is kept, shall's is not installed")
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		_, err = f.WriteString(hook)
		if err := errors.Join(err, f.Close()); err != nil {
			return nil, err
		}
	}
	return skipped, nil
}
