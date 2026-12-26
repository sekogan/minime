package cli

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/bridge"
	"github.com/sekogan/minime/internal/model"
)

// addArguments returns valid arguments of "mm session add" with these
// arguments behind them.
func addArguments(more ...string) []string {
	return append([]string{"--key", "PROJ-1234 fix", "--directory", "/srv/work", "--prompt", "Fix it."}, more...)
}

// promptArguments returns arguments of "mm session add" that are valid with
// one prompt behind them.
func promptArguments(prompt ...string) []string {
	return append([]string{"--directory", "/srv/work"}, prompt...)
}

func TestAddArgumentsDescribeTheRequest(t *testing.T) {
	t.Parallel()
	want := model.SessionRequest{Key: "PROJ-1234 fix", WorkDir: "/srv/work", InitialPrompt: "Fix it."}
	addition, err := parseSessionAddition(addArguments(), strings.NewReader(""))
	require.NoError(t, err)
	require.Equal(t, sessionAddition{request: want, isKeyGiven: true}, addition)

	want.TicketID = "group/project#5"
	addition, err = parseSessionAddition(addArguments("--ticket", " group/project#5 "), strings.NewReader(""))
	require.NoError(t, err)
	require.Equal(t, want, addition.request)
}

func TestAddTakesThePromptFromEachSource(t *testing.T) {
	t.Parallel()
	const prompt = "\nFix it.\n\n# It's \"quoted\"\t`more` $(id)\n  - a list"
	path := filepath.Join(t.TempDir(), "prompt")
	require.NoError(t, os.WriteFile(path, []byte(prompt+"\n\n"), 0o600))
	for _, test := range []struct {
		args  []string
		stdin string
	}{
		{promptArguments("--prompt", prompt), "unused"},
		{promptArguments("--prompt-file", path), "unused"},
		{promptArguments("--prompt-file", "-"), prompt},
		{promptArguments("--prompt-file", "-"), prompt + "\n"},
	} {
		addition, err := parseSessionAddition(test.args, strings.NewReader(test.stdin))
		require.NoError(t, err)
		require.Equal(t, prompt, addition.request.InitialPrompt, "%q", test.args)
	}
}

func TestAddNeedsAReadablePromptFile(t *testing.T) {
	t.Parallel()
	_, err := parseSessionAddition(promptArguments("--prompt-file", filepath.Join(t.TempDir(), "none")), strings.NewReader(""))
	require.ErrorIs(t, err, fs.ErrNotExist)
	require.ErrorContains(t, err, "--prompt-file")
}

func TestAddChecksTheContentOfThePromptFile(t *testing.T) {
	t.Parallel()
	longest := strings.Repeat("a", model.MaxInitialPromptBytes)
	addition, err := parseSessionAddition(promptArguments("--prompt-file", "-"), strings.NewReader(longest+"\n"))
	require.NoError(t, err)
	require.Equal(t, longest, addition.request.InitialPrompt)
	for content, want := range map[string]error{
		"":            model.ErrMissingInput,
		"\n\n":        model.ErrMissingInput,
		"\x1b[31m":    model.ErrInvalidRequest,
		"a\xff":       model.ErrInvalidRequest,
		longest + "a": model.ErrInvalidRequest,
		longest + strings.Repeat("\n", maxPromptFileBytes) + "a": model.ErrInvalidRequest,
	} {
		_, err := parseSessionAddition(promptArguments("--prompt-file", "-"), strings.NewReader(content))
		require.ErrorIs(t, err, want)
	}
}

func TestAddStopsAtAnEndlessPromptFile(t *testing.T) {
	t.Parallel()
	endless := &endlessReader{}
	_, err := parseSessionAddition(promptArguments("--prompt-file", "-"), endless)
	require.ErrorIs(t, err, model.ErrInvalidRequest)
	require.LessOrEqual(t, endless.count, maxPromptFileBytes+1)
}

// endlessReader returns the letter "a" for ever and counts the bytes.
type endlessReader struct {
	count int
}

func (r *endlessReader) Read(buffer []byte) (int, error) {
	for i := range buffer {
		buffer[i] = 'a'
	}
	r.count += len(buffer)
	return len(buffer), nil
}

func TestAddWithoutAKeyGetsARandomOne(t *testing.T) {
	t.Parallel()
	args := promptArguments("--prompt", "Fix it.")
	first, err := parseSessionAddition(args, strings.NewReader(""))
	require.NoError(t, err)
	second, err := parseSessionAddition(args, strings.NewReader(""))
	require.NoError(t, err)
	require.False(t, first.isKeyGiven)
	require.NotEqual(t, first.request.Key, second.request.Key)
}

