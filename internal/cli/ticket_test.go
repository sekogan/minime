package cli

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/bridge"
	"github.com/sekogan/minime/internal/errorlog"
	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/store"
	"github.com/sekogan/minime/internal/tmux"
	"github.com/sekogan/minime/internal/track"
)

var syncNow = time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)

// syncArguments returns valid arguments of "mm ticket sync". Each change
// replaces the value of its flag. A flag with the value "" is left out.
func syncArguments(id string, changes map[string]string) []string {
	args := []string{id}
	for _, option := range [][2]string{
		{titleFlag, linkTitle},
		{typeFlag, "Bug"},
		{kindFlag, "bug"},
		{createdFlag, "2026-12-01T09:18:00.250+01:00"},
		{updatedFlag, "2026-12-02T10:00:00Z"},
		{priorityFlag, ""},
	} {
		value := option[1]
		if changed, ok := changes[option[0]]; ok {
			value = changed
		}
		if value != "" {
			args = append(args, "--"+option[0], value)
		}
	}
	return args
}

func TestSyncArgumentsDescribeTheTicket(t *testing.T) {
	t.Parallel()
	want := model.Ticket{
		ID: linkKey, Title: linkTitle, Type: "Bug", Kind: model.TicketKindBug,
		CreatedAt: time.Date(2026, 12, 1, 8, 18, 0, 250_000_000, time.UTC),
		UpdatedAt: time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC),
	}
	for _, priority := range append([]model.Priority{model.NoPriority}, model.Priorities...) {
		ticket, err := parseTicket(syncArguments(linkKey, map[string]string{priorityFlag: string(priority)}), syncNow)
		require.NoError(t, err)
		ticket.CreatedAt, ticket.UpdatedAt = ticket.CreatedAt.UTC(), ticket.UpdatedAt.UTC()
		want.Priority = priority
		require.Equal(t, want, ticket)
	}
}

func TestSyncKeepsAnyTicketID(t *testing.T) {
	t.Parallel()
	for _, id := range []string{"proj-1", "#17", "group/project!5", "a b", "-7", "--odd", "\u0451"} {
		ticket, err := parseTicket(syncArguments(id, nil), syncNow)
		require.NoError(t, err, "%q", id)
		require.Equal(t, model.TicketID(id), ticket.ID)
	}
}

func TestSyncChecksTheTicketID(t *testing.T) {
	t.Parallel()
	ticket, err := parseTicket(syncArguments(" PROJ-1\n", nil), syncNow)
	require.NoError(t, err)
	require.Equal(t, model.TicketID("PROJ-1"), ticket.ID)
	_, err = parseTicket(syncArguments("PROJ-1\nPROJ-2", nil), syncNow)
	require.ErrorIs(t, err, model.ErrInvalidTicketID)
}

func TestSyncNeedsTheTicketIDFirst(t *testing.T) {
	t.Parallel()
	_, err := parseTicket(nil, syncNow)
	require.ErrorIs(t, err, errWrongArgumentCount)
	for _, id := range []string{"", " \t", "--priority=major", "--title"} {
		_, err := parseTicket(syncArguments(id, nil), syncNow)
		require.ErrorIs(t, err, model.ErrMissingInput, "%q", id)
	}
}

func TestSyncNamesEveryMissingFlagAtOnce(t *testing.T) {
	t.Parallel()
	_, err := parseTicket([]string{linkKey}, syncNow)
	require.ErrorIs(t, err, model.ErrMissingInput)
	for _, name := range requiredTicketFlags {
		require.ErrorContains(t, err, "--"+name)
		_, err := parseTicket(syncArguments(linkKey, map[string]string{name: " "}), syncNow)
		require.ErrorIs(t, err, model.ErrMissingInput, name)
		require.ErrorContains(t, err, "--"+name)
	}
	require.NotContains(t, err.Error(), "--"+priorityFlag)
}

func TestSyncRejectsAnEmptyPriorityAndSaysToLeaveItOut(t *testing.T) {
	t.Parallel()
	for _, option := range [][]string{{"--priority="}, {"--priority", ""}, {"--priority", " "}} {
		_, err := parseTicket(append(syncArguments(linkKey, nil), option...), syncNow)
		require.ErrorIs(t, err, model.ErrMissingInput, "%q", option)
		require.ErrorContains(t, err, "Leave it out", "%q", option)
	}
}

