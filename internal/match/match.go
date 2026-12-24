// Package match picks an action for a set of named text values. The
// action comes from an ordered list of rules. The first matching rule
// wins.
package match

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

var (
	errNoRules          = errors.New("there is no rule")
	errUnknownAction    = errors.New("unknown action")
	errUnknownParam     = errors.New("unknown parameter")
	errMissingParam     = errors.New("missing parameter")
	errUnknownField     = errors.New("unknown field")
	errBadKind          = errors.New("unknown kind of condition")
	errBadPattern       = errors.New("bad pattern")
	errUnreachableRules = errors.New("only the last rule may have no condition")
	errBadPlaceholder   = errors.New("unknown placeholder")
	errAbsentField      = errors.New("the placeholder names a field without a value")
)

var placeholderPattern = regexp.MustCompile(`\{[^{}]*\}`)

// Subject holds the field values that the rules test. A missing key
// is an absent field.
type Subject map[string]string

// Schema declares the fields and the actions that rules may name.
type Schema struct {
	Fields  []string
	Actions []Action
}

type Action struct {
	Name   string
	Params []ActionParam
}

type ActionParam struct {
	Name string
	// Required means that a rule must give the parameter a text that is
	// not empty.
	Required bool
}

// Rule matches a subject if all its conditions match.
type Rule struct {
	When   []Condition
	Action string
	// Params holds the texts of the action parameters. A placeholder
	// "{name}" in a text stands for a field of the subject or for a named
	// group of a regexp of this rule. The group wins if both have the name.
	// A group that took no part in the match does not count.
	Params map[string]string
}

type ConditionKind int

const (
	Equals ConditionKind = iota
	// Glob matches the whole value. "*" stands for any text and "?" for
	// one character. Every other character stands for itself.
	Glob
	// Regexp matches the whole value with a Go regexp.
	Regexp
)

// Condition tests one field of a subject. An absent field matches no
// condition.
type Condition struct {
	Field, Pattern string
	Kind           ConditionKind
}

type BadRuleError struct {
	Index int
	Err   error
}

func (e *BadRuleError) Error() string {
	return fmt.Sprintf("rule %d: %v", e.Index, e.Err)
}

func (e *BadRuleError) Unwrap() error {
	return e.Err
}

type Matcher struct {
	fields []string
	rules  []compiledRule
}

type compiledRule struct {
	conditions []compiledCondition
	action     string
	params     map[string]string
}

type compiledCondition struct {
	field   string
	pattern *regexp.Regexp
}

type Result struct {
	RuleIndex int
	Action    string

	params  map[string]string
	subject Subject
	groups  map[string]string
	fields  []string
}

// New checks the rules against the schema. A bad rule is a *BadRuleError
// with its index. Only the last rule may have no condition. New does not
// check the placeholders.
func New(schema Schema, rules []Rule) (*Matcher, error) {
	if len(rules) == 0 {
		return nil, errNoRules
	}
	matcher := &Matcher{fields: schema.Fields}
	for i, rule := range rules {
		compiled, err := compileRule(schema, rule, i == len(rules)-1)
		if err != nil {
			return nil, &BadRuleError{Index: i, Err: err}
		}
		matcher.rules = append(matcher.rules, compiled)
	}
	return matcher, nil
}

func compileRule(schema Schema, rule Rule, isLast bool) (compiledRule, error) {
	if !isLast && len(rule.When) == 0 {
		return compiledRule{}, errUnreachableRules
	}
	err := checkAction(schema.Actions, rule)
	if err != nil {
		return compiledRule{}, err
	}
	compiled := compiledRule{action: rule.Action, params: rule.Params}
	for _, condition := range rule.When {
		if !slices.Contains(schema.Fields, condition.Field) {
			return compiledRule{}, fmt.Errorf("%w %q", errUnknownField, condition.Field)
		}
		pattern, err := compilePattern(condition)
		if err != nil {
			return compiledRule{}, fmt.Errorf("field %q: %w", condition.Field, err)
		}
		compiled.conditions = append(compiled.conditions, compiledCondition{field: condition.Field, pattern: pattern})
	}
	return compiled, nil
}

