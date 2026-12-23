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
	tieInstance  model.InstanceID = "a1b2c3d4"
	tieSessionID model.SessionID  = "2ab00538-5f0e-4c4b-9d43-0e6a8f6f1c11"
	tieUser                       = "user@example.com"
	tieToken                      = "secret-token-9d41c7"
	tieKey                        = "PROJ-1234"
	tieTitle                      = "Login timeout on retry"
)

func TestSessionIDComesFromTheVariableOfClaudeCode(t *testing.T) {
	t.Parallel()
	sessionID, err := readSessionID(lookupIn(map[string]string{sessionIDVariable: string(tieSessionID)}))
	require.NoError(t, err)
	require.Equal(t, tieSessionID, sessionID)
}

func TestMissingSessionIDIsAnErrorThatNamesTheVariable(t *testing.T) {
	t.Parallel()
	for _, environment := range []map[string]string{{}, {sessionIDVariable: ""}} {
		_, err := readSessionID(lookupIn(environment))
		require.ErrorIs(t, err, errUnsetVariable, "%v", environment)
		require.ErrorContains(t, err, sessionIDVariable)
	}
}

// tieFixture is a bridge directory and a Jira token file. The last
// session that started there is not the one that runs the commands.
type tieFixture struct {
	root      *bridge.Root
	bridgeDir string
	tokenPath string
	transport http.RoundTripper
}

// newTieFixture returns a fixture whose Jira is at jiraURL. The
// transport sends the requests to Jira.
func newTieFixture(t *testing.T, jiraURL string, transport http.RoundTripper) tieFixture {
	t.Helper()
	root := bridge.NewRoot(t.TempDir())
	dir, err := root.CreateBridge(tieInstance)
	require.NoError(t, err)
	require.NoError(t, root.WriteSettings(tieInstance, bridge.Settings{JiraURL: jiraURL, JiraUser: tieUser}))
	hook := `{"hook_event_name":"SessionStart","session_id":"another-session","source":"startup"}`
	require.NoError(t, reportHook(dir, strings.NewReader(hook), time.Now()))
	tokenPath := filepath.Join(t.TempDir(), "jira-token")
	require.NoError(t, os.WriteFile(tokenPath, []byte(tieToken+"\n"), 0o600))
	return tieFixture{root: root, bridgeDir: dir, tokenPath: tokenPath, transport: transport}
}

// newTieFixtureWithJira returns a fixture with a Jira test server.
func newTieFixtureWithJira(t *testing.T) tieFixture {
	t.Helper()
	server := newTieJiraServer(t)
	return newTieFixture(t, server.URL+"/ex/jira/cloud-id", server.Client().Transport)
}

func (f tieFixture) tie(t *testing.T, typedID string) (string, error) {
	t.Helper()
	var output bytes.Buffer
	err := tieSession(context.Background(), &output, tieSessionID, f.bridgeDir, f.tokenPath, f.transport, typedID, time.Now())
	if err != nil {
		require.NotContains(t, err.Error(), tieToken)
	}
	require.NotContains(t, output.String(), tieToken)
	return output.String(), err
}

func (f tieFixture) events(t *testing.T) []model.SessionEvent {
	t.Helper()
	events, _, err := f.root.Events(tieInstance, 0)
	require.NoError(t, err)
	return events
}

// newTieJiraServer knows one ticket. It checks the credentials.
func newTieJiraServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, token, ok := r.BasicAuth()
		if !ok || user != tieUser || token != tieToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/rest/api/3/issue/"+tieKey) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"key":"` + tieKey + `","fields":{"summary":"` + tieTitle + `","issuetype":{"name":"Bug"}}}`))
	}))
	t.Cleanup(server.Close)
	return server
}

func TestTieAppendsTheTicketLineOfTheSession(t *testing.T) {
	t.Parallel()
	f := newTieFixtureWithJira(t)
	output, err := f.tie(t, " proj-1234 ")
	require.NoError(t, err)
	require.Contains(t, output, tieKey)

	events := f.events(t)
	require.Len(t, events, 2)
	tied, ok := events[1].(model.TicketTiedEvent)
	require.True(t, ok, "%T", events[1])
	require.Equal(t, tieSessionID, tied.SessionID)
	require.Equal(t, model.Ticket{ID: tieKey, Title: tieTitle, Type: "Bug", Kind: model.TicketKindBug}, tied.Ticket)
}

