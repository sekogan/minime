package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/jira"
	"github.com/sekogan/minime/internal/launch"
	"github.com/sekogan/minime/internal/match"
	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/tmux"
)

// newIssue is a page of a Jira search with one new ticket.
const newIssue = `{"isLast":true,"issues":[{"key":"PROJ-1234","fields":{
	"summary":"Login timeout on retry",
	"issuetype":{"name":"Bug"},
	"status":{"name":"Open","statusCategory":{"key":"new"}},
	"created":"2026-01-31T09:18:00.000+0000",
	"updated":"2026-02-01T10:00:00.000+0000",
	"creator":{"accountId":"other"},
	"assignee":{"accountId":"user"},
	"project":{"key":"PROJ"}}}]}`

type fakeJira struct {
	body string
}

func (j fakeJira) RoundTrip(request *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(j.body)),
		Request:    request,
	}, nil
}

// rulesConfig returns a config text with the rules. Each rule is a YAML
// map on one line.
func rulesConfig(rules ...string) string {
	return minimalConfigText + "watchers:\n  jira:\n    rules:\n      - " + strings.Join(rules, "\n      - ") + "\n"
}

func TestJiraWatcherIsOffWithoutItsSection(t *testing.T) {
	t.Parallel()
	for _, section := range []string{"", "watchers:\n", "watchers: {}\n"} {
		require.Nil(t, mustParseConfig(t, minimalConfigText+section).ticketMatcher, section)
	}
}

func mustMatch(t *testing.T, matcher *match.Matcher, subject match.Subject) match.Result {
	t.Helper()
	result, ok := matcher.Match(subject)
	require.True(t, ok, subject)
	return result
}

func TestRuleTakesEachKindOfCondition(t *testing.T) {
	t.Parallel()
	matcher := mustParseConfig(t, rulesConfig(
		`{when: {type: Bug, project: PROJ}, action: add}`,
		`{when: {title: {glob: "*[DRAFT]*"}}, action: skip}`,
		`{when: {labels: {regexp: '.*repo:(?P<repo>[a-z]+).*'}}, action: start, directory: "/src/{repo}"}`,
		`{action: start, directory: /inbox, prompt: "do {ticket}"}`,
	)).ticketMatcher
	require.Equal(t, "add", mustMatch(t, matcher, match.Subject{"type": "Bug", "project": "PROJ"}).Action)
	require.Equal(t, 3, mustMatch(t, matcher, match.Subject{"type": "Bug", "project": "OTHER"}).RuleIndex)
	require.Equal(t, "skip", mustMatch(t, matcher, match.Subject{"title": "a [DRAFT] b"}).Action)
	params, err := mustMatch(t, matcher, match.Subject{"labels": "urgent, repo:web"}).Expand()
	require.NoError(t, err)
	require.Equal(t, map[string]string{"directory": "/src/web"}, params)
	params, err = mustMatch(t, matcher, match.Subject{"ticket": "PROJ-1234"}).Expand()
	require.NoError(t, err)
	require.Equal(t, map[string]string{"directory": "/inbox", "prompt": "do PROJ-1234"}, params)
}

func TestBadRuleIsAnErrorThatNamesIt(t *testing.T) {
	t.Parallel()
	const last = "{action: skip}"
	for _, rule := range []string{
		`{when: {type: Bug}, action: unknown}`,
		`{when: {type: Bug}}`,
		`{when: {type: Bug}, action: add, unknown: x}`,
		`{when: {type: Bug}, action: start}`,
		`{when: {unknown: Bug}, action: add}`,
		`{when: {type: {regexp: "("}}, action: add}`,
		`{action: add}`,
	} {
		_, err := parseConfigText(rulesConfig(`{when: {type: Epic}, action: add}`, rule, last))
		require.ErrorContains(t, err, jiraRulesKey+"[1]:", rule)
	}
	_, err := parseConfigText(rulesConfig(last, `{when: {type: Bug}, action: add}`))
	require.ErrorContains(t, err, jiraRulesKey+"[0]:")
	_, err = parseConfigText(minimalConfigText + "watchers: {jira: {}}\n")
	require.ErrorContains(t, err, jiraRulesKey+":")
}