func TestAddNamesEveryMissingFlagAtOnce(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{nil, {"--directory="}} {
		_, err := parseSessionAddition(args, strings.NewReader(""))
		require.ErrorIs(t, err, model.ErrMissingInput)
		for _, name := range []string{directoryFlag, promptFlag, promptFileFlag} {
			require.ErrorContains(t, err, "--"+name, "%q", args)
		}
		for _, name := range []string{keyFlag, ticketFlag} {
			require.NotContains(t, err.Error(), "--"+name, "%q", args)
		}
	}
}

func TestAddRejectsBadInput(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		args []string
		want error
	}{
		{addArguments("--status", "open"), errBadFlag},
		{addArguments("--help"), errBadFlag},
		{addArguments("--prompt"), errBadFlag},
		{addArguments("left"), errUnexpectedArguments},
		{addArguments("--", "left"), errUnexpectedArguments},
		{addArguments("--ticket", ""), model.ErrMissingInput},
		{addArguments("--ticket", "PROJ-1\nPROJ-2"), model.ErrInvalidTicketID},
		{addArguments("--directory", "work"), model.ErrInvalidRequest},
		{addArguments("--directory", "~/work"), model.ErrInvalidRequest},
		{addArguments("--key", ""), model.ErrMissingInput},
		{addArguments("--key", " "), model.ErrMissingInput},
		{addArguments("--key", "a\nb"), model.ErrInvalidRequest},
		{addArguments("--prompt", "Fix it."), errBadFlag},
		{addArguments("--prompt-file", "-"), errBadFlag},
		{promptArguments("--prompt-file", "-", "--prompt-file", "-"), errBadFlag},
		{promptArguments("--prompt-file", ""), errBadFlag},
		{promptArguments("--prompt", " "), model.ErrMissingInput},
		{promptArguments("--prompt", "\x1b[31m"), model.ErrInvalidRequest},
		{promptArguments("--prompt", strings.Repeat("a", model.MaxInitialPromptBytes+1)), model.ErrInvalidRequest},
	} {
		_, err := parseSessionAddition(test.args, strings.NewReader(""))
		require.ErrorIs(t, err, test.want, "%q", test.args)
	}
}

func TestAddRecordsOneRequestOfTheSession(t *testing.T) {
	t.Parallel()
	root := bridge.NewRoot(t.TempDir())
	dir, err := root.CreateBridge(linkInstance)
	require.NoError(t, err)
	var requests []model.SessionEvent
	const withKey = "Requested a pending session with the key \"PROJ-1234 fix\".\n"
	for _, test := range []struct {
		args []string
		want string
	}{
		{addArguments(), withKey},
		{addArguments("--ticket", linkKey), withKey},
		{promptArguments("--prompt", "Fix it."), "Requested a pending session.\n"},
	} {
		addition, err := parseSessionAddition(test.args, strings.NewReader(""))
		require.NoError(t, err)
		var stdout bytes.Buffer
		require.NoError(t, addSession(&stdout, linkSessionID, dir, addition, syncNow))
		requests = append(requests, model.SessionRequestedEvent{EventHeader: model.EventHeader{Time: syncNow, SessionID: linkSessionID}, Request: addition.request})
		require.Equal(t, test.want, stdout.String())
	}
	events, badLines, _, err := root.Events(linkInstance, 0)
	require.NoError(t, err)
	require.Empty(t, badLines)
	require.Equal(t, requests, events)
}

func TestRejectedAddWritesNoLine(t *testing.T) {
	t.Parallel()
	root := bridge.NewRoot(t.TempDir())
	dir, err := root.CreateBridge(linkInstance)
	require.NoError(t, err)
	var stdout bytes.Buffer
	require.Error(t, addSession(&stdout, linkSessionID, dir, sessionAddition{request: model.SessionRequest{Key: "a"}}, syncNow))
	require.Empty(t, stdout.String())
	events, badLines, _, err := root.Events(linkInstance, 0)
	require.NoError(t, err)
	require.Empty(t, badLines)
	require.Empty(t, events)

	err = Run(context.Background(), append([]string{"session", "add"}, addArguments("--directory", "work")...), &stdout)
	require.ErrorIs(t, err, model.ErrInvalidRequest)
	require.Empty(t, stdout.String())
}
