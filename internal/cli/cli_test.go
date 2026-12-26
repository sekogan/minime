package cli

import (
	"bytes"
	"context"
	"regexp"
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
	found, args, err := findCommand([]string{"picker", "directories", "recent"})
	require.NoError(t, err)
	require.Equal(t, "directories", found.word)
	require.Equal(t, []string{"recent"}, args)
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

func TestDefaultHelpHidesPlumbingCommands(t *testing.T) {
	t.Parallel()
	for _, flag := range []string{helpFlag, shortHelpFlag} {
		var output bytes.Buffer
		require.NoError(t, Run(context.Background(), []string{flag}, &output))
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
	require.NoError(t, Run(context.Background(), []string{helpPlumbingFlag}, &output))
	for _, entry := range commandTable {
		require.Contains(t, output.String(), entry.name())
	}
}