func TestDirectoryOfARuleExpandsOnlyTheHomePrefixOfTheConfig(t *testing.T) {
	t.Parallel()
	for _, test := range []struct{ dir, title, want string }{
		{dir: "~/src/web", want: "/home/user/src/web"},
		{dir: "/src/web", want: "/src/web"},
		{dir: "~/{title}/../web", title: "a/b", want: "/home/user/a/b/../web"},
		{dir: "{title}/web", title: "/src", want: "/src/web"},
		{dir: "{title}/web", title: "~", want: "~/web"},
		{dir: "{title}", title: "~/web", want: "~/web"},
		{dir: "~/{title}", title: "~/web", want: "/home/user/~/web"},
	} {
		matcher := mustParseConfig(t, rulesConfig(fmt.Sprintf("{action: start, directory: %q}", test.dir))).ticketMatcher
		params, err := mustMatch(t, matcher, match.Subject{"title": test.title}).Expand()
		require.NoError(t, err, test.dir)
		require.Equal(t, test.want, params["directory"], test.dir)
	}
}

func TestDirectoryOfARuleMustBeAbsoluteOrUnderHome(t *testing.T) {
	t.Parallel()
	for _, dir := range []string{"", "web", "./web", "web/{ticket}", "~", "~other/web", "~{ticket}/web", "$HOME/web", "{ticket/web"} {
		_, err := parseConfigText(rulesConfig(`{when: {type: Epic}, action: add}`, fmt.Sprintf("{action: start, directory: %q}", dir)))
		require.ErrorIs(t, err, errBadDirectory, "%q", dir)
		require.ErrorContains(t, err, jiraRulesKey+"[1]:", "%q", dir)
	}
}

func TestDirectoryOfARuleUnderHomeNeedsTheHomeDirectory(t *testing.T) {
	t.Parallel()
	_, err := parseConfig(lookupIn(nil), []byte(rulesConfig("{action: start, directory: /src/web}")))
	require.NoError(t, err)
	_, err = parseConfig(lookupIn(nil), []byte(rulesConfig("{action: start, directory: ~/src/web}")))
	require.ErrorIs(t, err, errUnsetVariable)
	require.ErrorContains(t, err, jiraRulesKey+"[0]:")
}

func TestLastRuleMayHaveConditions(t *testing.T) {
	t.Parallel()
	matcher := mustParseConfig(t, rulesConfig(`{when: {type: Bug}, action: add}`)).ticketMatcher
	_, ok := matcher.Match(match.Subject{"type": "Epic"})
	require.False(t, ok)
}

func TestBadConditionIsAnError(t *testing.T) {
	t.Parallel()
	for _, condition := range []string{
		`{}`,
		`{unknown: x}`,
		`{glob: x, regexp: y}`,
		`{glob: x, glob: y}`,
		`[Bug]`,
	} {
		_, err := parseConfigText(rulesConfig(`{when: {type: `+condition+`}, action: add}`, `{action: skip}`))
		require.ErrorIs(t, err, errBadCondition, condition)
	}
	for _, condition := range []string{``, `null`, `{glob: }`, `{regexp: null}`} {
		_, err := parseConfigText(rulesConfig(`{when: {type: `+condition+`}, action: add}`, `{action: skip}`))
		require.ErrorIs(t, err, errNoValue, condition)
		require.ErrorContains(t, err, jiraRulesKey+"[0]:", condition)
	}
	mustParseConfig(t, rulesConfig(`{when: {type: ""}, action: add}`, `{action: skip}`))
	for _, content := range []string{
		rulesConfig(`{when: {type: {glob: [x]}}, action: add}`, `{action: skip}`),
		minimalConfigText + "watchers: {unknown: 1}\n",
		minimalConfigText + "watchers: {jira: {unknown: 1}}\n",
	} {
		_, err := parseConfigText(content)
		require.Error(t, err, content)
	}
}