func TestSyncListsTheSupportedValues(t *testing.T) {
	t.Parallel()
	_, err := parseTicket(syncArguments(linkKey, map[string]string{kindFlag: "chore"}), syncNow)
	require.ErrorIs(t, err, model.ErrUnknownTicketKind)
	for _, kind := range model.TicketKinds {
		require.ErrorContains(t, err, string(kind))
	}
	_, err = parseTicket(syncArguments(linkKey, map[string]string{priorityFlag: "urgent"}), syncNow)
	require.ErrorIs(t, err, model.ErrUnknownPriority)
	for _, priority := range model.Priorities {
		require.ErrorContains(t, err, string(priority))
	}
}

func TestSyncRejectsAnUnknownFlagAndALeftOverArgument(t *testing.T) {
	t.Parallel()
	valid := syncArguments(linkKey, nil)
	_, err := parseTicket(append(slices.Clone(valid), "--status", "open"), syncNow)
	require.ErrorIs(t, err, errBadFlag)
	require.ErrorContains(t, err, "status")
	for _, left := range [][]string{{"PROJ-2"}, {"--", "PROJ-2"}} {
		_, err = parseTicket(append(slices.Clone(valid), left...), syncNow)
		require.ErrorIs(t, err, errUnexpectedArguments, "%q", left)
	}
}

func TestTrackerTimeIsRFC3339AndNotInTheFuture(t *testing.T) {
	t.Parallel()
	moment := time.Date(2026, 1, 31, 8, 18, 0, 0, time.UTC)
	for text, want := range map[string]time.Time{
		"2026-01-31T08:18:00Z":             moment,
		"2026-01-31T09:18:00+01:00":        moment,
		"2026-01-31T09:18:00.250+01:00":    moment.Add(250 * time.Millisecond),
		"2026-01-31T09:18:00.250001+01:00": moment.Add(250001 * time.Microsecond),
		"2026-12-20T10:05:00Z":             syncNow.Add(5 * time.Minute),
	} {
		parsed, err := parseTrackerTime(text, syncNow)
		require.NoError(t, err, text)
		require.True(t, want.Equal(parsed), text)
	}
	for _, text := range []string{"2026-01-31T09:18:00", "2026-01-31T09:18:00.250+0100", "2026-01-31", "2026-01-31 09:18:00Z", "yesterday", "1767225600"} {
		_, err := parseTrackerTime(text, syncNow)
		require.ErrorIs(t, err, errBadTime, text)
	}
	for _, name := range []string{createdFlag, updatedFlag} {
		_, err := parseTicket(syncArguments(linkKey, map[string]string{name: "2026-12-20T10:05:01Z"}), syncNow)
		require.ErrorIs(t, err, model.ErrFutureTime, name)
		require.ErrorContains(t, err, "--"+name)
	}
}

func TestSyncKeepsAHostileTitleInTheLog(t *testing.T) {
	t.Parallel()
	titles := []string{`it's "quoted"`, "-x", "--kind=epic", "$(id)", "`id`", "\u0451\u2026\U0001f41b", `back\slash`, "two\nlines", "{}"}
	root := bridge.NewRoot(t.TempDir())
	dir, err := root.CreateBridge(linkInstance)
	require.NoError(t, err)
	var logged []string
	for _, title := range titles {
		separate := syncArguments(linkKey, map[string]string{titleFlag: title})
		joined := slices.Concat([]string{linkKey, "--title=" + title}, separate[3:])
		for _, args := range [][]string{separate, joined} {
			ticket, err := parseTicket(args, syncNow)
			require.NoError(t, err, "%q", args)
			require.NoError(t, syncTicket(&bytes.Buffer{}, linkSessionID, dir, ticket, syncNow))
			logged = append(logged, title)
		}
	}
	events := loggedEvents(t, root)
	var read []string
	for _, event := range events {
		read = append(read, event.(model.TicketSyncedEvent).Ticket.Title)
	}
	require.Equal(t, logged, read)
}

