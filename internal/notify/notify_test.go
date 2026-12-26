package notify

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	changeTimeout = 10 * time.Second
	quietPeriod   = 100 * time.Millisecond
)

type fixture struct {
	*Watcher
	rootDir  string
	wakePath string
	editPath string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	return newFixtureWithEditPath(t, func(editPath string) error { return os.WriteFile(editPath, nil, 0o600) })
}

func newFixtureWithEditPath(t *testing.T, prepare func(editPath string) error) fixture {
	t.Helper()
	dir := t.TempDir()
	f := fixture{rootDir: filepath.Join(dir, "root"), wakePath: filepath.Join(dir, "wake"), editPath: filepath.Join(dir, "config", "config.yaml")}
	require.NoError(t, os.WriteFile(f.wakePath, nil, 0o600))
	require.NoError(t, os.Mkdir(filepath.Dir(f.editPath), 0o700))
	require.NoError(t, prepare(f.editPath))
	var err error
	f.Watcher, err = New(Config{RootDir: f.rootDir, TouchPath: f.wakePath, EditPath: f.editPath})
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func (f fixture) requireChange(t *testing.T) {
	t.Helper()
	select {
	case <-f.Changes():
	case <-time.After(changeTimeout):
		require.FailNow(t, "no change arrives")
	}
}

func (f fixture) requireNoChange(t *testing.T) {
	t.Helper()
	select {
	case <-f.Changes():
		require.FailNow(t, "a change arrives")
	case <-time.After(quietPeriod):
	}
}

func (f fixture) waitUntilQuiet() {
	for {
		select {
		case <-f.Changes():
		case <-time.After(quietPeriod):
			return
		}
	}
}

func (f fixture) appendLine(t *testing.T, name string) {
	t.Helper()
	file, err := os.OpenFile(filepath.Join(f.rootDir, name, "log"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	require.NoError(t, err)
	_, err = file.WriteString("line\n")
	require.NoError(t, err)
	require.NoError(t, file.Close())
}

// makeDirectory makes a directory in the root. Then it waits until the
// Watcher sees its log.
func (f fixture) makeDirectory(t *testing.T, name string) {
	t.Helper()
	require.NoError(t, os.Mkdir(filepath.Join(f.rootDir, name), 0o700))
	require.Eventually(t, func() bool {
		f.appendLine(t, name)
		select {
		case <-f.Changes():
			return true
		case <-time.After(time.Millisecond):
			return false
		}
	}, changeTimeout, time.Millisecond, "the new directory is watched")
	f.waitUntilQuiet()
}

func TestOnlyAWriteInANewDirectoryIsAChange(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	require.NoError(t, os.Mkdir(filepath.Join(f.rootDir, "a"), 0o700))
	f.requireNoChange(t)
	f.makeDirectory(t, "b")

	f.appendLine(t, "a")
	f.requireChange(t)
}
func TestTouchOfTheFileIsAChangeAndAReadIsNone(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.makeDirectory(t, "a")

	_, err := os.ReadFile(filepath.Join(f.rootDir, "a", "log"))
	require.NoError(t, err)
	f.requireNoChange(t)
	require.NoError(t, os.Chtimes(f.wakePath, time.Now(), time.Now()))
	f.requireChange(t)
}

func TestDeletedDirectoriesComeBack(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	f.makeDirectory(t, "a")

	require.NoError(t, os.RemoveAll(f.rootDir))
	require.Eventually(t, func() bool {
		_, err := os.Stat(f.rootDir)
		return err == nil
	}, changeTimeout, time.Millisecond, "the root directory is there again")
	f.makeDirectory(t, "a")
}

func TestFailedWatchIsAChangeSoThatTheCallerFindsTheError(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	require.NoError(t, os.Remove(f.wakePath))
	f.waitUntilQuiet()
	require.NoError(t, os.Mkdir(filepath.Join(f.rootDir, "a"), 0o700))
	f.requireChange(t)
	require.ErrorIs(t, f.Rescan(), os.ErrNotExist)
}

func replaceFile(t *testing.T, path string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path+".new", nil, 0o600))
	require.NoError(t, os.Rename(path+".new", path))
}

func TestWriteAndReplacementOfTheEditedFileAreChanges(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for range 2 {
		replaceFile(t, f.editPath)
		f.requireChange(t)
		f.waitUntilQuiet()
		require.NoError(t, os.WriteFile(f.editPath, []byte("text"), 0o600))
		f.requireChange(t)
		f.waitUntilQuiet()
	}
	require.NoError(t, os.WriteFile(filepath.Join(filepath.Dir(f.editPath), "other"), nil, 0o600))
	f.requireNoChange(t)
}

func TestEditedFileIsNoChangeUntilItsWriterClosesIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	require.NoError(t, os.Rename(f.editPath, f.editPath+"~"))
	file, err := os.Create(f.editPath)
	require.NoError(t, err)
	_, err = file.WriteString("text")
	require.NoError(t, err)
	f.requireNoChange(t)
	require.NoError(t, file.Close())
	f.requireChange(t)
}

