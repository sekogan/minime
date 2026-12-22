package jsonstore

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

const (
	ticketID     model.TicketID   = "PROJ-1"
	tiedID       model.SessionID  = "tied-session"
	freeID       model.SessionID  = "free-session"
	tiedInstance model.InstanceID = "instance-1"
	freeInstance model.InstanceID = "instance-2"
)

var startTime = time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)

func newStore(t *testing.T, root string) *Store {
	t.Helper()
	store, err := New(root)
	require.NoError(t, err)
	return store
}

func addTicketAndTwoSessions(m *model.Model) error {
	err := m.AddTicket(model.Ticket{ID: ticketID, Title: "fix it", Type: "Bug", Kind: model.TicketKindBug})
	if err != nil {
		return err
	}
	err = m.StartSession(tiedID, "/work/tied", ticketID, "", tiedInstance, startTime)
	if err != nil {
		return err
	}
	err = m.StartSession(freeID, "/work/free", model.NoTicket, "", freeInstance, startTime)
	if err != nil {
		return err
	}
	return m.Apply(freeInstance, model.WorkStartedEvent{
		EventHeader: model.EventHeader{Time: startTime.Add(time.Minute), SessionID: freeID},
		SessionName: "a name",
		PromptHead:  "a prompt",
	})
}

func readDirectoryTree(t *testing.T, root string) map[string]string {
	t.Helper()
	files := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		relativePath, err := filepath.Rel(root, path)
		files[relativePath] = string(content)
		return err
	})
	require.NoError(t, err)
	return files
}

func sessionIDsInTicketFile(t *testing.T, path string) []model.SessionID {
	t.Helper()
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	var record struct {
		Sessions []struct {
			ID model.SessionID `json:"id"`
		} `json:"sessions"`
	}
	require.NoError(t, json.Unmarshal(content, &record))
	var ids []model.SessionID
	for _, session := range record.Sessions {
		ids = append(ids, session.ID)
	}
	return ids
}

func TestNewRejectsAnEmptyDirectory(t *testing.T) {
	t.Parallel()
	_, err := New("")
	require.ErrorIs(t, err, errMissingRoot)
}

func TestLoadOfAnEmptyStoreReturnsAnEmptyModel(t *testing.T) {
	t.Parallel()
	loaded, err := newStore(t, filepath.Join(t.TempDir(), "minime")).Load(context.Background())
	require.NoError(t, err)
	require.Empty(t, loaded.Tickets())
	require.Empty(t, loaded.Sessions())
}

func TestStoreReadsBackWhatItWrote(t *testing.T) {
	t.Parallel()
	store := newStore(t, t.TempDir())
	var written *model.Model
	err := store.Update(context.Background(), func(m *model.Model) error {
		written = m
		return addTicketAndTwoSessions(m)
	})
	require.NoError(t, err)

	loaded, err := store.Load(context.Background())
	require.NoError(t, err)
	require.Equal(t, written.Tickets(), loaded.Tickets())
	require.Equal(t, written.Sessions(), loaded.Sessions())
}

func TestTiedSessionIsInTheTicketFileAndFreeSessionHasItsOwnFile(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := newStore(t, root)
	require.NoError(t, store.Update(context.Background(), addTicketAndTwoSessions))

	require.Equal(t, []model.SessionID{tiedID}, sessionIDsInTicketFile(t, filepath.Join(root, "tickets", "PROJ-1.json")))
	require.FileExists(t, filepath.Join(root, "sessions", "free-session.json"))
	require.NoFileExists(t, filepath.Join(root, "sessions", "tied-session.json"))
	require.FileExists(t, filepath.Join(root, "lock"))
}

func TestTieMovesTheSessionIntoTheTicketFile(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := newStore(t, root)
	require.NoError(t, store.Update(context.Background(), addTicketAndTwoSessions))
	err := store.Update(context.Background(), func(m *model.Model) error {
		return m.Apply(freeInstance, model.TicketTiedEvent{
			EventHeader: model.EventHeader{Time: startTime.Add(2 * time.Minute), SessionID: freeID},
			Ticket:      model.Ticket{ID: ticketID},
		})
	})
	require.NoError(t, err)

	require.ElementsMatch(t, []model.SessionID{tiedID, freeID}, sessionIDsInTicketFile(t, filepath.Join(root, "tickets", "PROJ-1.json")))
	require.NoFileExists(t, filepath.Join(root, "sessions", "free-session.json"))
}

