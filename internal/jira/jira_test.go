package jira

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

const (
	testUser  = "user@example.com"
	testToken = "secret-token-7f3a91"
	basePath  = "/ex/jira/cloud-id"
)

func writeToken(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "jira-token")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

// newJiraServer serves one issue, "PROJ-1234". It answers 401 to a
// request with other credentials and 404 to any other issue.
func newJiraServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, token, ok := r.BasicAuth()
		if !ok || user != testUser || token != testToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.URL.Path != basePath+issuePath+"PROJ-1234" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"errorMessages":["Issue does not exist or you do not have permission to see it."]}`))
			return
		}
		if r.URL.Query().Get("fields") != issueFields {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"id":"10001","key":"PROJ-1234","fields":{"summary":"Login timeout on retry","issuetype":{"id":"1","name":"Bug"},"priority":{"id":"2","name":"Critical"},"updated":"2026-02-01T10:00:00.500+0100"}}`))
	}))
	t.Cleanup(server.Close)
	return server
}

// newTestClient returns a client of the server at the path. The client
// trusts the certificate of the server.
func newTestClient(t *testing.T, server *httptest.Server, path, token string) *Client {
	t.Helper()
	client, err := New(Config{
		URL:       server.URL + path,
		User:      testUser,
		TokenPath: writeToken(t, token),
		Transport: server.Client().Transport,
	})
	require.NoError(t, err)
	return client
}

func TestFetchReturnsTheFieldsOfAFoundTicket(t *testing.T) {
	t.Parallel()
	server := newJiraServer(t)
	client := newTestClient(t, server, basePath+"/", testToken+"\n")

	ticket, err := client.Fetch(context.Background(), "PROJ-1234")
	require.NoError(t, err)
	require.True(t, ticket.UpdatedAt.Equal(time.Date(2026, 2, 1, 9, 0, 0, 500_000_000, time.UTC)))
	ticket.UpdatedAt = time.Time{}
	require.Equal(t, model.Ticket{
		ID:       "PROJ-1234",
		Title:    "Login timeout on retry",
		Type:     "Bug",
		Kind:     model.TicketKindBug,
		Priority: model.PriorityCritical,
	}, ticket)
}

func TestIssueTypeGetsTheKindThatHoldsIt(t *testing.T) {
	t.Parallel()
	for name, kind := range map[string]model.TicketKind{
		"Bug":            model.TicketKindBug,
		"Task":           model.TicketKindTask,
		"Technical task": model.TicketKindTask,
		"Story":          model.TicketKindStory,
		"Epic":           model.TicketKindEpic,
		"Sub-task":       model.TicketKindSubtask,
		"Improvement":    model.TicketKindOther,
	} {
		require.Equal(t, kind, kindFromIssueType(name), name)
	}
}

func TestEveryKindOfAnIssueTypeIsAKnownKind(t *testing.T) {
	t.Parallel()
	for name, kind := range issueTypeKinds {
		require.Contains(t, model.TicketKinds, kind, name)
	}
}

func TestFetchOfAnUnknownTicketIsNotFound(t *testing.T) {
	t.Parallel()
	server := newJiraServer(t)
	client := newTestClient(t, server, basePath, testToken)

	_, err := client.Fetch(context.Background(), "PROJ-1")
	require.ErrorIs(t, err, model.ErrNotFound)
	require.ErrorContains(t, err, "PROJ-1")
}

func TestFetchWithAWrongTokenFailsWithoutTheToken(t *testing.T) {
	t.Parallel()
	server := newJiraServer(t)
	wrongToken := "wrong-token-55c2e0"
	client := newTestClient(t, server, basePath, wrongToken)

	_, err := client.Fetch(context.Background(), "PROJ-1234")
	require.ErrorIs(t, err, errRejected)
	require.NotErrorIs(t, err, model.ErrNotFound)
	require.NotContains(t, err.Error(), wrongToken)
}

func TestFetchFromAServerThatCannotBeReachedFails(t *testing.T) {
	t.Parallel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	address := "https://" + listener.Addr().String() + basePath
	require.NoError(t, listener.Close())
	client, err := New(Config{URL: address, User: testUser, TokenPath: writeToken(t, testToken)})
	require.NoError(t, err)

	_, err = client.Fetch(context.Background(), "PROJ-1234")
	require.Error(t, err)
	require.NotErrorIs(t, err, model.ErrNotFound)
	require.ErrorContains(t, err, "PROJ-1234")
	require.NotContains(t, err.Error(), testToken)
}

