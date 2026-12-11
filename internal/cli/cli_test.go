package cli

import (
	"bytes"
	"context"
	"regexp"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCommandNamesFollowTheTopicWordRule(t *testing.T) {
	t.Parallel()
	topicPattern := regexp.MustCompile(`^[a-z]+$`)
	wordPattern := regexp.MustCompile(`^[a-z]+(-[a-z]+)?$`)
	seen := map[commandKey]bool{}
	for _, entry := range commandTable {
		require.Regexp(t, topicPattern, entry.topic)
		require.Regexp(t, wordPattern, entry.word)
		require.NotEmpty(t, entry.summary, entry.name())
		require.NotNil(t, entry.run, entry.name())
		key := commandKey{topic: entry.topic, word: entry.word}
		require.False(t, seen[key], "%s appears twice", entry.name())
		seen[key] = true
	}
}

func TestNoArgumentsRunsTheDefaultCommand(t *testing.T) {
	t.Parallel()
	found, args, err := findCommand(nil)
	require.NoError(t, err)
	require.Equal(t, commandKey{topic: "picker", word: "open"}, commandKey{topic: found.topic, word: found.word})
	require.False(t, found.isPlumbing)
	require.Empty(t, args)
}

func TestCommandGetsTheArgumentsAfterItsName(t *testing.T) {
	t.Parallel()
	found, args, err := findCommand([]string{"picker", "rows", "PROJ-1"})
	require.NoError(t, err)
	require.Equal(t, "rows", found.word)
	require.Equal(t, []string{"PROJ-1"}, args)
}

func TestUnknownCommandFails(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"picker"},
		{"picker", "nothing"},
		{"nothing", "open"},
		{"--nothing"},
		{"open", "picker"},
	} {
		err := Run(context.Background(), args, &bytes.Buffer{})
		require.ErrorIs(t, err, errUnknownCommand, "%q", args)
	}
}

var implementedCommands = []commandKey{
	{topic: "bridge", word: "report"},
	{topic: "tmux", word: "setup"},
	{topic: "tmux", word: "mark-seen"},
	{topic: "picker", word: "open"},
	{topic: "picker", word: "rows"},
	{topic: "picker", word: "preview"},
	{topic: "picker", word: "accept"},
	{topic: "session", word: "tie"},
}

func TestStubCommandFailsAsNotImplemented(t *testing.T) {
	t.Parallel()
	for _, entry := range commandTable {
		if slices.Contains(implementedCommands, commandKey{topic: entry.topic, word: entry.word}) {
			continue
		}
		err := Run(context.Background(), []string{entry.topic, entry.word}, &bytes.Buffer{})
		require.ErrorIs(t, err, errNotImplemented, entry.name())
		require.ErrorContains(t, err, entry.topic+" "+entry.word)
	}
}

func TestDefaultHelpHidesPlumbingCommands(t *testing.T) {
	t.Parallel()
	for _, option := range []string{helpOption, shortHelpOption} {
		var output bytes.Buffer
		require.NoError(t, Run(context.Background(), []string{option}, &output))
		for _, entry := range commandTable {
			if entry.isPlumbing {
				require.NotContains(t, output.String(), entry.name())
			} else {
				require.Contains(t, output.String(), entry.name())
			}
		}
	}
}

func TestPlumbingHelpShowsAllCommands(t *testing.T) {
	t.Parallel()
	var output bytes.Buffer
	require.NoError(t, Run(context.Background(), []string{helpPlumbingOption}, &output))
	for _, entry := range commandTable {
		require.Contains(t, output.String(), entry.name())
	}
}
