package cli

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"

	"go.yaml.in/yaml/v3"

	"github.com/sekogan/minime/internal/match"
	"github.com/sekogan/minime/internal/watch"
)

// The fields of a ticket that the rules of "watchers.jira" can test.
const (
	ticketField     = "ticket"
	projectField    = "project"
	typeField       = "type"
	priorityField   = "priority"
	statusField     = "status"
	titleField      = "title"
	componentsField = "components"
	labelsField     = "labels"
	parentField     = "parent"
)

// The keys of a condition that is not a plain text.
const (
	globKey   = "glob"
	regexpKey = "regexp"
)

var ticketSchema = match.Schema{
	Fields: []string{
		ticketField, projectField, typeField, priorityField, statusField, titleField,
		componentsField, labelsField, parentField,
	},
	Actions: watch.TicketActions,
}

var (
	errBadCondition = errors.New("bad condition")
	errNoValue      = errors.New("the condition has no value")
	errBadLimit     = errors.New("the limit is not positive")
	errBadDirectory = errors.New(`the directory starts with neither "/" nor "~/"`)
)

type watchersConfig struct {
	MaxLiveSessions *int `yaml:"max-live-sessions"`
	// Jira is nil if the key is absent or null.
	Jira *jiraWatcherConfig `yaml:"jira"`
}

type jiraWatcherConfig struct {
	Rules []ruleConfig `yaml:"rules"`
}

// ruleConfig is one rule of a watcher. Params holds every key that is not
// "when" or "action".
type ruleConfig struct {
	When   map[string]conditionConfig `yaml:"when"`
	Action string                     `yaml:"action"`
	Params map[string]string          `yaml:",inline"`
}

// conditionConfig is one condition of a rule. pattern is nil if the
// condition has no value. YAML does not call UnmarshalYAML for null.
type conditionConfig struct {
	kind    match.ConditionKind
	pattern *string
}

// UnmarshalYAML reads a plain text or a map with the one key "glob" or
// "regexp".
func (c *conditionConfig) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		c.kind = match.Equals
		return node.Decode(&c.pattern)
	}
	if node.Kind != yaml.MappingNode || len(node.Content) != 2 {
		return fmt.Errorf("line %d: %w: want a text or a map with the one key %q or %q", node.Line, errBadCondition, globKey, regexpKey)
	}
	switch key := node.Content[0].Value; key {
	case globKey:
		c.kind = match.Glob
	case regexpKey:
		c.kind = match.Regexp
	default:
		return fmt.Errorf("line %d: %w: unknown key %q", node.Line, errBadCondition, key)
	}
	return node.Content[1].Decode(&c.pattern)
}

type watcherSettings struct {
	maxLiveSessions int
	// ticketMatcher is nil if the Jira watcher is off.
	ticketMatcher *match.Matcher
}

// parseWatchers returns nil if the section is absent or null.
func parseWatchers(lookupEnv func(string) (string, bool), section *watchersConfig) (*watcherSettings, error) {
	if section == nil {
		return nil, nil
	}
	if section.MaxLiveSessions == nil {
		return nil, fmt.Errorf("%w: %s", errMissingConfigKey, maxLiveSessionsKey)
	}
	if *section.MaxLiveSessions < 1 {
		return nil, fmt.Errorf("%s: %w: %d", maxLiveSessionsKey, errBadLimit, *section.MaxLiveSessions)
	}
	settings := &watcherSettings{maxLiveSessions: *section.MaxLiveSessions}
	if section.Jira == nil {
		return settings, nil
	}
	matcher, err := parseRules(lookupEnv, section.Jira.Rules)
	if err != nil {
		return nil, err
	}
	settings.ticketMatcher = matcher
	return settings, nil
}

func parseRules(lookupEnv func(string) (string, bool), entries []ruleConfig) (*match.Matcher, error) {
	rules := make([]match.Rule, 0, len(entries))
	for i, entry := range entries {
		if dir, ok := entry.Params[watch.DirectoryParam]; ok {
			expandedDir, err := parseRuleDirectory(lookupEnv, dir)
			if err != nil {
				return nil, fmt.Errorf("%s[%d]: %w", jiraRulesKey, i, err)
			}
			entry.Params[watch.DirectoryParam] = expandedDir
		}
		rule := match.Rule{Action: entry.Action, Params: entry.Params}
		for _, field := range slices.Sorted(maps.Keys(entry.When)) {
			condition := entry.When[field]
			if condition.pattern == nil {
				return nil, fmt.Errorf("%s[%d]: field %q: %w", jiraRulesKey, i, field, errNoValue)
			}
			rule.When = append(rule.When, match.Condition{Field: field, Pattern: *condition.pattern, Kind: condition.kind})
		}
		rules = append(rules, rule)
	}
	matcher, err := match.New(ticketSchema, rules)
	var bad *match.BadRuleError
	if errors.As(err, &bad) {
		return nil, fmt.Errorf("%s[%d]: %w", jiraRulesKey, bad.Index, bad.Err)
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", jiraRulesKey, err)
	}
	return matcher, nil
}

// parseRuleDirectory expands "~/". It does not check a directory that starts
// with a placeholder. Only the ticket gives the start of that path.
func parseRuleDirectory(lookupEnv func(string) (string, bool), dir string) (string, error) {
	expandedDir, err := expandHome(lookupEnv, dir)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(expandedDir) && !match.StartsWithPlaceholder(expandedDir) {
		return "", fmt.Errorf("%w: %q", errBadDirectory, dir)
	}
	return expandedDir, nil
}
