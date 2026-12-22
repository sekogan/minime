package main

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/jsonstore"
	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/store"
)

const (
	ticketFile  = "tickets/PROJ-1.json"
	sessionFile = "sessions/free.json"
	allTickets  = `{"id":"PROJ-1","title":"fix it","type":"Bug","kind":"bug","priority":"blocker","sessions":[` +
		`{"id":"tied","work_dir":"/work","name":"a name","prompt_head":"a prompt","state":"stopped",` +
		`"state_since":"2026-12-11T09:00:00.123456789Z","last_seen_at":"2026-12-11T10:00:00+02:00","instance_id":"",` +
		`"log_offset":42,"transcript_tail":[{"role":"user","text":"fix\nit"},{"role":"assistant","text":"Done."}],` +
		`"has_stopped_during_turn":true,"priority":"minor"}]}`
	oldSession  = `{"id":"free","state":"stopped"}`
	liveSession = `{"id":"free","state":"ready","instance_id":"instance-1"}`
	testTimeout = time.Minute
)

func writeOldData(t *testing.T, files map[string]string) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "it's data")
	for name, content := range files {
		path := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	}
	return root
}

func oldData() map[string]string {
	return map[string]string{ticketFile: allTickets, sessionFile: oldSession}
}

func loadOld(root string) (*model.Model, error) {
	oldStore, err := jsonstore.New(root)
	if err != nil {
		return nil, err
	}
	return oldStore.Load(context.Background())
}

func loadNew(t *testing.T, root string) *model.Model {
	t.Helper()
	newStore, err := store.New(root)
	require.NoError(t, err)
	loaded, err := newStore.Load(context.Background())
	require.NoError(t, err)
	return loaded
}

func readFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if entry.IsDir() {
			files[name] = "directory"
			return nil
		}
		content, err := os.ReadFile(path)
		if name != "lock" {
			files[name] = string(content)
		}
		return err
	}))
	return files
}

func TestImportMovesAllData(t *testing.T) {
	t.Parallel()
	root := writeOldData(t, oldData())
	require.NoError(t, os.Mkdir(filepath.Join(root, workName), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(root, workName, databaseName), []byte("left"), 0o600))
	wanted, err := loadOld(root)
	require.NoError(t, err)

	imported, err := importStore(context.Background(), root, testTimeout)
	require.NoError(t, err)
	require.Equal(t, counts{tickets: 1, sessions: 2}, imported)
	loaded := loadNew(t, root)
	require.Equal(t, wanted.Tickets(), loaded.Tickets())
	require.Equal(t, withStoredTimes(wanted.Sessions()), loaded.Sessions())
	tied, exists := loaded.Session("tied")
	require.True(t, exists)
	newStore, err := store.New(root)
	require.NoError(t, err)
	tail, err := newStore.TranscriptTail(context.Background(), "tied")
	require.NoError(t, err)
	require.Equal(t, []model.TranscriptMessage{
		{Role: model.MessageRoleUser, Text: "fix\nit"},
		{Role: model.MessageRoleAssistant, Text: "Done."},
	}, tail)
	freeTail, err := newStore.TranscriptTail(context.Background(), "free")
	require.NoError(t, err)
	require.Empty(t, freeTail)
	require.Equal(t, time.Date(2026, 12, 11, 9, 0, 0, 123000000, time.UTC), tied.StateSince)
	require.Equal(t, time.Date(2026, 12, 11, 8, 0, 0, 0, time.UTC), tied.LastSeenAt)
	for name, content := range oldData() {
		backup, err := os.ReadFile(filepath.Join(root, backupName, name))
		require.NoError(t, err)
		require.Equal(t, content, string(backup))
	}
	require.NoDirExists(t, filepath.Join(root, workName))
	_, err = loadOld(root)
	require.ErrorContains(t, err, guardName)

	_, err = importStore(context.Background(), root, testTimeout)
	require.ErrorIs(t, err, errExists)
	require.NotContains(t, err.Error(), "mv ")
}

