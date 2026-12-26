package jira

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

const (
	fullIssue = `{"key":"PROJ-1234","fields":{
		"summary":"Login timeout on retry",
		"issuetype":{"name":"Bug"},
		"priority":{"name":"High"},
		"status":{"name":"In Review","statusCategory":{"key":"indeterminate"}},
		"created":"2026-01-31T09:18:00.250+0100",
		"updated":"2026-02-01T10:00:00.500+0100",
		"creator":{"accountId":"other"},
		"assignee":{"accountId":"user"},
		"project":{"key":"PROJ"},
		"components":[{"name":"storage"},{"name":"net"}],
		"labels":["urgent","repo:web"],
		"parent":{"key":"PROJ-1000"}}}`
	bareIssue = `{"key":"PROJ-5678","fields":{
		"summary":"Fix typo",
		"issuetype":{"name":"Task"},
		"priority":null,
		"status":{"name":"Closed","statusCategory":{"key":"done"}},
		"created":"2026-01-31T09:18:00.000+0000",
		"updated":"2026-02-01T10:00:00.000+0000",
		"creator":{"accountId":"user"},
		"assignee":{"accountId":"user"},
		"project":{"key":"PROJ"},
		"components":[],
		"labels":[]}}`
)

// newSearchServer returns a server that answers each search with the body of
// its page token. The first page has the token "". The server answers 401 to
// a request with other credentials.
func newSearchServer(t *testing.T, bodies map[string]string) (*httptest.Server, <-chan url.Values) {
	t.Helper()
	queries := make(chan url.Values, 10)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, token, ok := r.BasicAuth()
		if !ok || user != testUser || token != testToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		body, ok := bodies[r.URL.Query().Get(pageTokenParam)]
		if !ok || r.URL.Path != basePath+searchPath {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		queries <- r.URL.Query()
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	return server, queries
}

// newSearchClient returns a client of a new search server.
func newSearchClient(t *testing.T, bodies map[string]string) (*Client, <-chan url.Values) {
	t.Helper()
	server, queries := newSearchServer(t, bodies)
	return newTestClient(t, server, testToken), queries
}

func lastPage(issues ...string) map[string]string {
	return map[string]string{"": `{"isLast":true,"issues":[` + strings.Join(issues, ",") + `]}`}
}

func TestASearchReturnsTheFieldsOfEachIssue(t *testing.T) {
	t.Parallel()
	client, _ := newSearchClient(t, lastPage(fullIssue, bareIssue))

	issues, err := client.UpdatedSince(context.Background(), time.Now())
	require.NoError(t, err)
	require.Len(t, issues, 2)
	require.True(t, issues[0].Ticket.CreatedAt.Equal(time.Date(2026, 1, 31, 8, 18, 0, 250_000_000, time.UTC)))
	require.True(t, issues[0].Ticket.UpdatedAt.Equal(time.Date(2026, 2, 1, 9, 0, 0, 500_000_000, time.UTC)))
	issues[0].Ticket.CreatedAt, issues[0].Ticket.UpdatedAt = time.Time{}, time.Time{}
	require.Equal(t, Issue{
		Ticket: model.Ticket{
			ID:       "PROJ-1234",
			Title:    "Login timeout on retry",
			Type:     "Bug",
			Kind:     model.TicketKindBug,
			Priority: model.PriorityCritical,
		},
		ProjectKey:   "PROJ",
		PriorityName: "High",
		StatusName:   "In Review",
		Components:   []string{"storage", "net"},
		Labels:       []string{"urgent", "repo:web"},
		ParentID:     "PROJ-1000",
	}, issues[0])
	require.True(t, issues[1].IsDone)
	require.True(t, issues[1].IsCreatedByAssignee)
	require.Equal(t, model.NoPriority, issues[1].Ticket.Priority)
	require.Empty(t, issues[1].PriorityName)
	require.Empty(t, issues[1].ParentID)
}

func TestAnIssueWithoutACreatorIsNotCreatedByTheAssignee(t *testing.T) {
	t.Parallel()
	client, _ := newSearchClient(t, lastPage(strings.Replace(bareIssue, `"creator":{"accountId":"user"}`, `"creator":null`, 1)))

	issues, err := client.UpdatedSince(context.Background(), time.Now())
	require.NoError(t, err)
	require.Len(t, issues, 1)
	require.False(t, issues[0].IsCreatedByAssignee)
}

func TestASearchReadsAllPages(t *testing.T) {
	t.Parallel()
	client, queries := newSearchClient(t, map[string]string{
		"":    `{"isLast":false,"nextPageToken":"two","issues":[` + fullIssue + `]}`,
		"two": `{"isLast":true,"issues":[` + bareIssue + `]}`,
	})

	issues, err := client.UpdatedSince(context.Background(), time.Now().Add(-time.Hour))
	require.NoError(t, err)
	require.Len(t, issues, 2)
	require.Equal(t, model.TicketID("PROJ-1234"), issues[0].Ticket.ID)
	require.Equal(t, model.TicketID("PROJ-5678"), issues[1].Ticket.ID)
	first, second := <-queries, <-queries
	require.Contains(t, first.Get("jql"), "assignee = currentUser() AND updated >= ")
	require.Equal(t, first.Get("jql"), second.Get("jql"))
	require.Equal(t, first.Get("fields"), second.Get("fields"))
}

func TestASearchFailsIfAPageIsMissing(t *testing.T) {
	t.Parallel()
	for name, bodies := range map[string]map[string]string{
		"no token":       {"": `{"isLast":false,"issues":[]}`},
		"repeated token": {"": `{"nextPageToken":"two","issues":[]}`, "two": `{"nextPageToken":"two","issues":[]}`},
		"rejected page":  {"": `{"nextPageToken":"two","issues":[]}`},
		"not JSON":       {"": `not JSON`},
	} {
		client, _ := newSearchClient(t, bodies)
		issues, err := client.UpdatedSince(context.Background(), time.Now())
		require.ErrorIs(t, err, errBadResponse, name)
		require.Empty(t, issues, name)
	}
}

func TestASearchRejectsAnIssueWithoutTheNeededFields(t *testing.T) {
	t.Parallel()
	for _, field := range []string{
		`"summary":"Fix typo"`,
		`"issuetype":{"name":"Task"}`,
		`"created":"2026-01-31T09:18:00.000+0000"`,
		`"updated":"2026-02-01T10:00:00.000+0000"`,
		`"assignee":{"accountId":"user"}`,
		`"statusCategory":{"key":"done"}`,
	} {
		require.Contains(t, bareIssue, field)
		client, _ := newSearchClient(t, lastPage(strings.Replace(bareIssue, field, `"other":null`, 1)))
		_, err := client.UpdatedSince(context.Background(), time.Now())
		require.ErrorIs(t, err, errBadResponse, field)
		require.ErrorContains(t, err, "PROJ-5678", field)
	}
}

func TestASearchRejectsAnIssueWithABadKeyOrABadUpdateTime(t *testing.T) {
	t.Parallel()
	for field, bad := range map[string]string{
		`"key":"PROJ-5678"`:                        `"key":"PROJ-5678\u001b[2J"`,
		`"updated":"2026-02-01T10:00:00.000+0000"`: `"updated":"yesterday"`,
	} {
		require.Contains(t, bareIssue, field)
		client, _ := newSearchClient(t, lastPage(strings.Replace(bareIssue, field, bad, 1)))
		_, err := client.UpdatedSince(context.Background(), time.Now())
		require.ErrorIs(t, err, errBadResponse, bad)
	}
}

func TestAnUnknownOrMissingPriorityGivesNoPriority(t *testing.T) {
	t.Parallel()
	const field = `"priority":null`
	require.Contains(t, bareIssue, field)
	for _, priority := range []string{`"other":null`, field, `"priority":{"name":"HIGH (migrated)"}`, `"priority":{}`} {
		client, _ := newSearchClient(t, lastPage(strings.Replace(bareIssue, field, priority, 1)))
		issues, err := client.UpdatedSince(context.Background(), time.Now())
		require.NoError(t, err, priority)
		require.Len(t, issues, 1)
		require.Equal(t, model.NoPriority, issues[0].Ticket.Priority, priority)
	}
}

func TestASearchWithAWrongTokenFailsWithoutTheToken(t *testing.T) {
	t.Parallel()
	server, _ := newSearchServer(t, lastPage())
	wrongToken := "wrong-token-55c2e0"
	client := newTestClient(t, server, wrongToken)

	_, err := client.UpdatedSince(context.Background(), time.Now())
	require.ErrorIs(t, err, errRejected)
	require.NotContains(t, err.Error(), wrongToken)
}

func TestTheUpdateQueryReachesBackPastTheGivenTime(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 31, 12, 0, 0, 0, time.UTC)
	for _, test := range []struct {
		since time.Time
		want  string
	}{
		{now.Add(-90 * time.Minute), `"-91m"`},
		{now.Add(-90*time.Minute - time.Second), `"-92m"`},
		{now.Add(-90 * time.Minute).In(time.FixedZone("east", 5*60*60)), `"-91m"`},
		{now, `"-1m"`},
		{now.Add(time.Hour), `"-1m"`},
	} {
		require.Contains(t, updatedSinceQuery(test.since, now), "updated >= "+test.want)
	}
}

func TestFindAssignedAsksForTheOneTicketOfTheUser(t *testing.T) {
	t.Parallel()
	client, queries := newSearchClient(t, lastPage(fullIssue))
	found, ok, err := client.FindAssigned(context.Background(), "PROJ-1234")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, model.TicketID("PROJ-1234"), found.Ticket.ID)
	require.Contains(t, (<-queries).Get("jql"), `key = "PROJ-1234" AND assignee = currentUser()`)

	client, _ = newSearchClient(t, lastPage())
	_, ok, err = client.FindAssigned(context.Background(), "PROJ-1234")
	require.NoError(t, err)
	require.False(t, ok)

	for _, id := range []model.TicketID{"", "proj-1234", `PROJ-1" OR key = "PROJ-2`} {
		_, _, err = client.FindAssigned(context.Background(), id)
		require.ErrorIs(t, err, errBadTicketID, "%q", id)
	}
}
