package picker

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

func parseMasks(t *testing.T, texts ...string) []ProjectMask {
	t.Helper()
	masks, err := ParseProjectMasks(texts)
	require.NoError(t, err)
	return masks
}

func TestProjectMaskNeedsExactlyOneWildcard(t *testing.T) {
	t.Parallel()
	masks, err := ParseProjectMasks(nil)
	require.NoError(t, err)
	require.Empty(t, masks)
	for _, text := range []string{"", "acme", "**", "a*b*", "?", "[a]"} {
		_, err := ParseProjectMasks([]string{"*.git", text})
		require.ErrorIs(t, err, errBadProjectMask, "%q", text)
	}
	for _, text := range []string{"*", "*.git", "acme-*.repo", "a?[*]"} {
		_, err := ParseProjectMasks([]string{text})
		require.NoError(t, err, "%q", text)
	}
}

func TestProjectNameIsTheTextThatTheWildcardMatches(t *testing.T) {
	t.Parallel()
	masks := parseMasks(t, "acme-*.repo", "*.git", "a*a", "?[*]")
	for workDir, want := range map[string]string{
		"/home/user/acme-api.repo":  "api",
		"/home/user/src/tool.git/":  "tool",
		"/home/user/acme-.repo":     "acme-.repo",
		"/home/user/.git":           ".git",
		"/home/user/plain":          "plain",
		"/home/user/a":              "a",
		"/home/user/aa":             "aa",
		"/home/user/aba":            "b",
		"/home/user/?[x]":           "x",
		"/home/user/x[y]":           "x[y]",
		"/home/user/acme-tool.repo": "tool",
	} {
		require.Equal(t, want, projectName(workDir, masks), "%q", workDir)
	}
}

func TestFirstMatchingProjectMaskWins(t *testing.T) {
	t.Parallel()
	const workDir = "/home/user/acme-api.git"
	require.Equal(t, "api.git", projectName(workDir, parseMasks(t, "acme-*", "*.git")))
	require.Equal(t, "acme-api", projectName(workDir, parseMasks(t, "*.git", "acme-*")))
	require.Equal(t, "acme-api.git", projectName(workDir, nil))
}

func TestSessionRowsShowTheProjectNameOfTheMasks(t *testing.T) {
	t.Parallel()
	ticket := model.Ticket{ID: "PROJ-1188", Title: "Add export to CSV", Type: "Task"}
	linked := session("linked", ticket.ID, model.StateReady, time.Minute, false)
	linked.WorkDir = "/home/user/acme-api.repo"
	f := newFixture(t, []model.Ticket{ticket}, []model.Session{linked})
	masks := parseMasks(t, "acme-*.repo")
	list := NewList(f.store, f.refresher, f.screen, f.directories, testHomeDir, masks, nil)
	require.Equal(t, len(projectHeader), projectColumn(list.projectNames(f.store.allSessions())).width, "the width counts the shown names")
	for _, shown := range []Menu{sessionsMenu, ticketListOf(ticket.ID)} {
		text := withoutColors(findRow(t, printRows(t, list, shown), sessionRowID(linked.ID)).text)
		require.Contains(t, text, columnGap+"api"+padding("api", len(projectHeader))+columnGap, "%q", text)
		require.NotContains(t, text, "acme", "%q", text)
	}
}
