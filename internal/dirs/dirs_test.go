package dirs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

var errStop = errors.New("stop")

// makeDirectories creates the directories under dir.
func makeDirectories(t *testing.T, dir string, relativeDirs ...string) {
	t.Helper()
	for _, relativeDir := range relativeDirs {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, relativeDir), 0o700))
	}
}

func walked(t *testing.T, rootDir string) []string {
	t.Helper()
	var dirs []string
	err := Walk(context.Background(), rootDir, func(dir string) error {
		dirs = append(dirs, dir)
		return nil
	})
	require.NoError(t, err)
	return dirs
}

func TestWalkReportsTheRootAndNestedDirectories(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	makeDirectories(t, dir, "a/b/c", "d")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a", "file"), nil, 0o600))

	dirs := walked(t, dir)
	require.ElementsMatch(t, []string{
		dir,
		filepath.Join(dir, "a"),
		filepath.Join(dir, "a", "b"),
		filepath.Join(dir, "a", "b", "c"),
		filepath.Join(dir, "d"),
	}, dirs)
	require.Less(t, slices.Index(dirs, filepath.Join(dir, "d")), slices.Index(dirs, filepath.Join(dir, "a", "b")),
		"a directory comes after every directory of the level above it")
}

func TestWalkSkipsHiddenDirectories(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	makeDirectories(t, dir, ".hidden/inner", "shown/.cache")

	require.Equal(t, []string{dir, filepath.Join(dir, "shown")}, walked(t, dir))
}

func TestWalkDoesNotFollowASymbolicLinkToADirectory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	targetDir := t.TempDir()
	makeDirectories(t, targetDir, "inside")
	require.NoError(t, os.Symlink(targetDir, filepath.Join(dir, "link")))

	require.Equal(t, []string{dir}, walked(t, dir))
}

func TestWalkSkipsADirectoryThatItCannotRead(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	makeDirectories(t, dir, "locked/inner", "open")
	lockedDir := filepath.Join(dir, "locked")
	require.NoError(t, os.Chmod(lockedDir, 0o000))
	t.Cleanup(func() { require.NoError(t, os.Chmod(lockedDir, 0o700)) })

	require.Equal(t, []string{dir, filepath.Join(dir, "open")}, walked(t, dir))
}

func TestWalkFailsOnARootThatItCannotRead(t *testing.T) {
	t.Parallel()
	err := Walk(context.Background(), filepath.Join(t.TempDir(), "missing"), func(string) error { return nil })
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestWalkStopsWithTheErrorOfVisit(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	makeDirectories(t, dir, "a", "b")
	visits := 0
	err := Walk(context.Background(), dir, func(string) error {
		visits++
		return errStop
	})
	require.ErrorIs(t, err, errStop)
	require.Equal(t, 1, visits)
}

func TestWalkStopsWhenTheContextEnds(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	makeDirectories(t, dir, "a", "b")
	ctx, cancel := context.WithCancel(context.Background())
	visits := 0
	err := Walk(ctx, dir, func(string) error {
		visits++
		cancel()
		return nil
	})
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 1, visits)
}

func TestIsDirTellsADirectoryFromOtherPaths(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	makeDirectories(t, dir, "directory")
	filePath := filepath.Join(dir, "file")
	require.NoError(t, os.WriteFile(filePath, nil, 0o600))
	require.NoError(t, os.Symlink(filepath.Join(dir, "directory"), filepath.Join(dir, "link")))

	for path, isWanted := range map[string]bool{
		filepath.Join(dir, "directory"):  true,
		filepath.Join(dir, "link"):       true,
		filePath:                         false,
		filepath.Join(dir, "missing"):    false,
		filepath.Join(filePath, "below"): false,
	} {
		isDir, err := IsDir(path)
		require.NoError(t, err, path)
		require.Equal(t, isWanted, isDir, path)
	}
}

