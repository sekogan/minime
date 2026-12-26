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

var (
	ErrNotDirectory = errors.New("not a directory")
	ErrNotAllowed   = errors.New("the directory is not inside an allowed directory")
	errRelativePath = errors.New("the path is not absolute")
)

// IsDir reports whether the path names a directory. It follows symbolic
// links. A path that does not exist is not a directory.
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

// Resolve returns the path of a directory without symbolic links, as
// "pwd -P" does. A path that is missing or not a directory is an error
// that wraps ErrNotDirectory.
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

// ResolveAllowed returns the path of a directory without symbolic links if
// the directory is one of allowedDirs or is inside one of them. Otherwise
// the error wraps ErrNotAllowed. The path and the allowed directories must be
// absolute.
//
// A ".." in the path removes the element before it, even if that is a
// symbolic link. A symbolic link in allowedDirs allows the directory that it
// leads to. A path that is missing or not a directory is an error that wraps
// ErrNotDirectory. A missing allowed directory allows nothing.
func ResolveAllowed(path string, allowedDirs []string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("%w: %q", errRelativePath, path)
	}
	resolvedDir, err := Resolve(filepath.Clean(path))
	if err != nil {
		return "", err
	}
	var errs []error
	for _, allowedDir := range allowedDirs {
		resolvedAllowedDir, err := Resolve(allowedDir)
		if errors.Is(err, ErrNotDirectory) {
			continue
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if isInside(resolvedDir, resolvedAllowedDir) {
			return resolvedDir, nil
		}
	}
	return "", errors.Join(fmt.Errorf("%w: %q", ErrNotAllowed, resolvedDir), errors.Join(errs...))
}

func isInside(dir, parentDir string) bool {
	relativeDir, err := filepath.Rel(parentDir, dir)
	return err == nil && filepath.IsLocal(relativeDir)
}

// Walk calls visit for the root and for every directory under it, level by
// level. It skips hidden directories, symbolic links and directories that
// it cannot read. A root that it cannot read is an error. Walk stops with
// the error of visit or of the context.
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
