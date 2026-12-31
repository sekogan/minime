package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/bridge"
	"github.com/sekogan/minime/internal/errorlog"
	"github.com/sekogan/minime/internal/model"
)

const (
	senderInstance = model.InstanceID("k3f9")
	senderID       = model.SessionID("sender")
	foreignID      = model.SessionID("foreign")
	knownTicketID  = model.TicketID("PROJ-1")
)

// lineFixture is a tracker with the real store and the real bridge. senderID
// runs in senderInstance and foreignID in another one.
type lineFixture struct {
	pendingFixture
	logPath    string
	allowedDir string
	now        time.Time
}

func newLineFixture(t *testing.T) lineFixture {
	t.Helper()
	ctx := context.Background()
	f := lineFixture{pendingFixture: newPendingFixture(t, 0), allowedDir: t.TempDir(), now: time.Now()}
	require.NoError(t, f.store.AddTicket(ctx, model.Ticket{ID: knownTicketID}))
	for instanceID, sessionID := range map[model.InstanceID]model.SessionID{senderInstance: senderID, "m2x7": foreignID} {
		session, instance, err := model.NewSession(sessionID, "/work", model.NoTicket, "", instanceID, f.now)
		require.NoError(t, err)
		require.NoError(t, f.store.Update(ctx, func() error {
			return errors.Join(f.store.AddInstance(ctx, instance), f.store.AddSession(ctx, session))
		}))
		_, err = f.bridges.CreateBridge(instanceID)
		require.NoError(t, err)
		f.windows.live[instanceID] = model.NoTicket
	}
	f.logPath = filepath.Join(f.bridgesDir, string(senderInstance), bridge.LogFileName)
	f.tracker = newTracker(f.store, filepath.Dir(f.bridgesDir), []string{f.allowedDir}, 2, f.windows, droppingNavigator{}, errorlog.New(f.store, noStatusLine{}))
	return f
}

// appendText fails if the file does not exist.
func appendText(t *testing.T, path, text string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	require.NoError(t, err)
	_, err = file.WriteString(text)
	require.NoError(t, err)
	require.NoError(t, file.Close())
}

func (f lineFixture) refreshAndList(t *testing.T) []model.UserFacingError {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, f.tracker.Refresh(ctx, f.now))
	listed, err := errorlog.New(f.store, noStatusLine{}).List(ctx, f.now)
	require.NoError(t, err)
	return listed
}

// fields are the fields of a log line. A nil value removes a field.
type fields map[string]any

// line returns a line of the sender with the changes.
func (f lineFixture) line(t *testing.T, event string, changes ...fields) string {
	t.Helper()
	line := fields{"time": f.now, "session": senderID, "event": event}
	switch event {
	case "add-session":
		maps.Copy(line, fields{"key": "k", "directory": f.allowedDir, "prompt": "p"})
	case "sync-ticket":
		maps.Copy(line, fields{"ticket": "X", "title": "t", "type": "Bug", "kind": "bug", "created": f.now, "updated": f.now})
	case "goto-session", "link-ticket":
		line["ticket"] = knownTicketID
	case "priority":
		line["priority"] = "minor"
	}
	for _, change := range changes {
		maps.Copy(line, change)
	}
	maps.DeleteFunc(line, func(_ string, value any) bool { return value == nil })
	text, err := json.Marshal(line)
	require.NoError(t, err)
	return string(text)
}

