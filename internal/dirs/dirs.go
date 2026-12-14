// Package dirs finds directories in the file system.
package dirs

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const hiddenPrefix = "."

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
