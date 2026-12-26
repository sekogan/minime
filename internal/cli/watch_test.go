package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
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
	return jiraConfigText + "watchers:\n  max-live-sessions: 2\n  jira:\n    rules:\n      - " + strings.Join(rules, "\n      - ") + "\n"
}

func TestWatchersAreOffWithoutTheirSection(t *testing.T) {
	t.Parallel()
	require.Nil(t, mustParseConfig(t, jiraConfigText).watchers)
	settings := mustParseConfig(t, jiraConfigText+"watchers: {max-live-sessions: 2}\n").watchers
	require.Equal(t, &watcherSettings{maxLiveSessions: 2}, settings)
}

func TestSessionLimitIsRequiredAndPositive(t *testing.T) {
	t.Parallel()
	for section, want := range map[string]error{
		"{}":                        errMissingConfigKey,
		"{jira: {rules: []}}":       errMissingConfigKey,
		"{max-live-sessions: 0}":    errBadLimit,
		"{max-live-sessions: -1}":   errBadLimit,
		"{max-live-sessions: null}": errMissingConfigKey,
	} {
		_, err := parseConfigText(jiraConfigText + "watchers: " + section + "\n")
		require.ErrorIs(t, err, want, section)
		require.ErrorContains(t, err, maxLiveSessionsKey, section)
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
	)).watchers.ticketMatcher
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
	_, err = parseConfigText(jiraConfigText + "watchers: {max-live-sessions: 2, jira: {}}\n")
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
		matcher := mustParseConfig(t, rulesConfig(fmt.Sprintf("{action: start, directory: %q}", test.dir))).watchers.ticketMatcher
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
	matcher := mustParseConfig(t, rulesConfig(`{when: {type: Bug}, action: add}`)).watchers.ticketMatcher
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
		jiraConfigText + "watchers: {max-live-sessions: 2, unknown: 1}\n",
		jiraConfigText + "watchers: {max-live-sessions: 2, jira: {unknown: 1}}\n",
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

func TestNewTicketBecomesOneRunningWindow(t *testing.T) {
	t.Parallel()
	f := newLaunchFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), recordWaitTimeout)
	defer cancel()
	workDir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	watchers := mustParseConfig(t, rulesConfig(
		fmt.Sprintf("{action: start, directory: %q, prompt: %q}", workDir, "do {ticket}"),
	)).watchers
	settings := pickerSettings{dataDir: f.dataDir, pluginVersionsDir: filepath.Dir(f.config.PluginDir), launch: f.config, jira: f.jira, watchers: watchers}
	run := func() error {
		return runWatchers(ctx, f.store, settings, f.server, fakeJira{body: newIssue})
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
	watchers := mustParseConfig(t, rulesConfig(fmt.Sprintf("{action: start, directory: %q}", t.TempDir()))).watchers
	settings := pickerSettings{dataDir: f.dataDir, pluginVersionsDir: filepath.Dir(f.config.PluginDir), launch: f.config, jira: f.jira, watchers: watchers}
	movedIssue := strings.ReplaceAll(newIssue, "PROJ-1234", "OTHER-55")
	for _, answer := range []struct {
		body     string
		ticketID model.TicketID
	}{{newIssue, "PROJ-1234"}, {movedIssue, "OTHER-55"}} {
		require.NoError(t, runWatchers(ctx, f.store, settings, server, fakeJira{body: answer.body}))
		sessions, err := f.store.SessionSummaries(ctx)
		require.NoError(t, err)
		require.Len(t, sessions, 1)
		require.Equal(t, model.StatePending, sessions[0].Session.State)
		require.Equal(t, answer.ticketID, sessions[0].Session.TicketID)
	}
	_, _, err = f.store.TicketWithSessions(ctx, "PROJ-1234")
	require.ErrorIs(t, err, model.ErrNotFound)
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

// runWatcherProgram runs "mm watcher run". No tmux server is visible to
// it.
func runWatcherProgram(t *testing.T, programPath, config string) (string, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), recordWaitTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, programPath, "watcher", "run")
	command.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		homeVariable + "=" + t.TempDir(),
		configHomeVariable + "=" + writeConfig(t, config),
		dataHomeVariable + "=" + t.TempDir(),
		"TMUX_TMPDIR=" + t.TempDir(),
	}
	output, err := command.CombinedOutput()
	return string(output), err
}

func TestWatcherRunExitsWithAnErrorOnlyAfterAFailure(t *testing.T) {
	t.Parallel()
	programPath := buildProgram(t)
	output, err := runWatcherProgram(t, programPath, jiraConfigText)
	require.NoError(t, err, "a config without the section \"watchers\" is valid: %s", output)

	missingTokenPath := filepath.Join(t.TempDir(), "missing-token")
	config := strings.Replace(rulesConfig("{action: skip}"), testJiraTokenPath, missingTokenPath, 1)
	output, err = runWatcherProgram(t, programPath, config)
	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr)
	require.Contains(t, output, missingTokenPath)
}

func TestWatcherRunIsPlumbingWithoutArguments(t *testing.T) {
	t.Parallel()
	require.ErrorIs(t, Run(context.Background(), []string{"watcher", "run", "extra"}, &bytes.Buffer{}), errUnexpectedArguments)
	found, _, err := findCommand([]string{"watcher", "run"})
	require.NoError(t, err)
	require.True(t, found.isPlumbing)
}
