package cli

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/tmux"
)

func TestInstanceRunNeedsAMessageAndACommand(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"instance", "run"},
		{"instance", "run", "sh"},
		{"instance", "run", "--env", "A=b", "sh"},
	} {
		err := Run(context.Background(), args, &bytes.Buffer{})
		require.ErrorIs(t, err, errWrongArgumentCount, "%q", args)
		require.ErrorContains(t, err, "instance run")
	}
}

func TestInstanceRunRejectsABadVariable(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"", "A", "=b"} {
		err := Run(context.Background(), []string{"instance", "run", "--env", text, "message", "true"}, &bytes.Buffer{})
		require.ErrorIs(t, err, errBadFlag, "%q", text)
	}
}

func TestInstanceRunSetsTheVariablesForTheCommand(t *testing.T) {
	t.Parallel()
	command := exec.CommandContext(t.Context(), buildProgram(t), "instance", "run", "--env", "A=x=\"y\"\n$z", "--env", "B=", "message",
		"sh", "-c", `printf '%s|%s|%s' "$A" "${B-unset}" "$1"`, "sh", "--env")
	command.Env = append(os.Environ(), "A=old")
	output, err := command.CombinedOutput()
	require.NoError(t, err, "%s", output)
	line := `A=$'x="y"\n$z' B='' sh -c 'printf '\''%s|%s|%s'\'' "$A" "${B-unset}" "$1"' sh --env`
	require.Equal(t, "\nmessage\n"+line+"\nx=\"y\"\n$z||--env", string(output))
}

func TestInstanceRunPrintsTheCommandOfAMissingProgram(t *testing.T) {
	t.Parallel()
	output, err := exec.CommandContext(t.Context(), buildProgram(t), "instance", "run", "--env", "A=b", "message", "no-such-program", "a b").CombinedOutput()
	require.Error(t, err)
	require.True(t, strings.HasPrefix(string(output), "\nmessage\nA=b no-such-program 'a b'\nmm: "), "%s", output)
}

func TestShellCommandQuotesOnlyWhatNeedsIt(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]string{
		"--name=a/b:c,1.2@x%+_": "--name=a/b:c,1.2@x%+_",
		"":                      "''",
		"a b":                   "'a b'",
		"~":                     "'~'",
		"é":                     "'é'",
		"it's":                  `'it'\''s'`,
		"a\nb's \\":             `$'a\nb\'s \\'`,
		"\x1b[31m":              `$'\x1b[31m'`,
		"\u009b1\xff\u202e":     `$'\xc2\x9b1\xff\xe2\x80\xae'`,
	} {
		require.Equal(t, want, quoteForShell(text), "%q", text)
	}
	require.Equal(t, "'A=b' C=d", shellCommand(nil, []string{"A=b", "C=d"}))
}

// Bash runs the printed lines, because a POSIX shell can lack $'...'.
func TestPrintedCommandGivesTheSameArgumentsInAShell(t *testing.T) {
	t.Parallel()
	texts := []string{
		"", "plain", "it's a \"quoted\" text", "'", `"`, `\`, `\'`, `\n`, "\n", "first\nsecond\n\n", "\r\t\a\b",
		"$(touch pwned) `touch pwned` $HOME ${HOME}", "; touch pwned | cat > pwned & # * ? [a] {a,b} ~ !!",
		"-x", "--", "A=b", "=a", "é ✳ 日本", "\x1b]0;title\x07\x1b[2J", "\x1bab12", "\u0085\u009b31m", "\xff\xfe'\x9b", "\u202e\u2028\u00a0\ufffd", "\x7f", "$'a'\n",
	}
	for character := 1; character < 256; character++ {
		texts = append(texts, string([]byte{byte(character)}), string([]byte{byte(character), 'a', '1'}))
	}
	for _, text := range texts {
		line := shellCommand([][2]string{{"A", text}}, []string{"sh", "-c", `printf '%s\0' "$A" "$@"`, "sh", text, "end"})
		require.True(t, utf8.ValidString(line), "%q", text)
		require.False(t, strings.ContainsFunc(line, func(r rune) bool { return !strconv.IsPrint(r) }), "%q", line)
		output, err := exec.CommandContext(t.Context(), "bash", "-c", line).CombinedOutput()
		require.NoError(t, err, "%q: %s", line, output)
		require.Equal(t, text+"\x00"+text+"\x00end\x00", string(output), "%q", line)
	}
}

func TestInstanceRunFailsOnAMissingProgram(t *testing.T) {
	t.Parallel()
	err := Run(context.Background(), []string{"instance", "run", "message", "/nonexistent/program"}, &bytes.Buffer{})
	require.Error(t, err)
}

func TestMessageAndErrorOfAFailedInstanceCommandStayVisible(t *testing.T) {
	t.Parallel()
	server, socketPath, _ := startTmuxServer(t)
	programPath := buildProgram(t)
	ctx, cancel := context.WithTimeout(context.Background(), tmuxTimeout)
	defer cancel()
	instanceID := model.InstanceID("k3f9")
	err := server.OpenWindow(ctx, tmux.Window{
		InstanceID: instanceID,
		TicketID:   model.NoTicket,
		WorkDir:    t.TempDir(),
		Command: []string{programPath, "instance", "run", "mm: the window message",
			"sh", "-c", "echo 'the failed command printed this'; exit 3"},
	})
	require.NoError(t, err)

	var pane tmux.Pane
	require.Eventually(t, func() bool {
		var found bool
		pane, found, err = server.FindPane(ctx, instanceID)
		return err == nil && found && pane.IsDead
	}, tmuxTimeout, recordWaitPeriod)
	require.Equal(t, "3", strings.TrimSpace(runTmux(t, socketPath, "display-message", "-p", "-t", pane.ID, "#{pane_dead_status}")))
	visible := runTmux(t, socketPath, "capture-pane", "-p", "-t", pane.ID)
	require.Contains(t, visible, "mm: the window message")
	require.Contains(t, visible, "sh -c 'echo '")
	require.Contains(t, visible, "the failed command printed this")
}
