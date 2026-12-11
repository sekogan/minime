package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

var variablePattern = regexp.MustCompile(`"(MINIME_[A-Z_]+)"`)

// readVariables returns the names of the environment variables that the
// code of this package names.
func readVariables(t *testing.T) []string {
	t.Helper()
	sources, err := filepath.Glob("*.go")
	require.NoError(t, err)
	seen := map[string]bool{}
	var names []string
	for _, source := range sources {
		if strings.HasSuffix(source, "_test.go") {
			continue
		}
		content, err := os.ReadFile(source)
		require.NoError(t, err)
		for _, match := range variablePattern.FindAllStringSubmatch(string(content), -1) {
			if !seen[match[1]] {
				seen[match[1]] = true
				names = append(names, match[1])
			}
		}
	}
	require.Contains(t, names, dataDirectoryVariable)
	return names
}

func TestInstallNamesEveryVariable(t *testing.T) {
	t.Parallel()
	content, err := os.ReadFile(filepath.Join(moduleRoot(t), "Makefile"))
	require.NoError(t, err)
	for _, name := range readVariables(t) {
		require.Contains(t, string(content), name)
	}
}
