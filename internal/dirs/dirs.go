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

// IsDirectory reports whether the path names a directory. It follows
// symbolic links. A path that does not exist is not a directory. Any
// other failure is an error.
func IsDirectory(path string) (bool, error) {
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
	isDirectory, err := IsDirectory(path)
	if err != nil {
		return "", err
	}
	if !isDirectory {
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
func Walk(ctx context.Context, root string, visit func(path string) error) error {
	queue := []string{root}
	for len(queue) > 0 {
		err := ctx.Err()
		if err != nil {
			return err
		}
		directory := queue[0]
		queue = queue[1:]
		entries, err := os.ReadDir(directory)
		if err != nil {
			if directory == root {
				return err
			}
			continue
		}
		err = visit(directory)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if entry.IsDir() && !strings.HasPrefix(entry.Name(), hiddenPrefix) {
				queue = append(queue, filepath.Join(directory, entry.Name()))
			}
		}
	}
	return nil
}