func TestImportOfFreeSessionsAlone(t *testing.T) {
	t.Parallel()
	root := writeOldData(t, map[string]string{sessionFile: oldSession})
	imported, err := importStore(context.Background(), root, testTimeout)
	require.NoError(t, err)
	require.Equal(t, counts{sessions: 1}, imported)
	_, err = loadOld(root)
	require.ErrorContains(t, err, guardName)
}

func TestFailedImportChangesNothing(t *testing.T) {
	t.Parallel()
	for name, testCase := range map[string]struct {
		file    string
		content string
		wanted  string
	}{
		"live session":      {file: sessionFile, content: liveSession, wanted: "free"},
		"broken old file":   {file: ticketFile, content: `{"id":`, wanted: ticketFile},
		"existing database": {file: databaseName, content: "database", wanted: databaseName},
		"stale WAL file":    {file: databaseName + "-wal", content: "old", wanted: databaseName + "-wal"},
		"stale shared file": {file: databaseName + "-shm", content: "old", wanted: databaseName + "-shm"},
		"existing backup":   {file: backupName + "/file", content: "backup", wanted: backupName},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			files := oldData()
			files[testCase.file] = testCase.content
			root := writeOldData(t, files)
			before := readFiles(t, root)
			_, err := importStore(context.Background(), root, testTimeout)
			require.ErrorContains(t, err, testCase.wanted)
			require.Equal(t, before, readFiles(t, root))
		})
	}
}

func TestImportNeedsOldData(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "missing")
	_, err := importStore(context.Background(), missing, testTimeout)
	require.ErrorIs(t, err, fs.ErrNotExist)
	require.NoDirExists(t, missing)

	empty := t.TempDir()
	_, err = importStore(context.Background(), empty, testTimeout)
	require.ErrorIs(t, err, errNoOldData)
	require.NoFileExists(t, filepath.Join(empty, "lock"))
}

func TestImportDoesNotWaitForeverForTheLock(t *testing.T) {
	t.Parallel()
	root := writeOldData(t, oldData())
	oldStore, err := jsonstore.New(root)
	require.NoError(t, err)
	require.NoError(t, oldStore.Update(context.Background(), func(*model.Model) error {
		_, err := importStore(context.Background(), root, 50*time.Millisecond)
		require.ErrorIs(t, err, context.DeadlineExceeded)
		return nil
	}))
	require.NoFileExists(t, filepath.Join(root, databaseName))
}

func TestPrintedCommandsFinishAnInterruptedImport(t *testing.T) {
	t.Parallel()
	for name, prepare := range map[string]func(root string) error{
		"nothing moved": func(string) error { return nil },
		"tickets moved": func(root string) error {
			err := os.Mkdir(filepath.Join(root, backupName), 0o700)
			if err != nil {
				return err
			}
			return os.Rename(filepath.Join(root, ticketsName), filepath.Join(root, backupName, ticketsName))
		},
		"only the guard is missing": func(root string) error {
			err := moveOldFiles(root)
			if err != nil {
				return err
			}
			return os.RemoveAll(filepath.Join(root, ticketsName))
		},
		"the guard is missing in its directory": func(root string) error {
			err := moveOldFiles(root)
			if err != nil {
				return err
			}
			return os.Remove(filepath.Join(root, ticketsName, guardName))
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := writeOldData(t, oldData())
			m, err := loadOld(root)
			require.NoError(t, err)
			require.NoError(t, store.Create(context.Background(), root, m))
			require.NoError(t, prepare(root))

			require.ErrorIs(t, checkDirectory(root), errExists)
			commands, err := commandsLeft(root)
			require.NoError(t, err)
			for _, command := range commands {
				output, err := exec.Command("sh", "-c", command).CombinedOutput()
				require.NoError(t, err, "%s: %s", command, output)
			}
			for name, content := range oldData() {
				backup, err := os.ReadFile(filepath.Join(root, backupName, name))
				require.NoError(t, err)
				require.Equal(t, content, string(backup))
			}
			require.DirExists(t, filepath.Join(root, ticketsName, guardName))
			commands, err = commandsLeft(root)
			require.NoError(t, err)
			require.Empty(t, commands)
		})
	}
}
