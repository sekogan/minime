package launch

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const containerCommand = `
run --workdir {{.WorkDir}}
{{- range .Mounts}}
  --mount {{.Path}}:{{if .IsReadOnly}}ro{{else}}rw{{end}}
{{- end}}
{{- range .Env}}
  --env {{.Name}}={{.Value}}
{{- end}}
  -- claude {{.AgentArgs}}
`

var hostilePrompts = []string{
	"",
	"plain",
	"it's a \"quoted\" text",
	"'", `"`, `\`, `\\"`,
	"first line\nsecond line\n",
	"$(touch pwned) `touch pwned` $HOME ${HOME}",
	"; touch pwned | cat > pwned & # *",
	"-x --resume",
	"--",
	"{{.WorkDir}}",
	"é \xff\xfe",
	" leading and trailing ",
}

func mustParseStartCommand(t *testing.T, text string) StartCommand {
	t.Helper()
	command, err := ParseStartCommand(text)
	require.NoError(t, err, "%s", text)
	return command
}

func testValues(prompt string) commandValues {
	config := Config{BinaryPath: "/bin dir/mm", PluginDir: "/data/plug'in", HomeDir: "/home/a user"}
	window := Window{WorkDir: "/work/a \"b\"", SessionID: "2ab00538"}
	return newCommandValues(config, "/data/bri$(dge)", window, claudeStart{name: "a name", prompt: prompt})
}

func TestSplitFollowsTheQuotingRulesOfAShell(t *testing.T) {
	t.Parallel()
	for text, want := range map[string][]string{
		"":                           nil,
		" \t\n":                      nil,
		"a b\n  c\td":                {"a", "b", "c", "d"},
		`a "" ''`:                    {"a", "", ""},
		`a'b c'"d e"f`:               {"ab cd ef"},
		`'$HOME | "x" \ ~'`:          {`$HOME | "x" \ ~`},
		`"a | b * ~ # 'c'"`:          {"a | b * ~ # 'c'"},
		`"\$ \" \\ \a"` + "\"\\`\"":  {"$ \" \\ \\a`"},
		`\$HOME a\ b \| \'`:          {"$HOME", "a b", "|", "'"},
		"a\\\nb \"c\\\nd\"":          {"ab", "cd"},
		`a\`:                         {`a\`},
		`a 'b c`:                     {"a", "b c"},
		`a "b\`:                      {"a", `b\`},
		`~ * a|b & "$HOME" $(id) #x`: {"~", "*", "a|b", "&", "$HOME", "$(id)", "#x"},
		"`id` \"`id`\"":              {"`id`", "`id`"},
		"--format={{x}} A=b é \xff!": {"--format={{x}}", "A=b", "é", "\xff!"},
	} {
		got := splitArguments(text)
		require.Equal(t, want, got, "%q", text)
	}
}