func TestTieOfAnUnknownTicketFailsAndAppendsNothing(t *testing.T) {
	t.Parallel()
	f := newTieFixtureWithJira(t)
	_, err := f.tie(t, "PROJ-1")
	require.ErrorIs(t, err, model.ErrUnknownTicket)
	require.ErrorContains(t, err, "PROJ-1")
	require.Len(t, f.events(t), 1)
}

func TestTieFailsAndAppendsNothingWhenJiraCannotBeReached(t *testing.T) {
	t.Parallel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	address := "https://" + listener.Addr().String()
	require.NoError(t, listener.Close())
	f := newTieFixture(t, address, http.DefaultTransport)

	_, err = f.tie(t, tieKey)
	require.Error(t, err)
	require.NotErrorIs(t, err, model.ErrUnknownTicket)
	require.Len(t, f.events(t), 1)
}

func TestTieWithoutABridgeSettingsFileNamesTheFile(t *testing.T) {
	t.Parallel()
	f := newTieFixtureWithJira(t)
	f.bridgeDir = t.TempDir()
	_, err := f.tie(t, tieKey)
	require.ErrorIs(t, err, errNoBridgeSettings)
	require.ErrorContains(t, err, filepath.Join(f.bridgeDir, bridge.SettingsFileName))
}

func TestTieNeedsOneTicketID(t *testing.T) {
	t.Parallel()
	f := newTieFixtureWithJira(t)
	_, err := f.tie(t, "  ")
	require.ErrorIs(t, err, model.ErrMissingInput)
	for _, args := range [][]string{
		{"session", "tie"},
		{"session", "tie", "PROJ-1", "PROJ-2"},
	} {
		err := Run(context.Background(), args, &bytes.Buffer{})
		require.ErrorIs(t, err, errWrongArgumentCount, "%q", args)
	}
}

func TestUntieAppendsTheUntieLineOfTheSession(t *testing.T) {
	t.Parallel()
	f := newTieFixtureWithJira(t)
	var output bytes.Buffer
	require.NoError(t, untieSession(&output, tieSessionID, f.bridgeDir, time.Now()))
	require.NotEmpty(t, output.String())

	events := f.events(t)
	require.Len(t, events, 2)
	untied, ok := events[1].(model.TicketUntiedEvent)
	require.True(t, ok, "%T", events[1])
	require.Equal(t, tieSessionID, untied.SessionID)
}

func TestUntieTakesNoArguments(t *testing.T) {
	t.Parallel()
	err := Run(context.Background(), []string{"session", "untie", "PROJ-1"}, &bytes.Buffer{})
	require.ErrorIs(t, err, errWrongArgumentCount)
}

func (f tieFixture) setPriority(t *testing.T, typed string) error {
	t.Helper()
	return setSessionPriority(&bytes.Buffer{}, tieSessionID, f.bridgeDir, typed, time.Now())
}

func TestPriorityAppendsThePriorityLineOfTheSession(t *testing.T) {
	t.Parallel()
	f := newTieFixtureWithJira(t)
	var output bytes.Buffer
	require.NoError(t, setSessionPriority(&output, tieSessionID, f.bridgeDir, "critical", time.Now()))
	require.Contains(t, output.String(), string(model.PriorityCritical))

	events := f.events(t)
	require.Len(t, events, 2)
	set, ok := events[1].(model.PrioritySetEvent)
	require.True(t, ok, "%T", events[1])
	require.Equal(t, tieSessionID, set.SessionID)
	require.Equal(t, model.PriorityCritical, set.Priority)
}

func TestPriorityAcceptsAnyCase(t *testing.T) {
	t.Parallel()
	f := newTieFixtureWithJira(t)
	require.NoError(t, f.setPriority(t, " Blocker "))
	events := f.events(t)
	require.Len(t, events, 2)
	require.Equal(t, model.PriorityBlocker, events[1].(model.PrioritySetEvent).Priority)
}

func TestUnknownPriorityFailsAndAppendsNothing(t *testing.T) {
	t.Parallel()
	f := newTieFixtureWithJira(t)
	err := f.setPriority(t, "urgent")
	require.ErrorIs(t, err, model.ErrUnknownPriority)
	for _, priority := range model.Priorities {
		require.ErrorContains(t, err, string(priority))
	}
	require.Len(t, f.events(t), 1)
}

func TestPriorityNeedsOneValue(t *testing.T) {
	t.Parallel()
	f := newTieFixtureWithJira(t)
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