func TestSyncedTicketIsCreatedAndThenUpdatedInTheStore(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	modelStore, err := store.Open(ctx, dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = modelStore.Close() })
	root := bridge.NewRoot(filepath.Join(dir, bridgesDirName))
	bridgeDir, err := root.CreateBridge(linkInstance)
	require.NoError(t, err)
	require.NoError(t, modelStore.AddInstance(ctx, model.Instance{ID: linkInstance}))
	windows := &fakeWindows{live: map[model.InstanceID]model.TicketID{linkInstance: model.NoTicket}}
	tracker := track.New(modelStore, root, windows, newSessionRequests(nil, defaultMaxPending), droppingNavigator{}, errorlog.New(modelStore), discardingSink{})
	sync := func(changes map[string]string) model.Ticket {
		t.Helper()
		ticket, err := parseTicket(syncArguments(linkKey, changes), syncNow)
		require.NoError(t, err)
		var stdout bytes.Buffer
		require.NoError(t, syncTicket(&stdout, linkSessionID, bridgeDir, ticket, syncNow))
		require.Equal(t, "Requested a sync of ticket \"PROJ-1234\".\n", stdout.String())
		require.NoError(t, tracker.Refresh(ctx, syncNow))
		stored, err := modelStore.TicketByID(ctx, linkKey)
		require.NoError(t, err)
		return stored
	}

	created := sync(map[string]string{priorityFlag: "critical"})
	require.Equal(t, linkTitle, created.Title)
	require.Equal(t, model.PriorityCritical, created.Priority)

	updated := sync(map[string]string{titleFlag: "it's new", updatedFlag: "2026-12-03T10:00:00Z"})
	require.Equal(t, "it's new", updated.Title)
	require.Equal(t, model.NoPriority, updated.Priority)

	require.Equal(t, updated, sync(map[string]string{titleFlag: "stale"}))
	sessions, err := modelStore.SessionSummaries(ctx)
	require.NoError(t, err)
	require.Empty(t, sessions)
}

func TestSyncAndLinkCommandsLinkTheSessionToAnyTicket(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	modelStore, err := store.Open(ctx, dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = modelStore.Close() })
	root := bridge.NewRoot(filepath.Join(dir, bridgesDirName))
	bridgeDir, err := root.CreateBridge(linkInstance)
	require.NoError(t, err)
	session, instance, err := model.NewSession(linkSessionID, "/work", model.NoTicket, "", linkInstance, syncNow)
	require.NoError(t, err)
	require.NoError(t, modelStore.Update(ctx, func() error {
		return errors.Join(modelStore.AddInstance(ctx, instance), modelStore.AddSession(ctx, session))
	}))
	server, _, _ := startTmuxServer(t)
	require.NoError(t, server.OpenWindow(ctx, tmux.Window{InstanceID: linkInstance, WorkDir: dir, Command: []string{"sleep", "300"}}))
	tracker := track.New(modelStore, root, server, newSessionRequests(nil, defaultMaxPending), droppingNavigator{}, errorlog.New(modelStore), discardingSink{})
	want := model.NoTicket
	for _, id := range []string{linkKey, "group/project#5", "Group/project#5"} {
		require.NoError(t, linkTicket(&bytes.Buffer{}, linkSessionID, bridgeDir, id, syncNow))
		require.NoError(t, tracker.Refresh(ctx, syncNow))
		stored, err := modelStore.SessionByID(ctx, linkSessionID)
		require.NoError(t, err)
		require.Equal(t, want, stored.TicketID, "a link to an unknown ticket changes nothing")

		ticket, err := parseTicket(syncArguments(id, nil), syncNow)
		require.NoError(t, err)
		require.NoError(t, syncTicket(&bytes.Buffer{}, linkSessionID, bridgeDir, ticket, syncNow))
		require.NoError(t, linkTicket(&bytes.Buffer{}, linkSessionID, bridgeDir, id, syncNow))
		require.NoError(t, tracker.Refresh(ctx, syncNow))
		want = model.TicketID(id)
		stored, err = modelStore.SessionByID(ctx, linkSessionID)
		require.NoError(t, err)
		require.Equal(t, want, stored.TicketID)
		live, err := server.LiveInstances(ctx)
		require.NoError(t, err)
		require.Equal(t, want, live[linkInstance])
	}
}

func TestFailedSyncPrintsNoUsage(t *testing.T) {
	t.Parallel()
	var stdout bytes.Buffer
	err := Run(context.Background(), []string{"ticket", "sync", linkKey, "--help"}, &stdout)
	require.ErrorIs(t, err, errBadFlag)
	require.Empty(t, stdout.String())
	require.Equal(t, 1, strings.Count(err.Error()+"\n", "\n"))
}
