package plugin

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
)

const concurrentInstalls = 8

// readTree returns the content of every file under dir by its slash
// path relative to dir.
func readTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		relativePath, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		tree[filepath.ToSlash(relativePath)] = string(content)
		return nil
	})
	require.NoError(t, err)
	return tree
}

func embeddedTree(t *testing.T) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := fs.WalkDir(Files(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := fs.ReadFile(Files(), path)
		tree[path] = string(content)
		return err
	})
	require.NoError(t, err)
	return tree
}

func TestInstallWritesEveryEmbeddedFile(t *testing.T) {
	t.Parallel()
	parentDir := filepath.Join(t.TempDir(), "plugin")
	dir, err := Install(parentDir)
	require.NoError(t, err)
	require.Equal(t, parentDir, filepath.Dir(dir))
	require.Equal(t, embeddedTree(t), readTree(t, dir))

	entries, err := os.ReadDir(parentDir)
	require.NoError(t, err)
	require.Len(t, entries, 1, "no temporary directory stays")
}

func TestInstallWritesAVersionOnce(t *testing.T) {
	t.Parallel()
	parentDir := t.TempDir()
	dir, err := Install(parentDir)
	require.NoError(t, err)
	changedPath := filepath.Join(dir, HooksPath)
	require.NoError(t, os.WriteFile(changedPath, []byte("changed"), 0o644))

	secondDir, err := Install(parentDir)
	require.NoError(t, err)
	require.Equal(t, dir, secondDir)
	content, err := os.ReadFile(changedPath)
	require.NoError(t, err)
	require.Equal(t, "changed", string(content))
}

func TestConcurrentInstallsGiveOneComplete(t *testing.T) {
	t.Parallel()
	parentDir := t.TempDir()
	dirs := make([]string, concurrentInstalls)
	errs := make([]error, concurrentInstalls)
	var group sync.WaitGroup
	for i := range concurrentInstalls {
		group.Go(func() { dirs[i], errs[i] = Install(parentDir) })
	}
	group.Wait()
	for i := range concurrentInstalls {
		require.NoError(t, errs[i])
		require.Equal(t, dirs[0], dirs[i])
	}
	require.Equal(t, embeddedTree(t), readTree(t, dirs[0]))
	entries, err := os.ReadDir(parentDir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
}

func TestInstallNeedsARoot(t *testing.T) {
	t.Parallel()
	_, err := Install("")
	require.ErrorIs(t, err, errMissingPath)
}

func TestVersionChangesWithAnyFile(t *testing.T) {
	t.Parallel()
	base := fstest.MapFS{"a": {Data: []byte("1")}, "b/c": {Data: []byte("2")}}
	variants := []fstest.MapFS{
		base,
		{"a": {Data: []byte("1")}, "b/c": {Data: []byte("3")}},
		{"a": {Data: []byte("1")}, "b/d": {Data: []byte("2")}},
		{"a": {Data: []byte("1")}, "b/c": {Data: []byte("2")}, "e": {Data: []byte{}}},
	}
	seen := map[string]bool{}
	for _, files := range variants {
		version, err := hashFiles(files)
		require.NoError(t, err)
		require.False(t, seen[version], "two file sets share the version %q", version)
		seen[version] = true
	}
	again, err := hashFiles(base)
	require.NoError(t, err)
	require.True(t, seen[again])
}

func TestManifestNamesThePluginAfterTheCommand(t *testing.T) {
	t.Parallel()
	content, err := fs.ReadFile(Files(), ".claude-plugin/plugin.json")
	require.NoError(t, err)
	var manifest map[string]any
	require.NoError(t, json.Unmarshal(content, &manifest))
	require.Equal(t, "mm", manifest["name"])
	require.Equal(t, "minime", manifest["displayName"])
}

func TestEachSkillRunsItsCommand(t *testing.T) {
	t.Parallel()
	skills := map[string]string{
		"link-ticket":   "\n/usr/local/bin/mm session link-ticket 'PROJ-1234'\n",
		"unlink-ticket": " session unlink-ticket\n",
		"set-priority":  " session priority $ARGUMENTS\n",
		"sync-ticket":   "\n/usr/local/bin/mm ticket sync 'PROJ-1234' --title ",
		"goto-session":  "\n/usr/local/bin/mm session goto --ticket 'PROJ-1234'\n",
		"add-session":   "\n/usr/local/bin/mm session add --key 'PROJ-1234 fix app' --directory '/home/user/src/app' --ticket 'PROJ-1234' --prompt-file - <<'MM_PROMPT_END'\n",
	}
	for name, command := range skills {
		content, err := fs.ReadFile(Files(), "skills/"+name+"/SKILL.md")
		require.NoError(t, err)
		text := string(content)
		require.True(t, strings.HasPrefix(text, "---\nname: "+name+"\n"), name)
		require.Contains(t, text, command, name)
	}
}

func TestLinkTicketSkillNamesASkillOfThePlugin(t *testing.T) {
	t.Parallel()
	name, found := strings.CutPrefix(LinkTicketSkill, "/mm:")
	require.True(t, found)
	_, err := fs.Stat(Files(), "skills/"+name+"/SKILL.md")
	require.NoError(t, err)
}

func TestSkillWithATicketMayRunTheSyncSkillAndItsOwnCommand(t *testing.T) {
	t.Parallel()
	for name, command := range map[string]string{
		"link-ticket": "session link-ticket",
		"add-session": "session add",
	} {
		content, err := fs.ReadFile(Files(), "skills/"+name+"/SKILL.md")
		require.NoError(t, err)
		_, rest, found := strings.Cut(string(content), "\nallowed-tools: ")
		require.True(t, found, name)
		allowed, body, _ := strings.Cut(rest, "\n")
		require.ElementsMatch(t, []string{
			"Skill(mm:sync-ticket)",
			"Bash(/usr/local/bin/mm " + command + " *)",
		}, strings.Split(allowed, ", "), name)
		require.Contains(t, body, "/mm:sync-ticket", name)
	}
}

func TestGoToSkillRunsOnlyItsCommandAndOnlyWhenTheUserAsks(t *testing.T) {
	t.Parallel()
	content, err := fs.ReadFile(Files(), "skills/goto-session/SKILL.md")
	require.NoError(t, err)
	text := string(content)
	require.Contains(t, text, "\nargument-hint: TICKET\n")
	require.Contains(t, text, "\nallowed-tools: Bash(/usr/local/bin/mm session goto *)\n")
	require.Contains(t, text, "Use only when the user asks")
	require.NotContains(t, text, "disable-model-invocation", "the agent can start the skill")
	require.NotContains(t, text, "sync-ticket")
	require.Equal(t, 1, strings.Count(text, "\n/usr/local/bin/mm "))
}
