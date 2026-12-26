package cli

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/plugin"
)

const (
	ticketMenuText    = "ticket? >"
	directoryMenuText = "directory? >"
	unknownTicketText = "Unknown ticket."
	recentHeaderText  = "RECENT"
	flowCommandText   = "+ handle"
	flowCommandRow    = "+ create a new session: handle..."
	flowPrompt        = "look at {ticket} now"
	storedTicketID    = model.TicketID("PROJ-123")
)

// openTicketFlow returns a fixture with an open popup. Its config has a
// command that asks for a ticket. The store holds one ticket.
func openTicketFlow(t *testing.T, ctx context.Context) pickerFixture {
	t.Helper()
	f := newPickerFixture(t)
	config := jiraConfigFor(f.jira.URL, f.jira.User, f.jira.TokenPath) +
		"new-session-commands:\n  - name: handle\n    prompt: " + flowPrompt + "\n"
	require.NoError(t, os.WriteFile(filepath.Join(f.configHomeDir, relativeConfigPath), []byte(config), 0o600))
	require.NoError(t, f.store.AddTicket(ctx, model.Ticket{ID: storedTicketID, Title: "Long one", Type: "Bug", Kind: model.TicketKindBug}))
	f.openPopup(t)
	return f
}

// waitForTexts waits until the terminal shows all texts at once.
func (f pickerFixture) waitForTexts(t *testing.T, texts ...string) {
	t.Helper()
	f.waitFor(t, "the texts "+strings.Join(texts, ", "), func() bool {
		screen := f.terminal(t)
		return !slices.ContainsFunc(texts, func(text string) bool { return !strings.Contains(screen, text) })
	})
}

// pasteAndPress sends the text and the key in one tmux command. So fzf gets
// the key before it has searched for the text.
func (f pickerFixture) pasteAndPress(t *testing.T, text, key string) {
	t.Helper()
	f.sendKeys(t, "-l", text, ";", "send-keys", "-t", f.commandTarget, key)
}

func (f pickerFixture) chooseCommand(t *testing.T) {
	t.Helper()
	f.pasteAndPress(t, flowCommandText, "Enter")
	f.waitForTexts(t, ticketMenuText, string(storedTicketID))
}

// startedSession returns the session that the flow started and its first
// message.
func (f pickerFixture) startedSession(t *testing.T, ctx context.Context) (model.Session, string) {
	t.Helper()
	f.waitForClosedPopup(t)
	sessions, err := f.store.LiveSessions(ctx)
	require.NoError(t, err)
	started := slices.DeleteFunc(sessions, func(session model.Session) bool { return session.ID == f.sessionID })
	require.Len(t, started, 1)
	f.waitForClientOn(t, ctx, started[0].InstanceID)
	arguments := f.waitForRecord(t, started[0].InstanceID).Arguments
	return started[0], arguments[len(arguments)-1]
}

func TestCommandForANewTicketStartsAFreeSessionWithTheTypedTicket(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	f := openTicketFlow(t, ctx)
	recentDir := f.loadSession(t, ctx, f.sessionID).WorkDir

	f.chooseCommand(t)
	f.pasteAndPress(t, "NEW-7", "Enter")
	f.waitForTexts(t, "NEW-7 "+directoryMenuText, unknownTicketText, recentHeaderText, recentDir)
	f.sendKeys(t, "Enter")

	started, message := f.startedSession(t, ctx)
	require.True(t, started.IsFree())
	require.Equal(t, recentDir, started.WorkDir)
	require.Equal(t, "look at NEW-7 now", message)
	_, err := f.store.TicketByID(ctx, "NEW-7")
	require.ErrorIs(t, err, model.ErrNotFound)
}

func TestCommandForAStoredTicketStartsALinkedSession(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	f := openTicketFlow(t, ctx)
	recentDir := f.loadSession(t, ctx, f.sessionID).WorkDir

	f.chooseCommand(t)
	f.pasteAndPress(t, "proj-12", "Enter")
	f.waitForTexts(t, string(storedTicketID)+" "+directoryMenuText, recentHeaderText, recentDir)
	require.NotContains(t, f.terminal(t), unknownTicketText)
	f.sendKeys(t, "Enter")

	started, message := f.startedSession(t, ctx)
	require.Equal(t, storedTicketID, started.TicketID)
	require.Equal(t, "look at PROJ-123 now", message)
}

