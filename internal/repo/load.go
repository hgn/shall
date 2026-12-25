package repo

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// ReadDir takes a snapshot of the working tree below root.
func ReadDir(root string) (Snapshot, error) {
	snap := Snapshot{}
	read := func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		var data []byte
		if d.Type().IsRegular() {
			if data, err = os.ReadFile(path); err != nil {
				return err
			}
		}
		snap[filepath.ToSlash(rel)] = data
		return nil
	}
	for _, top := range []string{ConfigFile, RequirementsDir} {
		if err := filepath.WalkDir(filepath.Join(root, top), read); err != nil {
			return nil, fmt.Errorf("read repository: %w", err)
		}
	}
	return snap, nil
}
