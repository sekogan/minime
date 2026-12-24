package match

import (
	"testing"

	"github.com/stretchr/testify/require"
)

var ticketSchema = Schema{
	Fields: []string{"ticket", "project", "type", "priority", "status", "title", "components", "labels", "parent"},
	Actions: []Action{
		{Name: "start", Params: []ActionParam{{Name: "directory", Required: true}, {Name: "prompt"}}},
		{Name: "add"},
		{Name: "skip"},
	},
}

var pullRequestSchema = Schema{
	Fields: []string{"repo", "number", "branch", "base", "title", "check", "conclusion"},
	Actions: []Action{
		{Name: "prompt", Params: []ActionParam{{Name: "ticket", Required: true}, {Name: "text", Required: true}}},
		{Name: "start", Params: []ActionParam{{Name: "ticket", Required: true}, {Name: "directory", Required: true}, {Name: "prompt"}}},
		{Name: "skip"},
	},
}

var skipRule = Rule{Action: "skip"}

func newTestMatcher(t *testing.T, rules ...Rule) *Matcher {
	t.Helper()
	matcher, err := New(ticketSchema, rules)
	require.NoError(t, err)
	return matcher
}

func matches(t *testing.T, condition Condition, subject Subject) bool {
	t.Helper()
	_, ok := newTestMatcher(t, Rule{When: []Condition{condition}, Action: "add"}).Match(subject)
	return ok
}

func mustMatch(t *testing.T, matcher *Matcher, subject Subject) Result {
	t.Helper()
	result, ok := matcher.Match(subject)
	require.True(t, ok, subject)
	return result
}

func TestTheFirstRuleWhoseConditionsAllMatchWins(t *testing.T) {
	t.Parallel()
	matcher := newTestMatcher(t,
		Rule{When: []Condition{{Field: "project", Pattern: "PROJ"}, {Field: "type", Pattern: "Epic"}}, Action: "add"},
		Rule{When: []Condition{{Field: "project", Pattern: "PROJ"}}, Action: "start", Params: map[string]string{"directory": "/home/user/a"}},
		Rule{When: []Condition{{Field: "type", Pattern: "Epic"}}, Action: "skip"},
		Rule{Action: "add"},
	)
	for _, test := range []struct {
		subject Subject
		index   int
		action  string
	}{
		{Subject{"project": "PROJ", "type": "Epic"}, 0, "add"},
		{Subject{"project": "PROJ", "type": "Bug"}, 1, "start"},
		{Subject{"project": "OTHER", "type": "Epic"}, 2, "skip"},
		{Subject{"project": "OTHER", "type": "Bug"}, 3, "add"},
		{nil, 3, "add"},
	} {
		result := mustMatch(t, matcher, test.subject)
		require.Equal(t, test.index, result.RuleIndex, test.subject)
		require.Equal(t, test.action, result.Action, test.subject)
	}
}

func TestASubjectMayMatchNoRule(t *testing.T) {
	t.Parallel()
	matcher := newTestMatcher(t,
		Rule{When: []Condition{{Field: "type", Pattern: "Epic"}}, Action: "add"},
		Rule{When: []Condition{{Field: "type", Pattern: "Bug"}}, Action: "add"},
	)
	require.Equal(t, 1, mustMatch(t, matcher, Subject{"type": "Bug"}).RuleIndex)
	_, ok := matcher.Match(Subject{"type": "Task"})
	require.False(t, ok)
}

func TestAnAbsentFieldMatchesNoCondition(t *testing.T) {
	t.Parallel()
	for _, condition := range []Condition{
		{Field: "parent", Kind: Equals},
		{Field: "parent", Pattern: "*", Kind: Glob},
		{Field: "parent", Pattern: ".*", Kind: Regexp},
	} {
		require.False(t, matches(t, condition, Subject{"ticket": "PROJ-1234"}), condition)
		require.True(t, matches(t, condition, Subject{"parent": ""}), condition)
	}
}

