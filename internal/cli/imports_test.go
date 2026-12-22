package cli

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const testifyPath = "github.com/stretchr/testify"

// externalImports are the packages outside the module and outside the
// standard library that a package may import.
var externalImports = map[string][]string{
	"internal/cli":   {"go.yaml.in/yaml/v3"},
	"internal/store": {"modernc.org/sqlite"},
}

var allowedImports = map[string][]string{
	"internal/model":     {},
	"internal/jsonstore": {"internal/model"},
	"internal/store":     {"internal/model"},
	"internal/bridge":    {"internal/model"},
	"internal/track":     {"internal/model"},
	"internal/launch":    {"internal/model"},
	"internal/picker":    {"internal/model"},
	"internal/tmux":      {"internal/model"},
	"internal/fzf":       {"internal/model"},
	"internal/jira":      {"internal/model"},
	"internal/dirs":      {},
	"plugin":             {},
	"internal/cli": {
		"internal/model",
		"internal/jsonstore",
		"internal/bridge",
		"internal/track",
		"internal/launch",
		"internal/picker",
		"internal/tmux",
		"internal/fzf",
		"internal/jira",
		"internal/dirs",
		"plugin",
	},
	"cmd/mm":        {"internal/cli"},
	"cmd/mm-import": {"internal/model", "internal/store", "internal/jsonstore"},
}

func TestEveryPackageImportsOnlyWhatItIsAllowedTo(t *testing.T) {
	t.Parallel()
	root := moduleRoot(t)
	modulePath := readModulePath(t, root)
	var violations []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if path != root && shouldSkipDirectory(path, entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		packageDirectory, err := filepath.Rel(root, filepath.Dir(path))
		if err != nil {
			return err
		}
		packageDirectory = filepath.ToSlash(packageDirectory)
		if _, isKnownPackage := allowedImports[packageDirectory]; !isKnownPackage {
			violations = append(violations, packageDirectory+" is not in the table")
			return nil
		}
		isTest := strings.HasSuffix(path, "_test.go")
		for _, importPath := range readImports(t, path) {
			if !isImportAllowed(modulePath, packageDirectory, importPath, isTest) {
				violations = append(violations, packageDirectory+"/"+entry.Name()+" imports "+importPath)
			}
		}
		return nil
	})
	require.NoError(t, err)
	require.Empty(t, violations, "the imports break the table of allowed imports")
}

func isImportAllowed(modulePath, packageDirectory, importPath string, isTest bool) bool {
	if isStandardLibrary(importPath) {
		return true
	}
	if isTest && (importPath == testifyPath || strings.HasPrefix(importPath, testifyPath+"/")) {
		return true
	}
	if slices.Contains(externalImports[packageDirectory], importPath) {
		return true
	}
	internalPath, isInModule := strings.CutPrefix(importPath, modulePath+"/")
	if !isInModule {
		return false
	}
	return internalPath == packageDirectory || slices.Contains(allowedImports[packageDirectory], internalPath)
}

func isStandardLibrary(importPath string) bool {
	firstElement, _, _ := strings.Cut(importPath, "/")
	return !strings.Contains(firstElement, ".")
}

func shouldSkipDirectory(path, name string) bool {
	if name == "testdata" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
		return true
	}
	_, err := os.Stat(filepath.Join(path, "go.mod"))
	return err == nil
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	directory, err := os.Getwd()
	require.NoError(t, err)
	for {
		_, err := os.Stat(filepath.Join(directory, "go.mod"))
		if err == nil {
			return directory
		}
		parent := filepath.Dir(directory)
		require.NotEqual(t, directory, parent, "no go.mod above the test directory")
		directory = parent
	}
}

func readModulePath(t *testing.T, root string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(root, "go.mod"))
	require.NoError(t, err)
	for line := range strings.Lines(string(content)) {
		modulePath, isModuleLine := strings.CutPrefix(line, "module ")
		if isModuleLine {
			return strings.TrimSpace(modulePath)
		}
	}
	require.FailNow(t, "go.mod has no module line")
	return ""
}

func readImports(t *testing.T, path string) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
	require.NoError(t, err)
	imports := make([]string, 0, len(file.Imports))
	for _, spec := range file.Imports {
		importPath, err := strconv.Unquote(spec.Path.Value)
		require.NoError(t, err)
		imports = append(imports, importPath)
	}
	return imports
}