func TestEachBadLineGivesItsText(t *testing.T) {
	t.Parallel()
	const badTime, foreign = "the time of the request is wrong", "the request names a session of another window"
	file := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	fromForeign, late := fields{"session": foreignID}, fields{"time": time.Now().Add(time.Hour)}
	early := fields{"time": time.Unix(-1, 0)}
	state := fields{"state": "ready", "in-turn": false}
	for event, tests := range map[string][]struct {
		change fields
		want   string
	}{
		"add-session": {
			{fields{"directory": "/"}, "Cannot add a session in /: the directory is not allowed"},
			{fields{"directory": "/no such"}, "Cannot add a session in /no such: the directory does not exist"},
			{fields{"directory": file}, "Cannot add a session in " + file + ": the directory does not exist"},
			{fields{"directory": "/a\x00"}, "Cannot add a session in /a\x00: the directory is not accessible"},
			{fields{"directory": "a/b"}, "Cannot add a session in a/b: the directory is not a full path"},
			{fields{"directory": nil}, "Cannot add a session: the directory is missing"},
			{fields{"prompt": nil}, "Cannot add a session: the prompt is missing"},
			{fields{"prompt": strings.Repeat("p", model.MaxInitialPromptBytes+1)}, "Cannot add a session: the prompt is too long"},
			{fields{"prompt": "\x1b"}, "Cannot add a session: the prompt has characters that are not allowed"},
			{fields{"key": nil}, "Cannot add a session: the request is not valid"},
			{fields{"key": "a\nb"}, "Cannot add a session: the request is not valid"},
			{fields{"key": strings.Repeat("k", model.MaxSessionKeyBytes+1)}, "Cannot add a session: the request is not valid"},
			{fields{"ticket": "PROJ-404"}, "Cannot add a session: ticket PROJ-404 is unknown"},
			{fields{"ticket": " "}, "Cannot add a session: the ticket ID is not valid"},
			{late, "Cannot add a session: " + badTime},
			{early, "Cannot add a session: " + badTime},
			{fromForeign, "Cannot add a session: " + foreign},
		},
		"goto-session": {
			{late, "Cannot go to ticket PROJ-1: " + badTime},
			{early, "Cannot go to ticket PROJ-1: " + badTime},
			{fromForeign, "Cannot go to ticket PROJ-1: " + foreign},
			{fields{"ticket": "a\u200bb"}, "Cannot go to a ticket: the ticket ID is not valid"},
		},
		"link-ticket": {
			{fields{"ticket": "PROJ-404"}, "Cannot link to ticket PROJ-404: the ticket is unknown"},
			{fields{"ticket": nil}, "Cannot link to a ticket: the ticket ID is not valid"},
			{fromForeign, "Cannot link to ticket PROJ-1: " + foreign},
		},
		"unlink-ticket": {
			{fromForeign, "Cannot unlink from the ticket: " + foreign},
		},
		"sync-ticket": {
			{fields{"title": nil}, "Cannot sync ticket X: the title is missing"},
			{fields{"type": nil}, "Cannot sync ticket X: the type is missing"},
			{fields{"kind": nil}, "Cannot sync ticket X: the type is unknown"},
			{fields{"kind": "chore"}, "Cannot sync ticket X: the type is unknown"},
			{fields{"priority": "urgent"}, "Cannot sync ticket X: the priority is unknown"},
			{fields{"created": nil}, "Cannot sync ticket X: the creation time is missing"},
			{fields{"updated": nil}, "Cannot sync ticket X: the update time is missing"},
			{fields{"created": time.Now().Add(time.Hour)}, "Cannot sync ticket X: the creation time is wrong"},
			{fields{"updated": time.Now().Add(time.Hour)}, "Cannot sync ticket X: the update time is wrong"},
			{fields{"ticket": " "}, "Cannot sync a ticket: the ticket ID is not valid"},
		},
		"priority": {
			{fields{"priority": "urgent"}, `Cannot set the priority to "urgent": the priority is unknown`},
			{fields{"priority": nil}, "Cannot set the priority: the priority is missing"},
			{fromForeign, "Cannot set the priority: " + foreign},
		},
		"start": {
			{fields{"state": "ready", "in-turn": false, "source": "odd", "session": "new"}, "Cannot show a new session: Claude Code started it in an unknown way"},
			{fields{"state": "ready", "in-turn": false, "source": "clear", "session": foreignID}, "Cannot show a new session: it exists already"},
			{state, "Cannot update the state of the session: the data is not valid"},
			{fields{"state": "ready", "in-turn": false, "source": "clear", "previous": fields{}}, "Cannot update the state of the session: the data is not valid"},
		},
		"state": {
			{nil, "Cannot update the state of the session: the data is not valid"},
			{fields{"state": "stopped", "in-turn": false}, "Cannot update the state of the session: the data is not valid"},
		},
		"turn-end": {
			{fields{"state": "ready", "in-turn": false, "transcript-tail": []fields{{"role": "tool", "text": "x"}}}, "Cannot update the state of the session: the data is not valid"},
		},
		"pause": {{nil, `Cannot read a request: "pause" is unknown`}},
		"end": {
			{fields{"color": "red"}, "Cannot read a request: the data is damaged"},
			{fields{"name": 7}, "Cannot read a request: the data is damaged"},
			{fields{"time": nil}, "Cannot read a request: the data is not complete"},
			{fields{"session": nil}, "Cannot read a request: the data is not complete"},
			{fields{"event": nil}, "Cannot read a request: the data is not complete"},
			{state, "Cannot read a request: the data is not valid"},
		},
	} {
		for i, test := range tests {
			t.Run(fmt.Sprintf("%s %d", event, i), func(t *testing.T) {
				t.Parallel()
				f := newLineFixture(t)
				line := f.line(t, event, test.change)
				appendText(t, f.logPath, line+"\n")
				listed := f.refreshAndList(t)
				require.Len(t, listed, 1)
				require.Equal(t, test.want, listed[0].Text)
				require.Equal(t, model.NewUserFacingError(senderInstance, "", "x", "", line, f.now).RawData, listed[0].RawData)
				require.Equal(t, senderInstance, listed[0].InstanceID)
				require.Equal(t, f.now.UnixMilli(), listed[0].LastAt.UnixMilli())
				require.Contains(t, []model.SessionID{senderID, ""}, listed[0].SessionID)
				if strings.Contains(line, string(foreignID)) {
					require.Empty(t, listed[0].SessionID)
				}
			})
		}
	}
}