func TestResolveReplacesEverySymbolicLinkByItsTarget(t *testing.T) {
	t.Parallel()
	dir, err := Resolve(t.TempDir())
	require.NoError(t, err)
	makeDirectories(t, dir, "real/project")
	require.NoError(t, os.Symlink(filepath.Join(dir, "real"), filepath.Join(dir, "link")))
	resolvedDir, err := Resolve(filepath.Join(dir, "link", "project"))
	require.NoError(t, err)
	require.Equal(t, filepath.Join(dir, "real", "project"), resolvedDir)
}

func TestResolveFailsOnAPathThatIsNotADirectory(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	filePath := filepath.Join(dir, "file")
	require.NoError(t, os.WriteFile(filePath, nil, 0o600))
	require.NoError(t, os.Symlink(filePath, filepath.Join(dir, "link")))
	for _, path := range []string{filePath, filepath.Join(dir, "link"), filepath.Join(dir, "missing"), filepath.Join(filePath, "below")} {
		_, err := Resolve(path)
		require.ErrorIs(t, err, ErrNotDirectory, path)
	}
}

// newResolvedDir returns a temporary directory without links in its path.
func newResolvedDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	return dir
}

func TestResolveAllowedReturnsTheRealPathOfAnAllowedDirectory(t *testing.T) {
	t.Parallel()
	dir := newResolvedDir(t)
	makeDirectories(t, dir, "a/b/c", "a/..b", "other")
	require.NoError(t, os.Symlink(filepath.Join(dir, "a", "b"), filepath.Join(dir, "other", "in")))
	require.NoError(t, os.Symlink(filepath.Join(dir, "a"), filepath.Join(dir, "linked")))
	for path, want := range map[string]string{
		"a":              "a",
		"a/b/c":          "a/b/c",
		"a/..b":          "a/..b",
		"a//b/./c/":      "a/b/c",
		"other/../a/b":   "a/b",
		"other/in/c":     "a/b/c",
		"other/in/../in": "a/b",
		"linked/b":       "a/b",
	} {
		for _, allowedDir := range []string{"a", "linked", "other/../a/"} {
			resolvedDir, err := ResolveAllowed(dir+"/"+path, []string{dir + "/missing", dir + "/" + allowedDir})
			require.NoError(t, err, "%s in %s", path, allowedDir)
			require.Equal(t, filepath.Join(dir, want), resolvedDir, "%s in %s", path, allowedDir)
		}
	}
	resolvedDir, err := ResolveAllowed(dir, []string{"/"})
	require.NoError(t, err)
	require.Equal(t, dir, resolvedDir)
}

func TestResolveAllowedRejectsADirectoryOutsideTheAllowedOnes(t *testing.T) {
	t.Parallel()
	dir := newResolvedDir(t)
	makeDirectories(t, dir, "a/b/inner", "a/bc", "secret")
	require.NoError(t, os.Symlink(filepath.Join(dir, "secret"), filepath.Join(dir, "a", "b", "out")))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "file"), nil, 0o600))
	allowedDirs := []string{filepath.Join(dir, "a", "b"), filepath.Join(dir, "missing"), filepath.Join(dir, "file")}
	for _, path := range []string{"a", "a/bc", "secret", "a/b/out", "a/b/../bc", "a/b/inner/../../..", "."} {
		_, err := ResolveAllowed(dir+"/"+path, allowedDirs)
		require.ErrorIs(t, err, ErrNotAllowed, path)
	}
	for _, none := range [][]string{nil, {}, {filepath.Join(dir, "missing")}} {
		_, err := ResolveAllowed(filepath.Join(dir, "a"), none)
		require.ErrorIs(t, err, ErrNotAllowed, "%q", none)
	}
}

func TestResolveAllowedNeedsAnExistingDirectoryAndAnAbsolutePath(t *testing.T) {
	t.Parallel()
	dir := newResolvedDir(t)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "file"), nil, 0o600))
	require.NoError(t, os.Symlink(filepath.Join(dir, "missing"), filepath.Join(dir, "dangling")))
	for _, name := range []string{"missing", "file", "file/inner", "dangling"} {
		_, err := ResolveAllowed(filepath.Join(dir, name), []string{dir})
		require.ErrorIs(t, err, ErrNotDirectory, name)
	}
	_, err := ResolveAllowed(".", []string{"/"})
	require.ErrorIs(t, err, errRelativePath)
}
