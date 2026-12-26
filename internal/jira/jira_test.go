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
	"syscall"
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

// newTestClient returns a client of the server. The client trusts the
// certificate of the server.
func newTestClient(t *testing.T, server *httptest.Server, token string) *Client {
	t.Helper()
	client, err := New(Config{
		URL:       server.URL + basePath,
		User:      testUser,
		TokenPath: writeToken(t, token),
		Transport: server.Client().Transport,
	})
	require.NoError(t, err)
	return client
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

func TestASearchFromAServerThatCannotBeReachedFails(t *testing.T) {
	t.Parallel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	address := "https://" + listener.Addr().String() + basePath
	require.NoError(t, listener.Close())
	client, err := New(Config{URL: address, User: testUser, TokenPath: writeToken(t, testToken)})
	require.NoError(t, err)

	_, err = client.UpdatedSince(context.Background(), time.Now())
	require.Error(t, err)
	require.NotContains(t, err.Error(), testToken)

	_, first := client.UpdatedSince(context.Background(), time.Now().Add(-time.Minute))
	_, second := client.UpdatedSince(context.Background(), time.Now().Add(-time.Hour))
	require.EqualError(t, second, first.Error(), "the text does not depend on the query")
	require.ErrorContains(t, first, listener.Addr().String())
	require.ErrorIs(t, first, syscall.ECONNREFUSED)
}

func TestASearchFailsWithoutAToken(t *testing.T) {
	t.Parallel()
	server, _ := newSearchServer(t, lastPage())
	client := newTestClient(t, server, " \n")
	_, err := client.UpdatedSince(context.Background(), time.Now())
	require.ErrorIs(t, err, errEmptyToken)

	missing, err := New(Config{URL: server.URL, User: testUser, TokenPath: filepath.Join(t.TempDir(), "missing"), Transport: server.Client().Transport})
	require.NoError(t, err)
	_, err = missing.UpdatedSince(context.Background(), time.Now())
	require.ErrorIs(t, err, os.ErrNotExist)
}

func TestASearchDoesNotFollowARedirectToPlainHTTP(t *testing.T) {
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
	client := newTestClient(t, redirecting, testToken)

	_, err := client.UpdatedSince(context.Background(), time.Now())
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