func TestDamagedLinesAndTheLimitsOfPendingSessionsGiveTheirTexts(t *testing.T) {
	t.Parallel()
	f := newLineFixture(t)
	appendText(t, f.logPath, "not JSON \xff\n\n"+f.line(t, "end")+"{}\n")
	for _, key := range []string{"first", "over the share"} {
		appendText(t, f.logPath, f.line(t, "add-session", fields{"key": key})+"\n")
	}
	appendText(t, f.logPath, "not JSON\n")
	listed := f.refreshAndList(t)
	require.Len(t, listed, 2)
	require.Equal(t, "Cannot read a request: the data is damaged", listed[0].Text)
	require.Equal(t, 4, listed[0].Count)
	require.Equal(t, "not JSON", listed[0].RawData)
	require.NotEmpty(t, listed[0].Cause)
	require.Equal(t, "Cannot add a session: this session has too many pending sessions", listed[1].Text)
	require.Equal(t, senderID, listed[1].SessionID)
	require.NoError(t, f.store.AddSession(context.Background(), model.Session{ID: "other", WorkDir: "/work", State: model.StatePending, StateSince: f.now}))

	appendText(t, f.logPath, f.line(t, "add-session", fields{"key": "over the limit"})+"\n")
	require.Equal(t, "Cannot add a session: too many sessions are pending", f.refreshAndList(t)[0].Text)
}

func TestFloodOfBadLinesIsAppliedInOneRefresh(t *testing.T) {
	t.Parallel()
	const (
		count = 20000

		floodTimeout = time.Minute
	)
	f := newLineFixture(t)
	var text strings.Builder
	for i := range count {
		text.WriteString(f.line(t, "link-ticket", fields{"ticket": fmt.Sprintf("PROJ-404-%d", i)}) + "\n")
		text.WriteString("not JSON\n")
	}
	appendText(t, f.logPath, text.String())
	ctx, cancel := context.WithTimeout(context.Background(), floodTimeout)
	defer cancel()
	require.NoError(t, f.tracker.Refresh(ctx, f.now))
	listed := f.refreshAndList(t)
	require.Len(t, listed, 20)
	require.Equal(t, count, listed[0].Count)
	pending, err := f.tracker.PendingInstances(context.Background())
	require.NoError(t, err)
	require.Empty(t, pending)
}