func TestAConditionMatchesTheWholeValue(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		kind           ConditionKind
		pattern, value string
		want           bool
	}{
		{Equals, "a.c", "a.c", true},
		{Equals, "a.c", "abc", false},
		{Equals, "bug", "Bug", false},
		{Equals, "a", "a\n", false},
		{Glob, "*storage*", "net, storage/disk", true},
		{Glob, "a*c", "a/b/c", true},
		{Glob, "a*c", "a\nc", true},
		{Glob, "a*", "ba", false},
		{Glob, "a?c", "aéc", true},
		{Glob, "a?c", "ac", false},
		{Glob, "*[DRAFT]*", "a [DRAFT] b", true},
		{Glob, "*[DRAFT]*", "D", false},
		{Glob, `a\*`, `a\b`, true},
		{Regexp, "a|b", "a", true},
		{Regexp, "a|b", "ab", false},
		{Regexp, "b", "abc", false},
		{Regexp, "a.*", "abc", true},
		{Glob, "*[ci]*", "fix [CI] job", false},
		{Regexp, `.*\[ci\].*`, "fix [CI] job", false},
		{Regexp, `(?i).*\[ci\].*`, "fix [CI] job", true},
	} {
		condition := Condition{Field: "title", Pattern: test.pattern, Kind: test.kind}
		require.Equal(t, test.want, matches(t, condition, Subject{"title": test.value}), test)
	}
}

func TestAPlaceholderTakesAFieldOrANamedGroup(t *testing.T) {
	t.Parallel()
	matcher := newTestMatcher(t,
		Rule{
			When:   []Condition{{Field: "labels", Pattern: `.*repo:(?P<repo>[a-z0-9-]+).*`, Kind: Regexp}},
			Action: "start",
			Params: map[string]string{"directory": "/home/user/src/{repo}.git", "prompt": "Read {ticket}: {title}"},
		},
		skipRule,
	)
	params, err := mustMatch(t, matcher, Subject{"ticket": "PROJ-1234", "labels": "x, repo:web-ui, y", "title": "use {ticket}; $1"}).Expand()
	require.NoError(t, err)
	require.Equal(t, map[string]string{
		"directory": "/home/user/src/web-ui.git",
		"prompt":    "Read PROJ-1234: use {ticket}; $1",
	}, params)
}

func TestOnlyACompletePlaceholderStartsAText(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]bool{
		"{repo}":     true,
		"{repo}/src": true,
		"src/{repo}": false,
		"{repo":      false,
		"{a{repo}":   false,
		"":           false,
	} {
		require.Equal(t, want, StartsWithPlaceholder(text), "%q", text)
	}
}

func TestAPlaceholderWithoutAValueFailsOnlyTheExpansion(t *testing.T) {
	t.Parallel()
	for placeholder, want := range map[string]error{
		"{repo}":   errBadPlaceholder,
		"{}":       errBadPlaceholder,
		"{parent}": errAbsentField,
	} {
		matcher := newTestMatcher(t,
			Rule{
				When:   []Condition{{Field: "labels", Pattern: `repo:(?P<repo>.+)`, Kind: Regexp}},
				Action: "add",
			},
			Rule{Action: "start", Params: map[string]string{"directory": "/home/user/" + placeholder}},
		)
		result := mustMatch(t, matcher, Subject{"ticket": "PROJ-1234"})
		require.Equal(t, "start", result.Action)
		_, err := result.Expand()
		require.ErrorIs(t, err, want, placeholder)
	}
}

