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

const (
	concurrentInstalls = 8
	testBinaryPath     = "/opt/tools/mm"
)

// readTree returns the content of every file under dir by its slash
// path relative to dir. The content of a symbolic link is its target.
func readTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := readFileOrLink(path, entry)
		if err != nil {
			return err
		}
		relativePath, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		tree[filepath.ToSlash(relativePath)] = content
		return nil
	})
	require.NoError(t, err)
	return tree
}

func readFileOrLink(path string, entry fs.DirEntry) (string, error) {
	if entry.Type() == fs.ModeSymlink {
		return os.Readlink(path)
	}
	content, err := os.ReadFile(path)
	return string(content), err
}

// installedTree returns the embedded files and the link to testBinaryPath.
func installedTree(t *testing.T) map[string]string {
	t.Helper()
	tree := map[string]string{ProgramPath: testBinaryPath}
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
	dir, err := Install(parentDir, testBinaryPath)
	require.NoError(t, err)
	require.Equal(t, parentDir, filepath.Dir(dir))
	require.Equal(t, installedTree(t), readTree(t, dir))

	entries, err := os.ReadDir(parentDir)
	require.NoError(t, err)
	require.Len(t, entries, 1, "no temporary directory stays")
}

func TestInstallWritesAVersionOnce(t *testing.T) {
	t.Parallel()
	parentDir := t.TempDir()
	dir, err := Install(parentDir, testBinaryPath)
	require.NoError(t, err)
	changedPath := filepath.Join(dir, HooksPath)
	require.NoError(t, os.WriteFile(changedPath, []byte("changed"), 0o644))

	secondDir, err := Install(parentDir, testBinaryPath)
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
		group.Go(func() { dirs[i], errs[i] = Install(parentDir, testBinaryPath) })
	}
	group.Wait()
	for i := range concurrentInstalls {
		require.NoError(t, errs[i])
		require.Equal(t, dirs[0], dirs[i])
	}
	require.Equal(t, installedTree(t), readTree(t, dirs[0]))
	entries, err := os.ReadDir(parentDir)
	require.NoError(t, err)
	require.Len(t, entries, 1)
}

func TestInstallNeedsARoot(t *testing.T) {
	t.Parallel()
	_, err := Install("", testBinaryPath)
	require.ErrorIs(t, err, errMissingPath)
}

func TestInstallNeedsAnAbsoluteBinaryPath(t *testing.T) {
	t.Parallel()
	for _, binaryPath := range []string{"", "mm", "./mm"} {
		_, err := Install(t.TempDir(), binaryPath)
		require.ErrorIs(t, err, errRelativeBinary, "%q", binaryPath)
	}
}

func TestEachBinaryPathGetsItsOwnDirectory(t *testing.T) {
	t.Parallel()
	parentDir := t.TempDir()
	first, err := Install(parentDir, testBinaryPath)
	require.NoError(t, err)
	second, err := Install(parentDir, "/opt/other/mm")
	require.NoError(t, err)
	require.NotEqual(t, first, second)
	for dir, want := range map[string]string{first: testBinaryPath, second: "/opt/other/mm"} {
		target, err := os.Readlink(filepath.Join(dir, ProgramPath))
		require.NoError(t, err)
		require.Equal(t, want, target)
	}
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
		version, err := hashVersion(files, testBinaryPath)
		require.NoError(t, err)
		require.False(t, seen[version], "two file sets share the version %q", version)
		seen[version] = true
	}
	again, err := hashVersion(base, testBinaryPath)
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
		"link-ticket":   "\nmm session link-ticket 'PROJ-1234'\n",
		"unlink-ticket": " session unlink-ticket\n",
		"set-priority":  " session priority $ARGUMENTS\n",
		"sync-ticket":   "\nmm ticket sync 'PROJ-1234' --title ",
		"goto-session":  "\nmm session goto --ticket 'PROJ-1234'\n",
		"add-session":   "\nmm session add --key 'PROJ-1234 fix app' --directory '/home/user/src/app' --ticket 'PROJ-1234' --prompt-file - <<'MM_PROMPT_END'\n",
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
			"Bash(mm " + command + " *)",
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
	require.Contains(t, text, "\nallowed-tools: Bash(mm session goto *)\n")
	require.Contains(t, text, "Use only when the user asks")
	require.NotContains(t, text, "disable-model-invocation", "the agent can start the skill")
	require.NotContains(t, text, "sync-ticket")
	require.Equal(t, 1, strings.Count(text, "\nmm "))
}