func TestSubjectHoldsTheFieldsThatAreNotEmpty(t *testing.T) {
	t.Parallel()
	require.Equal(t, match.Subject{
		"ticket":     "PROJ-1234",
		"project":    "PROJ",
		"type":       "Bug",
		"priority":   "High",
		"status":     "Open",
		"title":      "Login timeout",
		"components": "storage, net",
		"labels":     "urgent, repo:web",
		"parent":     "PROJ-1000",
	}, subjectFromIssue(jira.Issue{
		Ticket:       model.Ticket{ID: "PROJ-1234", Title: "Login timeout", Type: "Bug"},
		ProjectKey:   "PROJ",
		PriorityName: "High",
		StatusName:   "Open",
		Components:   []string{"storage", "net"},
		Labels:       []string{"urgent", "repo:web"},
		ParentID:     "PROJ-1000",
	}))
	require.Equal(t, match.Subject{"ticket": "PROJ-1234"}, subjectFromIssue(jira.Issue{Ticket: model.Ticket{ID: "PROJ-1234"}}))
}

func runWatchers(ctx context.Context, f launchFixture, matcher *match.Matcher, server *tmux.Server, jiraBody string) error {
	settings := pickerSettings{dataDir: f.dataDir, pluginVersionsDir: filepath.Dir(f.config.PluginDir), launch: f.config, jira: f.jira, maxLiveSessions: 2, ticketMatcher: matcher}
	set, err := newWatcherSet(f.store, settings, server, fakeJira{body: jiraBody})
	if err != nil {
		return err
	}
	return set.run(ctx, true)
}

func TestNewTicketBecomesOneRunningWindow(t *testing.T) {
	t.Parallel()
	f := newLaunchFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), recordWaitTimeout)
	defer cancel()
	workDir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	matcher := mustParseConfig(t, rulesConfig(
		fmt.Sprintf("{action: start, directory: %q, prompt: %q}", workDir, "do {ticket}"),
	)).ticketMatcher
	run := func() error {
		return runWatchers(ctx, f, matcher, f.server, newIssue)
	}

	require.NoError(t, run())
	windows, err := f.server.LiveInstances(ctx)
	require.NoError(t, err)
	require.Len(t, windows, 1)
	ticket, sessions, err := f.store.TicketWithSessions(ctx, "PROJ-1234")
	require.NoError(t, err)
	require.Equal(t, time.Date(2026, 1, 31, 9, 18, 0, 0, time.UTC), ticket.CreatedAt)
	require.Equal(t, time.Date(2026, 2, 1, 10, 0, 0, 0, time.UTC), ticket.UpdatedAt)
	require.Len(t, sessions, 1)
	require.Equal(t, workDir, sessions[0].WorkDir)
	require.Equal(t, ticket.Title, sessions[0].Name)
	require.Equal(t, map[model.InstanceID]model.TicketID{sessions[0].InstanceID: ticket.ID}, windows)
	record := f.waitForRecord(t, sessions[0].InstanceID)
	f.requireCommandLine(t, record, sessions[0].InstanceID, launch.SessionIDFlag, sessions[0].ID)
	require.Equal(t, "do PROJ-1234", record.Arguments[len(record.Arguments)-1])

	require.NoError(t, run())
	again, err := f.server.LiveInstances(ctx)
	require.NoError(t, err)
	require.Equal(t, windows, again)
	_, sessions, err = f.store.TicketWithSessions(ctx, "PROJ-1234")
	require.NoError(t, err)
	require.Len(t, sessions, 1)
	require.Equal(t, model.StateAsking, sessions[0].State)
	pending, err := f.tracker.PendingInstances(ctx)
	require.NoError(t, err)
	require.Empty(t, pending, "the run applies every new log line")
}