func TestAGroupThatTookNoPartInTheMatchHasNoValue(t *testing.T) {
	t.Parallel()
	matcher, err := New(ticketSchema, []Rule{
		{
			When: []Condition{
				{Field: "title", Pattern: `(?:repo:(?P<repo>[a-z]+) )?.*`, Kind: Regexp},
				{Field: "labels", Pattern: `(?:(?P<ticket>[a-z]+)!)?.*`, Kind: Regexp},
			},
			Action: "start",
			Params: map[string]string{"directory": "/src/{repo}", "prompt": "{ticket}"},
		},
		skipRule,
	})
	require.NoError(t, err)
	subject := Subject{"ticket": "PROJ-1234", "title": "repo:web fix", "labels": "urgent"}
	params, err := mustMatch(t, matcher, subject).Expand()
	require.NoError(t, err)
	require.Equal(t, map[string]string{"directory": "/src/web", "prompt": "PROJ-1234"}, params)

	subject["title"] = "fix"
	_, err = mustMatch(t, matcher, subject).Expand()
	require.ErrorIs(t, err, errBadPlaceholder)
}

func TestABadRuleIsReportedWithItsIndex(t *testing.T) {
	t.Parallel()
	condition := []Condition{{Field: "ticket", Pattern: "PROJ-1234"}}
	goodRule := Rule{When: condition, Action: "add"}
	for name, test := range map[string]struct {
		rules []Rule
		index int
		err   error
	}{
		"unknown action":      {[]Rule{goodRule, {When: condition, Action: "stop"}, skipRule}, 1, errUnknownAction},
		"unknown parameter":   {[]Rule{goodRule, {When: condition, Action: "add", Params: map[string]string{"prompt": "x"}}, skipRule}, 1, errUnknownParam},
		"missing parameter":   {[]Rule{goodRule, {Action: "start", Params: map[string]string{"prompt": "x"}}}, 1, errMissingParam},
		"empty parameter":     {[]Rule{goodRule, {Action: "start", Params: map[string]string{"directory": ""}}}, 1, errMissingParam},
		"unknown field":       {[]Rule{{When: []Condition{{Field: "repo"}}, Action: "add"}, skipRule}, 0, errUnknownField},
		"unknown kind":        {[]Rule{{When: []Condition{{Field: "ticket", Kind: Regexp + 1}}, Action: "add"}, skipRule}, 0, errBadKind},
		"bad regexp":          {[]Rule{goodRule, {When: []Condition{{Field: "ticket", Pattern: "(", Kind: Regexp}}, Action: "add"}, skipRule}, 1, errBadPattern},
		"unbalanced regexp":   {[]Rule{{When: []Condition{{Field: "ticket", Pattern: "a)|(?:b", Kind: Regexp}}, Action: "add"}, skipRule}, 0, errBadPattern},
		"no condition before": {[]Rule{goodRule, skipRule, skipRule}, 1, errUnreachableRules},
	} {
		_, err := New(ticketSchema, test.rules)
		var badRule *BadRuleError
		require.ErrorAs(t, err, &badRule, name)
		require.Equal(t, test.index, badRule.Index, name)
		require.ErrorIs(t, err, test.err, name)
	}
}

func TestNoRulesAreAnError(t *testing.T) {
	t.Parallel()
	_, err := New(ticketSchema, nil)
	require.ErrorIs(t, err, errNoRules)
}

func TestADifferentSchemaBuildsAMatcher(t *testing.T) {
	t.Parallel()
	matcher, err := New(pullRequestSchema, []Rule{
		{When: []Condition{{Field: "conclusion", Pattern: "success|skipped", Kind: Regexp}}, Action: "skip"},
		{
			When:   []Condition{{Field: "branch", Pattern: `(?P<ticket>[A-Z]+-[0-9]+)-.*`, Kind: Regexp}},
			Action: "prompt",
			Params: map[string]string{"ticket": "{ticket}", "text": "The check {check} failed."},
		},
		skipRule,
	})
	require.NoError(t, err)
	result := mustMatch(t, matcher, Subject{"conclusion": "failure", "branch": "PROJ-1234-fix", "check": "lint"})
	require.Equal(t, "prompt", result.Action)
	params, err := result.Expand()
	require.NoError(t, err)
	require.Equal(t, map[string]string{"ticket": "PROJ-1234", "text": "The check lint failed."}, params)
}
