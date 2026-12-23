// Package dirs finds directories in the file system.
package dirs

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const hiddenPrefix = "."

// ErrNotDirectory tells that a path does not name a directory.
var ErrNotDirectory = errors.New("not a directory")

// IsDir reports whether the path names a directory. It follows
// symbolic links. A path that does not exist is not a directory. Any
// other failure is an error.
func IsDir(path string) (bool, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return info.IsDir(), nil
}

// Resolve returns the path of a directory with every symbolic link in it
// replaced by its target, as "pwd -P" does. A path that is not a
// directory is an error that wraps ErrNotDirectory. A path that does not
// exist is not a directory.
func Resolve(path string) (string, error) {
	isDir, err := IsDir(path)
	if err != nil {
		return "", err
	}
	if !isDir {
		return "", fmt.Errorf("%w: %q", ErrNotDirectory, path)
	}
	return filepath.EvalSymlinks(path)
}

// Walk calls visit for the root and for every directory under it. It
// goes level by level, so a directory comes before the directories under
// it. It skips hidden directories, whose names start with a dot. It does
// not follow symbolic links. It skips a directory that it cannot read.
// A root that it cannot read is an error. Walk stops with the error of
// visit or of the context.
func Walk(ctx context.Context, rootDir string, visit func(dir string) error) error {
	pendingDirs := []string{rootDir}
	for len(pendingDirs) > 0 {
		err := ctx.Err()
		if err != nil {
			return err
		}
		dir := pendingDirs[0]
		pendingDirs = pendingDirs[1:]
		entries, err := os.ReadDir(dir)
		if err != nil {
			if dir == rootDir {
				return err
			}
			continue
		}
		err = visit(dir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if entry.IsDir() && !strings.HasPrefix(entry.Name(), hiddenPrefix) {
				pendingDirs = append(pendingDirs, filepath.Join(dir, entry.Name()))
			}
		}
	}
	return nil
}