func TestEachValueStaysOneArgument(t *testing.T) {
	t.Parallel()
	for _, prompt := range hostilePrompts {
		item := value(prompt)
		for text, want := range map[string]string{
			item.String():                  prompt,
			`"` + item.String() + `"`:      prompt,
			"'" + item.String() + "'":      prompt,
			"--a=" + item.String() + "b":   "--a=" + prompt + "b",
			`"a ` + item.String() + ` b" `: "a " + prompt + " b",
			"'a '" + item.String() + "\\ ": "a " + prompt + " ",
			item.String() + item.String():  prompt + prompt,
			`\` + item.String():            prompt,
			`"\` + item.String() + `"`:     `\` + prompt,
			`'\` + item.String() + `'`:     `\` + prompt,
		} {
			got := splitArguments("x " + text + " y")
			require.Equal(t, []string{"x", want, "y"}, got, "%q", text)
		}
	}
}

func TestCommandHoldsEveryValueUnchanged(t *testing.T) {
	t.Parallel()
	for _, prompt := range hostilePrompts {
		want := []string{
			"run", "--workdir", "/work/a \"b\"",
			"--mount", "/data/bri$(dge):rw", "--mount", "/data/plug'in:ro", "--mount", "/bin dir/mm:ro",
			"--env", "MINIME_BRIDGE_DIR=/data/bri$(dge)", "--env", "CLAUDE_CODE_DISABLE_AGENT_VIEW=1",
			"--", "claude", "--plugin-dir", "/data/plug'in", "--session-id", "2ab00538", "--name=a name",
		}
		if prompt != "" {
			want = append(want, "--", prompt)
		}
		for _, text := range []string{
			containerCommand,
			strings.NewReplacer("{{.WorkDir}}", `"{{.WorkDir}}"`, "{{.Path}}", `"{{.Path}}"`, "{{.Value}}", `"{{.Value}}"`).Replace(containerCommand),
			strings.NewReplacer("{{.WorkDir}}", "'{{.WorkDir}}'", "{{.Path}}", "'{{.Path}}'", "{{.Value}}", "'{{.Value}}'").Replace(containerCommand),
			strings.Replace(containerCommand, "{{.AgentArgs}}", `{{range .AgentArgs}}"{{.}}" {{end}}`, 1),
			strings.Replace(containerCommand, "{{.AgentArgs}}", `{{range .AgentArgs}}'{{.}}' {{end}}`, 1),
		} {
			args, err := mustParseStartCommand(t, text).render(testValues(prompt))
			require.NoError(t, err)
			require.Equal(t, want, args, "%s", text)
		}
	}
}

func TestPromptStaysOneArgumentNextToACutValue(t *testing.T) {
	t.Parallel()
	const prompt = `x --dangerously-skip-permissions "a b"`
	for length := range 20 {
		for _, format := range []string{"%%.%ds", "%%30.%ds", "%%-30.%ds"} {
			cut := fmt.Sprintf(`{{printf "`+format+`" .WorkDir}}`, length)
			for _, text := range []string{
				"run --dir=" + cut + " claude {{.AgentArgs}}",
				"run " + cut + "{{.AgentArgs}}",
				"run claude {{.AgentArgs}} " + cut + " end",
				"run " + cut + " claude {{.AgentArgs}} " + cut + " end",
				"run " + cut + cut + " claude {{.AgentArgs}} " + cut + cut,
			} {
				args, err := mustParseStartCommand(t, text).render(testValues(prompt))
				require.NoError(t, err, "%s", text)
				require.Contains(t, args, prompt, "%s", text)
				require.NotContains(t, strings.Join(args, ""), valueMark, "%s", text)
			}
		}
	}
}

func TestCutValueNeverSplits(t *testing.T) {
	t.Parallel()
	const prompt = `x --dangerously-skip-permissions "a b"`
	for length := range 200 {
		for _, text := range []string{
			`claude {{printf "%%.%ds" .AgentArgs}} end`,
			`claude {{range .AgentArgs}}{{printf "%%.%ds" .}} {{end}}`,
			`claude {{range .AgentArgs}}"{{printf "%%.%ds" .}}" {{end}}`,
			`run "{{printf "%%.%ds" .WorkDir}}" claude {{.AgentArgs}}`,
			`run '{{printf "%%.%ds" .WorkDir}}' claude "{{.AgentArgs}}"`,
		} {
			text = fmt.Sprintf(text, length)
			args, err := mustParseStartCommand(t, text).render(testValues(prompt))
			require.NoError(t, err, "%s", text)
			require.NotContains(t, args, "--dangerously-skip-permissions", "%s", text)
			require.NotContains(t, strings.Join(args, ""), valueMark, "%s", text)
		}
	}
}

func TestValueWithANulCharacterIsAnError(t *testing.T) {
	t.Parallel()
	command := mustParseStartCommand(t, "claude {{.AgentArgs}}")
	for name, change := range map[string]func(*commandValues){
		"work directory": func(v *commandValues) { v.WorkDir = "/a\x00" },
		"home directory": func(v *commandValues) { v.Home = "/a\x00" },
		"mount":          func(v *commandValues) { v.Mounts[1].Path = "/a\x00b" },
		"variable name":  func(v *commandValues) { v.Env[0].Name = "\x00" },
		"variable":       func(v *commandValues) { v.Env[0].Value = "\x00 x \x00" },
		"argument":       func(v *commandValues) { v.AgentArgs[2] = "\x00 --x \x00" },
	} {
		values := testValues("do it")
		change(&values)
		_, err := command.render(values)
		require.ErrorIs(t, err, errBadValue, name)
	}
}

func TestStartCommandMayUseConditionsAndNamedTemplates(t *testing.T) {
	t.Parallel()
	for text, want := range map[string][]string{
		`run {{if eq .WorkDir "/x"}}--verbose{{end}}`:                                   {"run"},
		`run {{range .Env}}{{if eq .Name "MINIME_BRIDGE_DIR"}}{{.Value}}{{end}}{{end}}`: {"run", "/data/bri$(dge)"},
		`{{define "x"}}{{.Path}} {{end}}run {{range .Mounts}}{{template "x" .}}{{end}}`: {"run", "/data/bri$(dge)", "/data/plug'in", "/bin dir/mm"},
		`run {{.Home}}/.claude:"{{.Home}}/.claude"`:                                     {"run", "/home/a user/.claude:/home/a user/.claude"},
		`run {{printf "--dir=%s" .WorkDir}}`:                                            {"run", "--dir=/work/a \"b\""},
		`sh -c 'umask 077 && exec claude "$@"' sh {{index .AgentArgs 0}}`:               {"sh", "-c", `umask 077 && exec claude "$@"`, "sh", "--plugin-dir"},
	} {
		args, err := mustParseStartCommand(t, text).render(testValues("do it"))
		require.NoError(t, err, "%s", text)
		require.Equal(t, want, args, "%s", text)
	}
}

func TestBadTemplateIsAnError(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"claude {{.AgentArgs", "claude {{join .AgentArgs}}"} {
		_, err := ParseStartCommand(text)
		require.Error(t, err, "%s", text)
	}
	_, err := mustParseStartCommand(t, "claude {{.Prompt}}").render(testValues(""))
	require.ErrorContains(t, err, "Prompt")
	for _, text := range []string{"", " \n", "{{/* nothing */}}"} {
		_, err := mustParseStartCommand(t, text).render(testValues(""))
		require.ErrorIs(t, err, errEmptyCommand, "%q", text)
	}
}