func checkAction(actions []Action, rule Rule) error {
	i := slices.IndexFunc(actions, func(action Action) bool { return action.Name == rule.Action })
	if i < 0 {
		return fmt.Errorf("%w %q", errUnknownAction, rule.Action)
	}
	declared := actions[i].Params
	for name := range rule.Params {
		if !slices.ContainsFunc(declared, func(param ActionParam) bool { return param.Name == name }) {
			return fmt.Errorf("%w %q of the action %q", errUnknownParam, name, rule.Action)
		}
	}
	for _, param := range declared {
		if param.Required && rule.Params[param.Name] == "" {
			return fmt.Errorf("%w %q of the action %q", errMissingParam, param.Name, rule.Action)
		}
	}
	return nil
}

func compilePattern(condition Condition) (*regexp.Regexp, error) {
	expression := condition.Pattern
	switch condition.Kind {
	case Equals:
		expression = regexp.QuoteMeta(expression)
	case Glob:
		expression = strings.NewReplacer(`\*`, `(?s:.*)`, `\?`, `(?s:.)`).Replace(regexp.QuoteMeta(expression))
	case Regexp:
	default:
		return nil, fmt.Errorf("%w: %d", errBadKind, condition.Kind)
	}
	_, err := regexp.Compile(expression)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errBadPattern, err)
	}
	pattern, err := regexp.Compile("^(?:" + expression + ")$")
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errBadPattern, err)
	}
	return pattern, nil
}

// Match returns the result of the first rule that matches. ok is false if
// no rule matches.
func (m *Matcher) Match(subject Subject) (result Result, ok bool) {
	for i, rule := range m.rules {
		groups, ok := rule.match(subject)
		if ok {
			return m.newResult(i, subject, groups), true
		}
	}
	return Result{}, false
}

func (m *Matcher) newResult(index int, subject Subject, groups map[string]string) Result {
	rule := m.rules[index]
	return Result{
		RuleIndex: index,
		Action:    rule.action,
		params:    rule.params,
		subject:   subject,
		groups:    groups,
		fields:    m.fields,
	}
}

func (r compiledRule) match(subject Subject) (map[string]string, bool) {
	groups := map[string]string{}
	for _, condition := range r.conditions {
		value, ok := subject[condition.field]
		if !ok {
			return nil, false
		}
		indexes := condition.pattern.FindStringSubmatchIndex(value)
		if indexes == nil {
			return nil, false
		}
		for i, name := range condition.pattern.SubexpNames() {
			start, end := indexes[2*i], indexes[2*i+1]
			if name != "" && start >= 0 {
				groups[name] = value[start:end]
			}
		}
	}
	return groups, true
}

// StartsWithPlaceholder reports whether the text of a parameter starts with
// a placeholder.
func StartsWithPlaceholder(text string) bool {
	location := placeholderPattern.FindStringIndex(text)
	return location != nil && location[0] == 0
}

// Expand returns the parameters of the action with each placeholder
// replaced. It inserts a value as it is. A placeholder without a value is
// an error. Rule.Params describes the placeholders.
func (r Result) Expand() (map[string]string, error) {
	expanded := make(map[string]string, len(r.params))
	for name, text := range r.params {
		value, err := r.expandText(text)
		if err != nil {
			return nil, fmt.Errorf("parameter %q: %w", name, err)
		}
		expanded[name] = value
	}
	return expanded, nil
}

func (r Result) expandText(text string) (string, error) {
	var errs []error
	expanded := placeholderPattern.ReplaceAllStringFunc(text, func(placeholder string) string {
		value, err := r.placeholderValue(placeholder[1 : len(placeholder)-1])
		if err != nil {
			errs = append(errs, err)
		}
		return value
	})
	return expanded, errors.Join(errs...)
}

func (r Result) placeholderValue(name string) (string, error) {
	if value, ok := r.groups[name]; ok {
		return value, nil
	}
	if value, ok := r.subject[name]; ok {
		return value, nil
	}
	if slices.Contains(r.fields, name) {
		return "", fmt.Errorf("%w: %q", errAbsentField, name)
	}
	return "", fmt.Errorf("%w: %q", errBadPlaceholder, name)
}