func TestFetchRejectsAnAnswerWithoutTheNeededFields(t *testing.T) {
	t.Parallel()
	for _, body := range []string{
		`{"key":"PROJ-1234","fields":{"issuetype":{"name":"Bug"},"updated":"2026-02-01T10:00:00.500+0100"}}`,
		`{"key":"PROJ-1234","fields":{"summary":"Fix timeout","updated":"2026-02-01T10:00:00.500+0100"}}`,
		`{"fields":{"summary":"Fix timeout","issuetype":{"name":"Bug"},"updated":"2026-02-01T10:00:00.500+0100"}}`,
		`{"key":"PROJ-1234\u001b[2J","fields":{"summary":"Fix timeout","issuetype":{"name":"Bug"},"updated":"2026-02-01T10:00:00.500+0100"}}`,
		`{"key":"PROJ-1234","fields":{"summary":"Fix timeout","issuetype":{"name":"Bug"}}}`,
		`{"key":"PROJ-1234","fields":{"summary":"Fix timeout","issuetype":{"name":"Bug"},"updated":null}}`,
		`{"key":"PROJ-1234","fields":{"summary":"Fix timeout","issuetype":{"name":"Bug"},"updated":"yesterday"}}`,
		`not JSON`,
	} {
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(body))
		}))
		client := newTestClient(t, server, "", testToken)
		_, err := client.Fetch(context.Background(), "PROJ-1234")
		server.Close()
		require.ErrorIs(t, err, errBadResponse, body)
	}
}

func TestFetchRejectsATextThatIsNoTicketID(t *testing.T) {
	t.Parallel()
	server := newJiraServer(t)
	client := newTestClient(t, server, basePath, testToken)
	for _, id := range []model.TicketID{"", "..", "PROJ-1234/comment", "proj-1234", "PROJ-1234?fields=x"} {
		_, err := client.Fetch(context.Background(), id)
		require.ErrorIs(t, err, errBadTicketID, "%q", id)
	}
}

func TestFetchFailsWithoutAToken(t *testing.T) {
	t.Parallel()
	server := newJiraServer(t)
	client := newTestClient(t, server, basePath, " \n")
	_, err := client.Fetch(context.Background(), "PROJ-1234")
	require.ErrorIs(t, err, errEmptyToken)

	missing, err := New(Config{URL: server.URL, User: testUser, TokenPath: filepath.Join(t.TempDir(), "missing"), Transport: server.Client().Transport})
	require.NoError(t, err)
	_, err = missing.Fetch(context.Background(), "PROJ-1234")
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestFetchDoesNotFollowARedirectToPlainHTTP(t *testing.T) {
	t.Parallel()
	var plainRequests atomic.Int32
	plain := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		plainRequests.Add(1)
	}))
	t.Cleanup(plain.Close)
	redirecting := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+r.URL.RequestURI(), http.StatusFound)
	}))
	t.Cleanup(redirecting.Close)
	client := newTestClient(t, redirecting, basePath, testToken)

	_, err := client.Fetch(context.Background(), "PROJ-1234")
	require.ErrorIs(t, err, errBadAddress)
	require.NotContains(t, err.Error(), testToken)
	require.Zero(t, plainRequests.Load())
}

func TestNewRequiresEverySettingAndAnHTTPSAddress(t *testing.T) {
	t.Parallel()
	valid := Config{URL: "https://api.atlassian.com/ex/jira/cloud-id", User: testUser, TokenPath: "/secrets/jira-token"}
	_, err := New(valid)
	require.NoError(t, err)
	for _, change := range []func(*Config){
		func(c *Config) { c.URL = "" },
		func(c *Config) { c.User = "" },
		func(c *Config) { c.TokenPath = "" },
	} {
		config := valid
		change(&config)
		_, err := New(config)
		require.ErrorIs(t, err, model.ErrMissingInput)
	}
	for _, address := range []string{
		"api.atlassian.com/ex/jira/cloud-id",
		"ftp://api.atlassian.com/ex/jira/cloud-id",
		"http://api.atlassian.com/ex/jira/cloud-id",
		"https://user:" + testToken + "@api.atlassian.com/ex/jira/cloud-id",
		"https://api.atlassian.com/ex/jira/cloud-id?x=1",
	} {
		config := valid
		config.URL = address
		_, err := New(config)
		require.ErrorIs(t, err, errBadAddress, address)
		require.NotContains(t, err.Error(), testToken, address)
	}
}

func TestEveryMappedPriorityNameIsAPriority(t *testing.T) {
	t.Parallel()
	for name, priority := range priorityNames {
		require.Contains(t, model.Priorities, priority, name)
	}
}

func TestPriorityNameMatchesInAnyCase(t *testing.T) {
	t.Parallel()
	for name := range priorityNames {
		for _, typed := range []string{strings.ToUpper(name), " " + strings.ToUpper(name[:1]) + name[1:] + " "} {
			require.Equal(t, priorityNames[name], priorityFromName(typed), "%q", typed)
		}
	}
}

func TestUnknownOrMissingPriorityGivesNoPriority(t *testing.T) {
	t.Parallel()
	for _, priority := range []string{``, `,"priority":null`, `,"priority":{"name":"HIGH (migrated)"}`, `,"priority":{}`} {
		body := `{"key":"PROJ-1234","fields":{"summary":"Fix timeout","issuetype":{"name":"Bug"},"updated":"2026-02-01T10:00:00.500+0100"` + priority + `}}`
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(body))
		}))
		client := newTestClient(t, server, "", testToken)
		ticket, err := client.Fetch(context.Background(), "PROJ-1234")
		server.Close()
		require.NoError(t, err, body)
		require.Equal(t, model.NoPriority, ticket.Priority, body)
	}
}