func TestBuiltInCommandForATicketRunsTheLinkSkill(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	f := openTicketFlow(t, ctx)

	f.pasteAndPress(t, "+ for a ticket", "Enter")
	f.waitForTexts(t, ticketMenuText, string(storedTicketID))
	f.pasteAndPress(t, "NEW-7", "Enter")
	f.waitForTexts(t, "NEW-7 "+directoryMenuText, recentHeaderText)
	f.sendKeys(t, "Enter")

	started, message := f.startedSession(t, ctx)
	require.True(t, started.IsFree())
	require.Equal(t, plugin.LinkTicketSkill+" NEW-7", message)
}

func TestAltEnterTakesTheTypedTicketAndTheTypedDirectoryNextToLongerMatches(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	f := openTicketFlow(t, ctx)
	recentDir := f.loadSession(t, ctx, f.sessionID).WorkDir
	parentDir := filepath.Dir(recentDir)

	f.chooseCommand(t)
	require.Contains(t, f.terminal(t), "Alt-Enter as typed")
	f.sendKeys(t, "-l", "PROJ-12")
	f.waitForTexts(t, ticketMenuText+" PROJ-12", "1/1", string(storedTicketID))
	f.sendKeys(t, "M-Enter")
	f.waitForTexts(t, "PROJ-12 "+directoryMenuText, unknownTicketText, recentDir, "Alt-Enter as typed")
	f.sendKeys(t, "-l", parentDir)
	f.waitForTexts(t, directoryMenuText+" "+parentDir, "1/1")
	f.sendKeys(t, "M-Enter")

	started, message := f.startedSession(t, ctx)
	require.True(t, started.IsFree())
	require.Equal(t, "look at PROJ-12 now", message)
	require.Equal(t, parentDir, started.WorkDir)
}

func TestATicketWithBracesAndASlashWorksInEachMenu(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	f := openTicketFlow(t, ctx)
	const awkwardID = "group/a{q}b#5"
	require.NoError(t, f.store.AddTicket(ctx, model.Ticket{ID: awkwardID, Title: "Odd one", Type: "Bug", Kind: model.TicketKindBug}))

	f.sendKeys(t, "Tab")
	f.waitForTexts(t, "tickets >", "Odd one")
	f.pasteAndPress(t, "Odd", "Enter")
	f.waitForTexts(t, awkwardID+" >", flowCommandRow)
	f.pasteAndPress(t, flowCommandText, "Enter")
	f.waitForTexts(t, awkwardID+" "+directoryMenuText, recentHeaderText)
	f.sendKeys(t, "Enter")

	started, message := f.startedSession(t, ctx)
	require.Equal(t, model.TicketID(awkwardID), started.TicketID)
	require.Equal(t, "look at "+awkwardID+" now", message)
}

func TestEscGoesBackThroughBothSelectorsWithTheTypedText(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), popupWaitTimeout)
	defer cancel()
	f := openTicketFlow(t, ctx)

	f.chooseCommand(t)
	f.pasteAndPress(t, "NEW-7", "Enter")
	f.waitForTexts(t, "NEW-7 "+directoryMenuText)
	f.sendKeys(t, "Escape")
	f.waitForTexts(t, ticketMenuText+" NEW-7")
	f.sendKeys(t, "C-u")
	f.waitForTexts(t, string(storedTicketID))
	f.sendKeys(t, "Enter")
	f.waitForTexts(t, string(storedTicketID)+" "+directoryMenuText)
	f.sendKeys(t, "Escape")
	f.waitForTexts(t, ticketMenuText, string(storedTicketID))
	f.sendKeys(t, "Escape")
	f.waitForTexts(t, "sessions > "+flowCommandText)
	f.sendKeys(t, "Escape")

	f.waitForClosedPopup(t)
	require.Equal(t, f.homePane, f.clientPane(t))
	sessions, err := f.store.LiveSessions(ctx)
	require.NoError(t, err)
	require.Len(t, sessions, 1)
}
