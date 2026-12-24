package cli

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/match"
)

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