func TestMovedTicketKeepsOnePendingSession(t *testing.T) {
	t.Parallel()
	f := newLaunchFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), recordWaitTimeout)
	defer cancel()
	server, err := tmux.NewOnSocket(filepath.Join(t.TempDir(), "no-server"))
	require.NoError(t, err)
	matcher := mustParseConfig(t, rulesConfig(fmt.Sprintf("{action: start, directory: %q}", t.TempDir()))).ticketMatcher
	movedIssue := strings.ReplaceAll(newIssue, "PROJ-1234", "OTHER-55")
	for _, answer := range []struct {
		body     string
		ticketID model.TicketID
	}{{newIssue, "PROJ-1234"}, {movedIssue, "OTHER-55"}} {
		require.ErrorIs(t, runWatchers(ctx, f, matcher, server, answer.body), errNoAnswer)
		sessions, err := f.store.SessionSummaries(ctx)
		require.NoError(t, err)
		require.Len(t, sessions, 1)
		require.Equal(t, model.StatePending, sessions[0].Session.State)
		require.Equal(t, answer.ticketID, sessions[0].Session.TicketID)
	}
	_, _, err = f.store.TicketWithSessions(ctx, "PROJ-1234")
	require.ErrorIs(t, err, model.ErrNotFound)
}

func TestWatchersStopNoSessionWhenTheServerDoesNotAnswer(t *testing.T) {
	t.Parallel()
	f := newLaunchFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), recordWaitTimeout)
	defer cancel()
	server, err := tmux.NewOnSocket(filepath.Join(t.TempDir(), "no-server"))
	require.NoError(t, err)
	const sessionID = model.SessionID("live")
	require.NoError(t, f.store.Update(ctx, func() error {
		require.NoError(t, f.store.AddInstance(ctx, model.Instance{ID: "k3f9", ForegroundSessionID: sessionID}))
		return f.store.AddSession(ctx, model.Session{ID: sessionID, InstanceID: "k3f9", WorkDir: "/work", State: model.StateReady, StateSince: time.Now()})
	}))
	require.ErrorIs(t, runWatchers(ctx, f, nil, server, newIssue), errNoAnswer)
	require.True(t, f.loadSession(t, ctx, sessionID).IsLive())
}

type silentWatcher struct{}

func (silentWatcher) Name() string { return "silent" }

func (silentWatcher) Watch(ctx context.Context, _ time.Time) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestWatcherEndsAtItsDeadline(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), recordWaitTimeout)
	defer cancel()
	watcher := deadlineWatcher{Watcher: silentWatcher{}, timeout: time.Millisecond}
	require.ErrorIs(t, watcher.Watch(ctx, time.Now()), context.DeadlineExceeded)
	require.NoError(t, ctx.Err())
}

func addPendingSession(t *testing.T, ctx context.Context, f launchFixture, id model.SessionID, ticketID model.TicketID, workDir string) {
	t.Helper()
	session, err := model.NewPendingSession(id, workDir, ticketID, "Login timeout", "do it", "", time.Now())
	require.NoError(t, err)
	require.NoError(t, f.store.AddSession(ctx, session))
}

func TestPendingSessionWaitsForAMissingInstanceProgram(t *testing.T) {
	t.Parallel()
	const sessionID = model.SessionID("5b0d1c2e-0000-4000-8000-000000000001")
	f := newLaunchFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), recordWaitTimeout)
	defer cancel()
	addPendingSession(t, ctx, f, sessionID, model.NoTicket, t.TempDir())

	broken := f
	broken.config.InstanceCommand = []string{"no-such-program"}
	require.ErrorIs(t, runWatchers(ctx, broken, nil, f.server, newIssue), exec.ErrNotFound)
	require.Equal(t, model.StatePending, f.loadSession(t, ctx, sessionID).State)

	require.NoError(t, runWatchers(ctx, f, nil, f.server, newIssue))
	require.True(t, f.loadSession(t, ctx, sessionID).IsLive())
}
