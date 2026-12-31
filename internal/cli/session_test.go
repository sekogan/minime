package cli

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/bridge"
	"github.com/sekogan/minime/internal/model"
)

const (
	linkInstance  model.InstanceID = "a1b2c3d4"
	linkSessionID model.SessionID  = "2ab00538-5f0e-4c4b-9d43-0e6a8f6f1c11"
	linkKey                        = "PROJ-1234"
	linkTitle                      = "Login timeout on retry"
)

func TestSessionIDComesFromTheVariableOfClaudeCode(t *testing.T) {
	t.Parallel()
	sessionID, err := readSessionID(lookupIn(map[string]string{sessionIDVariable: string(linkSessionID)}))
	require.NoError(t, err)
	require.Equal(t, linkSessionID, sessionID)
}

func TestMissingSessionIDIsAnErrorThatNamesTheVariable(t *testing.T) {
	t.Parallel()
	for _, environment := range []map[string]string{{}, {sessionIDVariable: ""}} {
		_, err := readSessionID(lookupIn(environment))
		require.ErrorIs(t, err, errUnsetVariable, "%v", environment)
		require.ErrorContains(t, err, sessionIDVariable)
	}
}

// linkFixture is a bridge directory. The last session that started there is
// not the one that runs the commands.
type linkFixture struct {
	root      *bridge.Root
	bridgeDir string
}

func newLinkFixture(t *testing.T) linkFixture {
	t.Helper()
	root := bridge.NewRoot(t.TempDir())
	dir, err := root.CreateBridge(linkInstance)
	require.NoError(t, err)
	hook := `{"hook_event_name":"SessionStart","session_id":"another-session","source":"startup"}`
	require.NoError(t, reportHook(dir, strings.NewReader(hook), time.Now()))
	return linkFixture{root: root, bridgeDir: dir}
}

// loggedEvents returns the events of linkInstance. Its log has no bad line.
func loggedEvents(t *testing.T, root *bridge.Root) []model.SessionEvent {
	t.Helper()
	lines, _, err := root.Lines(linkInstance, 0)
	require.NoError(t, err)
	events := model.ValidEvents(lines)
	require.Len(t, events, len(lines))
	return events
}

func (f linkFixture) events(t *testing.T) []model.SessionEvent {
	t.Helper()
	return loggedEvents(t, f.root)
}

func TestLinkTicketRecordsEachCharacterOfTheID(t *testing.T) {
	t.Parallel()
	for _, id := range []string{linkKey, "proj-1234", "group/project#5", "a b", "50%", "-7", "--title", "\u0451"} {
		f := newLinkFixture(t)
		var output bytes.Buffer
		require.NoError(t, linkTicket(&output, linkSessionID, f.bridgeDir, id, time.Now()))
		require.Equal(t, fmt.Sprintf("Requested a link to ticket %q.\n", id), output.String())

		events := f.events(t)
		require.Len(t, events, 2)
		linked, ok := events[1].(model.TicketLinkedEvent)
		require.True(t, ok, "%T", events[1])
		require.Equal(t, linkSessionID, linked.SessionID)
		require.Equal(t, model.TicketID(id), linked.TicketID)
	}
}

func TestLinkTicketChecksTheTicketID(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	require.ErrorIs(t, linkTicket(&bytes.Buffer{}, linkSessionID, f.bridgeDir, "PROJ-1\x1b[31m", time.Now()), model.ErrInvalidTicketID)
	require.Len(t, f.events(t), 1)
	require.NoError(t, linkTicket(&bytes.Buffer{}, linkSessionID, f.bridgeDir, " PROJ-1\n", time.Now()))
	require.Equal(t, model.TicketID("PROJ-1"), f.events(t)[1].(model.TicketLinkedEvent).TicketID)
}

func TestLinkTicketNeedsOneTicketID(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	for _, id := range []string{"", " \t"} {
		require.ErrorIs(t, linkTicket(&bytes.Buffer{}, linkSessionID, f.bridgeDir, id, time.Now()), model.ErrMissingInput, "%q", id)
	}
	require.Len(t, f.events(t), 1)
	for _, args := range [][]string{
		{"session", "link-ticket"},
		{"session", "link-ticket", "PROJ-1", "PROJ-2"},
	} {
		err := Run(context.Background(), args, &bytes.Buffer{})
		require.ErrorIs(t, err, errWrongArgumentCount, "%q", args)
	}
}