func TestUntieMovesTheSessionIntoItsOwnFile(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := newStore(t, root)
	require.NoError(t, store.Update(context.Background(), addTicketAndTwoSessions))
	err := store.Update(context.Background(), func(m *model.Model) error {
		return m.Apply(tiedInstance, model.TicketUntiedEvent{
			EventHeader: model.EventHeader{Time: startTime.Add(2 * time.Minute), SessionID: tiedID},
		})
	})
	require.NoError(t, err)

	require.Empty(t, sessionIDsInTicketFile(t, filepath.Join(root, "tickets", "PROJ-1.json")))
	require.FileExists(t, filepath.Join(root, "sessions", "tied-session.json"))
}

func TestTicketFileWinsOverTheOwnFileOfASession(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := newStore(t, root)
	require.NoError(t, store.Update(context.Background(), addTicketAndTwoSessions))
	ownFile := filepath.Join(root, "sessions", "free-session.json")
	staleContent, err := os.ReadFile(ownFile)
	require.NoError(t, err)
	require.NoError(t, store.Update(context.Background(), func(m *model.Model) error {
		return m.Apply(freeInstance, model.TicketTiedEvent{
			EventHeader: model.EventHeader{Time: startTime.Add(2 * time.Minute), SessionID: freeID},
			Ticket:      model.Ticket{ID: ticketID},
		})
	}))
	require.NoError(t, os.WriteFile(ownFile, staleContent, 0o600))

	loaded, err := store.Load(context.Background())
	require.NoError(t, err)
	session, exists := loaded.Session(freeID)
	require.True(t, exists)
	require.Equal(t, ticketID, session.TicketID)

	require.NoError(t, store.Update(context.Background(), func(*model.Model) error { return nil }))
	require.NoFileExists(t, ownFile)
}

func TestUpdateThatChangesNothingWritesNothing(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := newStore(t, root)
	require.NoError(t, store.Update(context.Background(), addTicketAndTwoSessions))
	ticketFile := filepath.Join(root, "tickets", "PROJ-1.json")
	past := startTime.Add(-time.Hour)
	require.NoError(t, os.Chtimes(ticketFile, past, past))

	require.NoError(t, store.Update(context.Background(), func(m *model.Model) error {
		return m.MarkSeen(freeID, startTime.Add(time.Hour))
	}))
	info, err := os.Stat(ticketFile)
	require.NoError(t, err)
	require.True(t, info.ModTime().Equal(past))
}

func TestErrorInsideUpdateWritesNothing(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	store := newStore(t, root)
	require.NoError(t, store.Update(context.Background(), addTicketAndTwoSessions))
	before := readDirectoryTree(t, root)
	errChange := errors.New("change failed")

	err := store.Update(context.Background(), func(m *model.Model) error {
		require.NoError(t, m.AddTicket(model.Ticket{ID: "PROJ-2"}))
		m.StopSessionsNotIn(nil, startTime.Add(time.Hour))
		return errChange
	})
	require.ErrorIs(t, err, errChange)
	require.Equal(t, before, readDirectoryTree(t, root))
}

func TestTwoStoreUsersAtOnceDoNotLoseAChange(t *testing.T) {
	t.Parallel()
	const (
		users          = 4
		updatesPerUser = 25
	)
	root := t.TempDir()
	require.NoError(t, newStore(t, root).Update(context.Background(), addTicketAndTwoSessions))

	var group sync.WaitGroup
	errs := make(chan error, users*updatesPerUser)
	for range users {
		store := newStore(t, root)
		group.Go(func() {
			for range updatesPerUser {
				errs <- store.Update(context.Background(), func(m *model.Model) error {
					session, _ := m.SessionOfInstance(tiedInstance)
					m.AdvanceLog(tiedInstance, session.LogOffset+1)
					return nil
				})
			}
		})
	}
	group.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	loaded, err := newStore(t, root).Load(context.Background())
	require.NoError(t, err)
	session, exists := loaded.Session(tiedID)
	require.True(t, exists)
	require.Equal(t, model.LogOffset(users*updatesPerUser), session.LogOffset)
}

func TestWaitForTheLockEndsWithTheContext(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	holding := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	holder := newStore(t, root)
	go func() {
		done <- holder.Update(context.Background(), func(*model.Model) error {
			close(holding)
			<-release
			return nil
		})
	}()
	<-holding

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := newStore(t, root).Load(ctx)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	err = newStore(t, root).Update(ctx, func(*model.Model) error { return nil })
	require.ErrorIs(t, err, context.DeadlineExceeded)

	close(release)
	require.NoError(t, <-done)
}

