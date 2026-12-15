package cli

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/picker"
)

func noEnviron() []string {
	return nil
}

func environOf(entries ...string) func() []string {
	return func() []string {
		return entries
	}
}

func promptNames(prompts []picker.SessionPrompt) []string {
	names := make([]string, 0, len(prompts))
	for _, prompt := range prompts {
		names = append(names, prompt.Name())
	}
	return names
}

func TestSessionPromptsAreOrderedByTheirNumber(t *testing.T) {
	t.Parallel()
	prompts, err := readSessionPrompts(environOf(
		"HOME=/home/user",
		"MINIME_TICKET_SESSION_PROMPT_10=tenth=ten",
		"MINIME_TICKET_SESSION_PROMPT_9=ninth=nine",
		"MINIME_TICKET_SESSION_PROMPT_007=seventh=seven",
		"MINIME_JIRA_URL=https://example.com",
	))
	require.NoError(t, err)
	require.Equal(t, []string{"seventh", "ninth", "tenth"}, promptNames(prompts))
}

func TestNoSessionPromptVariableGivesNoPrompts(t *testing.T) {
	t.Parallel()
	prompts, err := readSessionPrompts(environOf("HOME=/home/user"))
	require.NoError(t, err)
	require.Empty(t, prompts)
}

func TestBadSessionPromptVariableIsAnError(t *testing.T) {
	t.Parallel()
	for name, entries := range map[string][]string{
		"no number":    {"MINIME_TICKET_SESSION_PROMPT=a=b"},
		"no separator": {"MINIME_TICKET_SESSION_PROMPT1=a=b"},
		"empty number": {"MINIME_TICKET_SESSION_PROMPT_=a=b"},
		"letters":      {"MINIME_TICKET_SESSION_PROMPT_A=a=b"},
		"other suffix": {"MINIME_TICKET_SESSION_PROMPTS_1=a=b"},
		"sign":         {"MINIME_TICKET_SESSION_PROMPT_+1=a=b"},
		"too large":    {"MINIME_TICKET_SESSION_PROMPT_99999999999999999999999=a=b"},
		"same number":  {"MINIME_TICKET_SESSION_PROMPT_1=a=b", "MINIME_TICKET_SESSION_PROMPT_01=c=d"},
	} {
		_, err := readSessionPrompts(environOf(entries...))
		require.ErrorIs(t, err, errBadPromptVariable, name)
		require.ErrorContains(t, err, "MINIME_TICKET_SESSION_PROMPT", name)
	}
}

func TestBadOrRepeatedSessionPromptNamesItsVariable(t *testing.T) {
	t.Parallel()
	_, err := readSessionPrompts(environOf("MINIME_TICKET_SESSION_PROMPT_1=a=b", "MINIME_TICKET_SESSION_PROMPT_2=develop"))
	require.ErrorContains(t, err, "MINIME_TICKET_SESSION_PROMPT_2")

	_, err = readSessionPrompts(environOf("MINIME_TICKET_SESSION_PROMPT_1=a=b", "MINIME_TICKET_SESSION_PROMPT_2=a=c"))
	require.ErrorIs(t, err, errRepeatedPromptName)
	require.ErrorContains(t, err, "MINIME_TICKET_SESSION_PROMPT_1")
	require.ErrorContains(t, err, "MINIME_TICKET_SESSION_PROMPT_2")
}

func TestPickerSettingsRejectABadSessionPrompt(t *testing.T) {
	t.Parallel()
	environment := map[string]string{
		homeVariable:          "/home/user",
		jiraURLVariable:       "https://api.atlassian.com/ex/jira/cloud-id",
		jiraUserVariable:      "user@example.com",
		jiraTokenPathVariable: "/secrets/jira-token",
	}
	_, err := readPickerSettings(lookupIn(environment), environOf("MINIME_TICKET_SESSION_PROMPT_1=develop"), "/bin/mm")
	require.ErrorContains(t, err, "MINIME_TICKET_SESSION_PROMPT_1")

	settings, err := readPickerSettings(lookupIn(environment), environOf("MINIME_TICKET_SESSION_PROMPT_1=develop=go"), "/bin/mm")
	require.NoError(t, err)
	require.Equal(t, []string{"develop"}, promptNames(settings.prompts))
}
