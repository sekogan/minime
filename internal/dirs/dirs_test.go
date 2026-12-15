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

// makeDirectories creates the directories under the root.
func makeDirectories(t *testing.T, root string, paths ...string) {
	t.Helper()
	for _, path := range paths {
		require.NoError(t, os.MkdirAll(filepath.Join(root, path), 0o700))
	}
}

func walked(t *testing.T, root string) []string {
	t.Helper()
	var paths []string
	err := Walk(context.Background(), root, func(path string) error {
		paths = append(paths, path)
		return nil
	})
	require.NoError(t, err)
	return paths
}

func TestWalkReportsTheRootAndNestedDirectories(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	makeDirectories(t, root, "a/b/c", "d")
	require.NoError(t, os.WriteFile(filepath.Join(root, "a", "file"), nil, 0o600))

	paths := walked(t, root)
	require.ElementsMatch(t, []string{
		root,
		filepath.Join(root, "a"),
		filepath.Join(root, "a", "b"),
		filepath.Join(root, "a", "b", "c"),
		filepath.Join(root, "d"),
	}, paths)
	require.Less(t, slices.Index(paths, filepath.Join(root, "d")), slices.Index(paths, filepath.Join(root, "a", "b")),
		"a directory comes after every directory of the level above it")
}

func TestWalkSkipsHiddenDirectories(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	makeDirectories(t, root, ".hidden/inner", "shown/.cache")

	require.Equal(t, []string{root, filepath.Join(root, "shown")}, walked(t, root))
}

func TestWalkDoesNotFollowASymbolicLinkToADirectory(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	target := t.TempDir()
	makeDirectories(t, target, "inside")
	require.NoError(t, os.Symlink(target, filepath.Join(root, "link")))

	require.Equal(t, []string{root}, walked(t, root))
}

func TestWalkSkipsADirectoryThatItCannotRead(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	makeDirectories(t, root, "locked/inner", "open")
	locked := filepath.Join(root, "locked")
	require.NoError(t, os.Chmod(locked, 0o000))
	t.Cleanup(func() { require.NoError(t, os.Chmod(locked, 0o700)) })

	require.Equal(t, []string{root, filepath.Join(root, "open")}, walked(t, root))
}

func TestWalkFailsOnARootThatItCannotRead(t *testing.T) {
	t.Parallel()
	err := Walk(context.Background(), filepath.Join(t.TempDir(), "missing"), func(string) error { return nil })
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestWalkStopsWithTheErrorOfVisit(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	makeDirectories(t, root, "a", "b")
	visits := 0
	err := Walk(context.Background(), root, func(string) error {
		visits++
		return errStop
	})
	require.ErrorIs(t, err, errStop)
	require.Equal(t, 1, visits)
}

func TestWalkStopsWhenTheContextEnds(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	makeDirectories(t, root, "a", "b")
	ctx, cancel := context.WithCancel(context.Background())
	visits := 0
	err := Walk(ctx, root, func(string) error {
		visits++
		cancel()
		return nil
	})
	require.ErrorIs(t, err, context.Canceled)
	require.Equal(t, 1, visits)
}

func TestIsDirectoryTellsADirectoryFromOtherPaths(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	makeDirectories(t, root, "directory")
	file := filepath.Join(root, "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	require.NoError(t, os.Symlink(filepath.Join(root, "directory"), filepath.Join(root, "link")))

	for path, isWanted := range map[string]bool{
		filepath.Join(root, "directory"): true,
		filepath.Join(root, "link"):      true,
		file:                             false,
		filepath.Join(root, "missing"):   false,
		filepath.Join(file, "below"):     false,
	} {
		isDirectory, err := IsDirectory(path)
		require.NoError(t, err, path)
		require.Equal(t, isWanted, isDirectory, path)
	}
}

func TestResolveReplacesEverySymbolicLinkByItsTarget(t *testing.T) {
	t.Parallel()
	root, err := Resolve(t.TempDir())
	require.NoError(t, err)
	makeDirectories(t, root, "real/project")
	require.NoError(t, os.Symlink(filepath.Join(root, "real"), filepath.Join(root, "link")))
	resolved, err := Resolve(filepath.Join(root, "link", "project"))
	require.NoError(t, err)
	require.Equal(t, filepath.Join(root, "real", "project"), resolved)
}

func TestResolveFailsOnAPathThatIsNotADirectory(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	file := filepath.Join(root, "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	require.NoError(t, os.Symlink(file, filepath.Join(root, "link")))
	for _, path := range []string{file, filepath.Join(root, "link"), filepath.Join(root, "missing"), filepath.Join(file, "below")} {
		_, err := Resolve(path)
		require.ErrorIs(t, err, ErrNotDirectory, path)
	}
}