func TestTicketFileWithoutAKindLoadsAsTheOtherKind(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	path := filepath.Join(root, "tickets", "PROJ-9.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(`{"id":"PROJ-9","title":"t","type":"Bug","sessions":[]}`), 0o600))
	loaded, err := newStore(t, root).Load(context.Background())
	require.NoError(t, err)
	ticket, exists := loaded.Ticket("PROJ-9")
	require.True(t, exists)
	require.Equal(t, model.TicketKindOther, ticket.Kind)
}

func TestLoadRejectsABrokenStore(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		path    string
		content string
	}{
		"name does not match the ID":  {path: "sessions/other.json", content: `{"id":"free-session","state":"stopped"}`},
		"broken JSON":                 {path: "tickets/PROJ-9.json", content: `{"id":`},
		"invalid session":             {path: "sessions/x.json", content: `{"id":"x","state":"ready"}`},
		"bad free session priority":   {path: "sessions/x.json", content: `{"id":"x","state":"stopped","priority":"urgent"}`},
		"bad tied session priority":   {path: "tickets/PROJ-9.json", content: `{"id":"PROJ-9","sessions":[{"id":"x","state":"stopped","priority":"urgent"}]}`},
		"ticket in a file of another": {path: "tickets/PROJ-1.json", content: `{"id":"PROJ-2","sessions":[]}`},
		"unknown ticket kind":         {path: "tickets/PROJ-9.json", content: `{"id":"PROJ-9","kind":"chore","sessions":[]}`},
		"unknown ticket priority":     {path: "tickets/PROJ-9.json", content: `{"id":"PROJ-9","priority":"urgent","sessions":[]}`},
	}
	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := t.TempDir()
			path := filepath.Join(root, testCase.path)
			require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
			require.NoError(t, os.WriteFile(path, []byte(testCase.content), 0o600))
			_, err := newStore(t, root).Load(context.Background())
			require.Error(t, err)
			require.Contains(t, err.Error(), root)
		})
	}
}

func TestUpdateRejectsAnIDThatIsNoFileName(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for _, id := range []model.TicketID{"../PROJ-1", ".hidden"} {
		err := newStore(t, root).Update(context.Background(), func(m *model.Model) error {
			return m.AddTicket(model.Ticket{ID: id})
		})
		require.ErrorIs(t, err, errBadFileName)
	}
	require.NoDirExists(t, filepath.Join(root, "tickets"))
}

func TestStoreReadsBackTheTranscriptTailAndTheStopDuringATurn(t *testing.T) {
	t.Parallel()
	store := newStore(t, t.TempDir())
	tail := []model.TranscriptMessage{
		{Role: model.MessageRoleUser, Text: "fix it\nnow"},
		{Role: model.MessageRoleAssistant, Text: "\x1b[31mDone.\x1b[0m ё"},
	}
	var written *model.Model
	err := store.Update(context.Background(), func(m *model.Model) error {
		written = m
		err := addTicketAndTwoSessions(m)
		if err != nil {
			return err
		}
		err = m.Apply(tiedInstance, model.TurnEndedEvent{
			EventHeader:    model.EventHeader{Time: startTime.Add(time.Minute), SessionID: tiedID},
			TranscriptTail: tail,
		})
		if err != nil {
			return err
		}
		m.StopSessionsNotIn([]model.InstanceID{tiedInstance}, startTime.Add(2*time.Minute))
		return nil
	})
	require.NoError(t, err)

	loaded, err := store.Load(context.Background())
	require.NoError(t, err)
	require.Equal(t, written.Sessions(), loaded.Sessions())
	tied, exists := loaded.Session(tiedID)
	require.True(t, exists)
	require.Equal(t, tail, loaded.NewTranscriptTails()[tied.ID])
	free, exists := loaded.Session(freeID)
	require.True(t, exists)
	require.True(t, free.HasStoppedDuringTurn)

	require.NoError(t, store.Update(context.Background(), func(m *model.Model) error {
		return m.MarkSeen(tiedID, startTime.Add(time.Hour))
	}))
	loaded, err = store.Load(context.Background())
	require.NoError(t, err)
	require.Equal(t, tail, loaded.NewTranscriptTails()[tied.ID])
}

