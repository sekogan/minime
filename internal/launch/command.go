package launch

import (
	"errors"
	"fmt"
	"strings"
	"text/template"
)

// The variables that Claude Code needs in its environment. BridgeDirVariable
// holds the absolute path of the bridge directory of the instance. The other
// one turns off the background agents.
const (
	BridgeDirVariable        = "MINIME_BRIDGE_DIR"
	disableAgentViewVariable = "CLAUDE_CODE_DISABLE_AGENT_VIEW"
)

// The marks of a value in the rendered text. valueStart stands before each value
// and valueEnd after it. Both begin with valueMark, which no argument of a
// program can hold. A template function can cut a value and its valueEnd. The
// value then ends at the next valueMark.
const (
	valueMark  = "\x00"
	valueStart = valueMark + "<"
	valueEnd   = valueMark + ">"
)

var (
	errBadValue     = errors.New("a template value contains a NUL character")
	errEmptyCommand = errors.New("the command is empty")
)

// StartCommand is the template of the command that starts Claude Code.
//
// The text is a text/template with the fields of commandValues. The rendered
// text is split into arguments. Spaces, quotes and backslashes work as in a
// shell. Everything else is plain text. Each value stands unchanged in one
// argument.
type StartCommand struct {
	template *template.Template
}

// commandValues are the values of the template. The names of the fields are a
// part of the config format.
type commandValues struct {
	// Mounts are the paths that a container needs at the same place.
	Mounts []mount
	// Env are the variables that Claude Code needs.
	Env []variable
	// WorkDir is the directory of the session.
	WorkDir value
	// Home is the home directory of the user on the host.
	Home value
	// AgentArgs are all arguments of Claude Code.
	AgentArgs valueList
}

type mount struct {
	Path       value
	IsReadOnly bool
}

type variable struct {
	Name  value
	Value value
}

// value is text that stands unchanged in one argument, whatever it holds.
type value string

func (v value) String() string {
	return valueStart + string(v) + valueEnd
}

// valueList prints its values as separate arguments.
type valueList []value

func (l valueList) String() string {
	texts := make([]string, 0, len(l))
	for _, item := range l {
		texts = append(texts, item.String())
	}
	return strings.Join(texts, " ")
}

// ParseStartCommand checks only the syntax of the template.
func ParseStartCommand(text string) (StartCommand, error) {
	parsed, err := template.New("command").Parse(text)
	return StartCommand{template: parsed}, err
}

func (c StartCommand) render(values commandValues) ([]string, error) {
	err := values.validate()
	if err != nil {
		return nil, err
	}
	var text strings.Builder
	err = c.template.Execute(&text, values)
	if err != nil {
		return nil, err
	}
	args := splitArguments(text.String())
	if len(args) == 0 {
		return nil, errEmptyCommand
	}
	return args, nil
}

// validate rejects a value with the mark. An agent writes some of the values.
// Such a value could add arguments to the command.
func (v commandValues) validate() error {
	all := append(valueList{v.WorkDir, v.Home}, v.AgentArgs...)
	for _, item := range v.Mounts {
		all = append(all, item.Path)
	}
	for _, item := range v.Env {
		all = append(all, item.Name, item.Value)
	}
	for _, item := range all {
		if strings.Contains(string(item), valueMark) {
			return fmt.Errorf("%w: %q", errBadValue, string(item))
		}
	}
	return nil
}

func newCommandValues(config Config, bridgeDir string, window Window, start claudeStart) commandValues {
	return commandValues{
		Mounts: []mount{
			{Path: value(bridgeDir)},
			{Path: value(config.PluginDir), IsReadOnly: true},
			{Path: value(config.BinaryPath), IsReadOnly: true},
		},
		Env: []variable{
			{Name: BridgeDirVariable, Value: value(bridgeDir)},
			{Name: disableAgentViewVariable, Value: "1"},
		},
		WorkDir:   value(window.WorkDir),
		Home:      value(config.HomeDir),
		AgentArgs: agentArguments(config.PluginDir, window, start),
	}
}

// environment returns the variables in the form of os.Environ.
func (v commandValues) environment() []string {
	texts := make([]string, 0, len(v.Env))
	for _, item := range v.Env {
		texts = append(texts, string(item.Name)+"="+string(item.Value))
	}
	return texts
}

func agentArguments(pluginDir string, window Window, start claudeStart) valueList {
	sessionFlag := SessionIDFlag
	if window.IsResume {
		sessionFlag = ResumeFlag
	}
	args := valueList{PluginDirFlag, value(pluginDir), value(sessionFlag), value(window.SessionID)}
	if start.name != "" {
		args = append(args, value(NameFlag+"="+start.name))
	}
	if start.prompt != "" {
		args = append(args, ArgumentSeparator, value(start.prompt))
	}
	return args
}

// splitArguments splits only the text outside the value marks.
func splitArguments(text string) []string {
	var s splitter
	for _, part := range strings.Split(valueEnd+text, valueMark) {
		item, isValue := strings.CutPrefix(part, "<")
		if isValue {
			s.addValue(item)
			continue
		}
		for _, character := range []byte(strings.TrimPrefix(part, ">")) {
			s.add(character)
		}
	}
	if s.isEscaped {
		s.addEscaped('\\')
	}
	s.endArgument()
	return s.args
}

// splitter collects the arguments from the text of the user.
type splitter struct {
	args         []string
	argument     strings.Builder
	isInArgument bool
	isEscaped    bool
	// quote is the open quote or 0.
	quote byte
}

func (s *splitter) add(character byte) {
	switch {
	case s.isEscaped:
		s.addEscaped(character)
	case character == '\\' && s.quote != '\'':
		s.isEscaped = true
	case s.quote != 0 && character == s.quote:
		s.quote = 0
	case s.quote != 0:
		s.argument.WriteByte(character)
	case character == '\'' || character == '"':
		s.quote = character
		s.isInArgument = true
	case character == ' ' || character == '\t' || character == '\r' || character == '\n':
		s.endArgument()
	default:
		s.argument.WriteByte(character)
		s.isInArgument = true
	}
}

// addValue keeps a backslash before the value only in double quotes, as a shell
// does before a plain character.
func (s *splitter) addValue(text string) {
	if s.isEscaped && s.quote == '"' {
		s.argument.WriteByte('\\')
	}
	s.isEscaped = false
	s.argument.WriteString(text)
	s.isInArgument = true
}

func (s *splitter) addEscaped(character byte) {
	s.isEscaped = false
	if character == '\n' {
		return
	}
	if s.quote == '"' && !strings.ContainsRune("$`\"\\", rune(character)) {
		s.argument.WriteByte('\\')
	}
	s.argument.WriteByte(character)
	s.isInArgument = true
}

func (s *splitter) endArgument() {
	if !s.isInArgument {
		return
	}
	s.args = append(s.args, s.argument.String())
	s.argument.Reset()
	s.isInArgument = false
}