func TestEachLinkAndTheTargetOfTheEditedFileAreWatched(t *testing.T) {
	t.Parallel()
	targetDir, otherDir := t.TempDir(), t.TempDir()
	targetPath, linkPath, otherPath := filepath.Join(targetDir, "real"), filepath.Join(targetDir, "link"), filepath.Join(otherDir, "real")
	require.NoError(t, os.WriteFile(targetPath, nil, 0o600))
	require.NoError(t, os.WriteFile(otherPath, nil, 0o600))
	require.NoError(t, os.Symlink("real", linkPath))
	f := newFixtureWithEditPath(t, func(editPath string) error { return os.Symlink(linkPath, editPath) })

	replaceFile(t, targetPath)
	f.requireChange(t)
	f.waitUntilQuiet()

	require.NoError(t, os.Remove(linkPath))
	require.NoError(t, os.Symlink(otherPath, linkPath))
	f.requireChange(t)
	f.waitUntilQuiet()
	replaceFile(t, otherPath)
	f.requireChange(t)
	f.waitUntilQuiet()

	require.NoError(t, os.Symlink(otherPath, f.editPath+".new"))
	require.NoError(t, os.Rename(f.editPath+".new", f.editPath))
	f.requireChange(t)
	f.waitUntilQuiet()
	replaceFile(t, linkPath)
	f.requireNoChange(t)
}

func TestLinkWithAParentAfterALinkedDirectoryLeadsToItsRealTarget(t *testing.T) {
	t.Parallel()
	parentDir := t.TempDir()
	otherDir, targetPath := filepath.Join(parentDir, "other"), filepath.Join(parentDir, "target")
	require.NoError(t, os.Mkdir(otherDir, 0o700))
	require.NoError(t, os.WriteFile(targetPath, nil, 0o600))
	f := newFixtureWithEditPath(t, func(editPath string) error {
		return errors.Join(
			os.Symlink(otherDir, filepath.Join(filepath.Dir(editPath), "link")),
			os.Symlink("link/../target", editPath),
		)
	})
	replaceFile(t, targetPath)
	f.requireChange(t)
}

func TestRemovalOfADirectoryIsNoChangeAndItsSuccessorIsWatched(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for range 2 {
		f.makeDirectory(t, "a")
		require.NoError(t, os.RemoveAll(filepath.Join(f.rootDir, "a")))
		f.requireNoChange(t)
	}
}

func TestRescanWatchesANewDirectoryOfTheEditedFile(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	require.NoError(t, os.RemoveAll(filepath.Dir(f.editPath)))
	f.requireNoChange(t)
	require.NoError(t, os.Mkdir(filepath.Dir(f.editPath), 0o700))
	require.NoError(t, f.Rescan())
	replaceFile(t, f.editPath)
	f.requireChange(t)
}