func TestSessionFileWithoutNewerFieldsLoadsWithEmptyValues(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	path := filepath.Join(root, "sessions", "old.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	content := `{"id":"old","work_dir":"/work","name":"","prompt_head":"","state":"stopped",` +
		`"state_since":"2026-12-11T09:00:00Z","last_seen_at":"2026-12-11T09:00:00Z","instance_id":"","log_offset":0}`
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	loaded, err := newStore(t, root).Load(context.Background())
	require.NoError(t, err)
	session, exists := loaded.Session("old")
	require.True(t, exists)
	require.Empty(t, loaded.NewTranscriptTails()[session.ID])
	require.False(t, session.HasStoppedDuringTurn)
	require.Equal(t, model.NoPriority, session.Priority)
	require.Empty(t, session.StateBeforeDialog)
}

func TestStoreReadsBackTheStateBeforeADialog(t *testing.T) {
	t.Parallel()
	written, err := model.New(nil, []model.Session{{
		ID: freeID, State: model.StateAsking, StateBeforeDialog: model.StateWaiting, InstanceID: "instance-1",
	}})
	require.NoError(t, err)
	files, err := encodeModel(written)
	require.NoError(t, err)
	store := newStore(t, t.TempDir())
	require.NoError(t, store.write(nil, files))

	loaded, err := store.Load(context.Background())
	require.NoError(t, err)
	session, exists := loaded.Session(freeID)
	require.True(t, exists)
	require.Equal(t, model.StateWaiting, session.StateBeforeDialog)
}

func TestStoreReadsBackTheSessionPriority(t *testing.T) {
	t.Parallel()
	written, err := model.New(
		[]model.Ticket{{ID: ticketID, Title: "fix it", Type: "Bug", Kind: model.TicketKindBug}},
		[]model.Session{
			{ID: tiedID, TicketID: ticketID, State: model.StateStopped, Priority: model.PriorityBlocker},
			{ID: freeID, State: model.StateStopped, Priority: model.PriorityMinor},
		})
	require.NoError(t, err)
	files, err := encodeModel(written)
	require.NoError(t, err)
	store := newStore(t, t.TempDir())
	require.NoError(t, store.write(nil, files))

	loaded, err := store.Load(context.Background())
	require.NoError(t, err)
	for _, id := range []model.SessionID{tiedID, freeID} {
		wanted, _ := written.Session(id)
		session, exists := loaded.Session(id)
		require.True(t, exists)
		require.Equal(t, wanted.Priority, session.Priority)
	}
}

func TestStoreReadsBackTheTicketPriority(t *testing.T) {
	t.Parallel()
	for _, priority := range append([]model.Priority{model.NoPriority}, model.Priorities...) {
		written, err := model.New([]model.Ticket{{ID: ticketID, Title: "fix it", Type: "Bug", Kind: model.TicketKindBug, Priority: priority}}, nil)
		require.NoError(t, err)
		files, err := encodeModel(written)
		require.NoError(t, err)
		store := newStore(t, t.TempDir())
		require.NoError(t, store.write(nil, files))

		loaded, err := store.Load(context.Background())
		require.NoError(t, err)
		ticket, exists := loaded.Ticket(ticketID)
		require.True(t, exists)
		require.Equal(t, priority, ticket.Priority)
	}
}

func TestTicketFileWithoutAPriorityLoadsWithoutAPriority(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	path := filepath.Join(root, "tickets", "PROJ-9.json")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(`{"id":"PROJ-9","title":"t","type":"Bug","kind":"bug","sessions":[]}`), 0o600))
	loaded, err := newStore(t, root).Load(context.Background())
	require.NoError(t, err)
	ticket, exists := loaded.Ticket("PROJ-9")
	require.True(t, exists)
	require.Equal(t, model.NoPriority, ticket.Priority)
}

func TestFileWithAnUnknownFieldLoads(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	files := map[string]string{
		"tickets/PROJ-9.json": `{"id":"PROJ-9","title":"t","type":"Bug","kind":"bug","work_dir":"/work","sessions":[]}`,
		"sessions/free.json":  `{"id":"free","state":"stopped","color":"red"}`,
	}
	for name, content := range files {
		path := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	}
	loaded, err := newStore(t, root).Load(context.Background())
	require.NoError(t, err)
	ticket, exists := loaded.Ticket("PROJ-9")
	require.True(t, exists)
	require.Equal(t, "t", ticket.Title)
	_, exists = loaded.Session("free")
	require.True(t, exists)
}

func TestOldIdleStateLoadsAsReadyAndIsWrittenAsReady(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	files := map[string]string{
		"tickets/PROJ-9.json": `{"id":"PROJ-9","title":"t","type":"Bug","kind":"bug","sessions":[` +
			`{"id":"tied","state":"idle","instance_id":"instance-1"}]}`,
		"sessions/free.json": `{"id":"free","state":"idle","instance_id":"instance-2"}`,
	}
	for name, content := range files {
		path := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	}
	store := newStore(t, root)
	loaded, err := store.Load(context.Background())
	require.NoError(t, err)
	for _, id := range []model.SessionID{"tied", "free"} {
		session, exists := loaded.Session(id)
		require.True(t, exists)
		require.Equal(t, model.StateReady, session.State)
	}

	require.NoError(t, store.Update(context.Background(), func(*model.Model) error { return nil }))
	for name := range files {
		content, err := os.ReadFile(filepath.Join(root, name))
		require.NoError(t, err)
		require.NotContains(t, string(content), `"idle"`)
		require.Contains(t, string(content), `"state": "`+string(model.StateReady)+`"`)
	}
}