func TestGoToSessionRecordsTheIDAndSaysOnlyWhatItRequested(t *testing.T) {
	t.Parallel()
	for typed, id := range map[string]string{linkKey: linkKey, "#(id) 'x'": "#(id) 'x'", " a b\n": "a b"} {
		f := newLinkFixture(t)
		var output bytes.Buffer
		require.NoError(t, goToSession(&output, linkSessionID, f.bridgeDir, []string{"--ticket", typed}, time.Now()))
		require.Equal(t, fmt.Sprintf("Requested to go to the most recently used session of ticket %q.\n", id), output.String())

		events := f.events(t)
		require.Len(t, events, 2)
		requested, ok := events[1].(model.GoToSessionRequestedEvent)
		require.True(t, ok, "%T", events[1])
		require.Equal(t, linkSessionID, requested.SessionID)
		require.Equal(t, model.TicketID(id), requested.TicketID)
	}
}

func TestGoToSessionWithBadArgumentsRecordsNothing(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	for _, test := range []struct {
		args []string
		want error
	}{
		{nil, model.ErrMissingInput},
		{[]string{"--ticket", ""}, model.ErrMissingInput},
		{[]string{"--ticket", " \t"}, model.ErrMissingInput},
		{[]string{"--ticket", "PROJ-1\x1b[31m"}, model.ErrInvalidTicketID},
		{[]string{"--ticket"}, errBadFlag},
		{[]string{"--help"}, errBadFlag},
		{[]string{"--ticket", "PROJ-1", "--help"}, errBadFlag},
		{[]string{"--ticket", "PROJ-1", "--status", "open"}, errBadFlag},
		{[]string{"PROJ-1"}, errUnexpectedArguments},
		{[]string{"--ticket", "PROJ-1", "PROJ-2"}, errUnexpectedArguments},
	} {
		var output bytes.Buffer
		err := goToSession(&output, linkSessionID, f.bridgeDir, test.args, time.Now())
		require.ErrorIs(t, err, test.want, "%q", test.args)
		require.Empty(t, output.String(), "%q", test.args)
	}
	require.Len(t, f.events(t), 1)
}

func TestUnlinkTicketAppendsTheUnlinkTicketLineOfTheSession(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	var output bytes.Buffer
	require.NoError(t, unlinkTicket(&output, linkSessionID, f.bridgeDir, time.Now()))
	require.Equal(t, "Requested to unlink this session from its ticket.\n", output.String())

	events := f.events(t)
	require.Len(t, events, 2)
	unlinked, ok := events[1].(model.TicketUnlinkedEvent)
	require.True(t, ok, "%T", events[1])
	require.Equal(t, linkSessionID, unlinked.SessionID)
}

func TestUnlinkTicketTakesNoArguments(t *testing.T) {
	t.Parallel()
	err := Run(context.Background(), []string{"session", "unlink-ticket", "PROJ-1"}, &bytes.Buffer{})
	require.ErrorIs(t, err, errWrongArgumentCount)
}

func (f linkFixture) setPriority(t *testing.T, typed string) error {
	t.Helper()
	return setSessionPriority(&bytes.Buffer{}, linkSessionID, f.bridgeDir, typed, time.Now())
}

func TestPriorityAppendsThePriorityLineOfTheSession(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	var output bytes.Buffer
	require.NoError(t, setSessionPriority(&output, linkSessionID, f.bridgeDir, "critical", time.Now()))
	require.Equal(t, "Requested the priority critical for this session.\n", output.String())

	events := f.events(t)
	require.Len(t, events, 2)
	set, ok := events[1].(model.PrioritySetEvent)
	require.True(t, ok, "%T", events[1])
	require.Equal(t, linkSessionID, set.SessionID)
	require.Equal(t, model.PriorityCritical, set.Priority)
}

func TestPriorityAcceptsAnyCase(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	require.NoError(t, f.setPriority(t, " Blocker "))
	events := f.events(t)
	require.Len(t, events, 2)
	require.Equal(t, model.PriorityBlocker, events[1].(model.PrioritySetEvent).Priority)
}

func TestUnknownPriorityFailsAndAppendsNothing(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	err := f.setPriority(t, "urgent")
	require.ErrorIs(t, err, model.ErrUnknownPriority)
	for _, priority := range model.Priorities {
		require.ErrorContains(t, err, string(priority))
	}
	require.Len(t, f.events(t), 1)
}

func TestPriorityNeedsOneValue(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	require.ErrorIs(t, f.setPriority(t, "  "), model.ErrMissingInput)
	require.Len(t, f.events(t), 1)
	for _, args := range [][]string{
		{"session", "priority"},
		{"session", "priority", "minor", "major"},
	} {
		err := Run(context.Background(), args, &bytes.Buffer{})
		require.ErrorIs(t, err, errWrongArgumentCount, "%q", args)
	}
}
