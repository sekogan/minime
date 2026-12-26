package cli

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	linkUser                       = "user@example.com"
	linkToken                      = "secret-token-9d41c7"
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

// linkFixture is a bridge directory and a Jira token file. The last
// session that started there is not the one that runs the commands.
type linkFixture struct {
	root      *bridge.Root
	bridgeDir string
	tokenPath string
	transport http.RoundTripper
}

// newLinkFixture returns a fixture whose Jira is at jiraURL. The
// transport sends the requests to Jira.
func newLinkFixture(t *testing.T, jiraURL string, transport http.RoundTripper) linkFixture {
	t.Helper()
	root := bridge.NewRoot(t.TempDir())
	dir, err := root.CreateBridge(linkInstance)
	require.NoError(t, err)
	require.NoError(t, root.WriteSettings(linkInstance, bridge.Settings{JiraURL: jiraURL, JiraUser: linkUser}))
	hook := `{"hook_event_name":"SessionStart","session_id":"another-session","source":"startup"}`
	require.NoError(t, reportHook(dir, strings.NewReader(hook), time.Now()))
	tokenPath := filepath.Join(t.TempDir(), "jira-token")
	require.NoError(t, os.WriteFile(tokenPath, []byte(linkToken+"\n"), 0o600))
	return linkFixture{root: root, bridgeDir: dir, tokenPath: tokenPath, transport: transport}
}

// newLinkFixtureWithJira returns a fixture with a Jira test server.
func newLinkFixtureWithJira(t *testing.T) linkFixture {
	t.Helper()
	server := newLinkJiraServer(t)
	return newLinkFixture(t, server.URL+"/ex/jira/cloud-id", server.Client().Transport)
}

func (f linkFixture) linkTicket(t *testing.T, typedID string) (string, error) {
	t.Helper()
	var output bytes.Buffer
	err := linkTicket(context.Background(), &output, linkSessionID, f.bridgeDir, f.tokenPath, f.transport, typedID, time.Now())
	if err != nil {
		require.NotContains(t, err.Error(), linkToken)
	}
	require.NotContains(t, output.String(), linkToken)
	return output.String(), err
}

func (f linkFixture) events(t *testing.T) []model.SessionEvent {
	t.Helper()
	events, badLines, _, err := f.root.Events(linkInstance, 0)
	require.NoError(t, err)
	require.Empty(t, badLines)
	return events
}

// newLinkJiraServer knows one ticket. It checks the credentials.
func newLinkJiraServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, token, ok := r.BasicAuth()
		if !ok || user != linkUser || token != linkToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/rest/api/3/issue/"+linkKey) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"key":"` + linkKey + `","fields":{"summary":"` + linkTitle + `","issuetype":{"name":"Bug"},"updated":"2026-02-01T10:00:00.500+0100"}}`))
	}))
	t.Cleanup(server.Close)
	return server
}

func TestLinkTicketAppendsTheLinkTicketLineOfTheSession(t *testing.T) {
	t.Parallel()
	f := newLinkFixtureWithJira(t)
	output, err := f.linkTicket(t, " proj-1234 ")
	require.NoError(t, err)
	require.Contains(t, output, linkKey)

	events := f.events(t)
	require.Len(t, events, 2)
	linked, ok := events[1].(model.TicketLinkedEvent)
	require.True(t, ok, "%T", events[1])
	require.Equal(t, linkSessionID, linked.SessionID)
	require.Equal(t, model.Ticket{ID: linkKey, Title: linkTitle, Type: "Bug", Kind: model.TicketKindBug, UpdatedAt: time.Date(2026, 2, 1, 9, 0, 0, 500_000_000, time.UTC)}, linked.Ticket)
}

func TestLinkToAnUnknownTicketFailsAndAppendsNothing(t *testing.T) {
	t.Parallel()
	f := newLinkFixtureWithJira(t)
	_, err := f.linkTicket(t, "PROJ-1")
	require.ErrorIs(t, err, model.ErrNotFound)
	require.ErrorContains(t, err, "PROJ-1")
	require.Len(t, f.events(t), 1)
}

func TestLinkTicketFailsAndAppendsNothingWhenJiraCannotBeReached(t *testing.T) {
	t.Parallel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	address := "https://" + listener.Addr().String()
	require.NoError(t, listener.Close())
	f := newLinkFixture(t, address, http.DefaultTransport)

	_, err = f.linkTicket(t, linkKey)
	require.Error(t, err)
	require.NotErrorIs(t, err, model.ErrNotFound)
	require.Len(t, f.events(t), 1)
}

func TestLinkTicketWithoutABridgeSettingsFileNamesTheFile(t *testing.T) {
	t.Parallel()
	f := newLinkFixtureWithJira(t)
	f.bridgeDir = t.TempDir()
	_, err := f.linkTicket(t, linkKey)
	require.ErrorIs(t, err, errNoBridgeSettings)
	require.ErrorContains(t, err, filepath.Join(f.bridgeDir, bridge.SettingsFileName))
}

func TestLinkTicketNeedsOneTicketID(t *testing.T) {
	t.Parallel()
	f := newLinkFixtureWithJira(t)
	_, err := f.linkTicket(t, "  ")
	require.ErrorIs(t, err, model.ErrMissingInput)
	for _, args := range [][]string{
		{"session", "link-ticket"},
		{"session", "link-ticket", "PROJ-1", "PROJ-2"},
	} {
		err := Run(context.Background(), args, &bytes.Buffer{})
		require.ErrorIs(t, err, errWrongArgumentCount, "%q", args)
	}
}

func TestUnlinkTicketAppendsTheUnlinkTicketLineOfTheSession(t *testing.T) {
	t.Parallel()
	f := newLinkFixtureWithJira(t)
	var output bytes.Buffer
	require.NoError(t, unlinkTicket(&output, linkSessionID, f.bridgeDir, time.Now()))
	require.NotEmpty(t, output.String())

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
	f := newLinkFixtureWithJira(t)
	var output bytes.Buffer
	require.NoError(t, setSessionPriority(&output, linkSessionID, f.bridgeDir, "critical", time.Now()))
	require.Contains(t, output.String(), string(model.PriorityCritical))

	events := f.events(t)
	require.Len(t, events, 2)
	set, ok := events[1].(model.PrioritySetEvent)
	require.True(t, ok, "%T", events[1])
	require.Equal(t, linkSessionID, set.SessionID)
	require.Equal(t, model.PriorityCritical, set.Priority)
}

func TestPriorityAcceptsAnyCase(t *testing.T) {
	t.Parallel()
	f := newLinkFixtureWithJira(t)
	require.NoError(t, f.setPriority(t, " Blocker "))
	events := f.events(t)
	require.Len(t, events, 2)
	require.Equal(t, model.PriorityBlocker, events[1].(model.PrioritySetEvent).Priority)
}

func TestUnknownPriorityFailsAndAppendsNothing(t *testing.T) {
	t.Parallel()
	f := newLinkFixtureWithJira(t)
	err := f.setPriority(t, "urgent")
	require.ErrorIs(t, err, model.ErrUnknownPriority)
	for _, priority := range model.Priorities {
		require.ErrorContains(t, err, string(priority))
	}
	require.Len(t, f.events(t), 1)
}

func TestPriorityNeedsOneValue(t *testing.T) {
	t.Parallel()
	f := newLinkFixtureWithJira(t)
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
