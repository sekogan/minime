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
	"internal/store":     {"internal/model"},
	"internal/writeback": {"internal/model"},
	"internal/bridge":    {"internal/model"},
	"internal/track":     {"internal/model", "internal/writeback"},
	"internal/launch":    {"internal/model"},
	"internal/picker":    {"internal/model"},
	"internal/watch":     {"internal/model", "internal/match"},
	"internal/tmux":      {"internal/model"},
	"internal/fzf":       {"internal/model"},
	"internal/jira":      {"internal/model"},
	"internal/dirs":      {},
	"internal/match":     {},
	"internal/notify":    {},
	"internal/process":   {},
	"internal/systemd":   {},
	"plugin":             {},
	"internal/cli": {
		"internal/model",
		"internal/store",
		"internal/bridge",
		"internal/track",
		"internal/launch",
		"internal/picker",
		"internal/watch",
		"internal/tmux",
		"internal/fzf",
		"internal/jira",
		"internal/dirs",
		"internal/match",
		"internal/notify",
		"internal/process",
		"internal/systemd",
		"plugin",
	},
	"cmd/mm": {"internal/cli"},
}

func TestEveryPackageImportsOnlyWhatItIsAllowedTo(t *testing.T) {
	t.Parallel()
	moduleDir := moduleRoot(t)
	modulePath := readModulePath(t, moduleDir)
	var violations []string
	err := filepath.WalkDir(moduleDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if path != moduleDir && shouldSkipDirectory(path, entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		packageDir, err := filepath.Rel(moduleDir, filepath.Dir(path))
		if err != nil {
			return err
		}
		packageDir = filepath.ToSlash(packageDir)
		if _, ok := allowedImports[packageDir]; !ok {
			violations = append(violations, packageDir+" is not in the table")
			return nil
		}
		isTest := strings.HasSuffix(path, "_test.go")
		for _, importPath := range readImports(t, path) {
			if !isImportAllowed(modulePath, packageDir, importPath, isTest) {
				violations = append(violations, packageDir+"/"+entry.Name()+" imports "+importPath)
			}
		}
		return nil
	})
	require.NoError(t, err)
	require.Empty(t, violations, "the imports break the table of allowed imports")
}

func isImportAllowed(modulePath, packageDir, importPath string, isTest bool) bool {
	if isStandardLibrary(importPath) {
		return true
	}
	if isTest && (importPath == testifyPath || strings.HasPrefix(importPath, testifyPath+"/")) {
		return true
	}
	if slices.Contains(externalImports[packageDir], importPath) {
		return true
	}
	internalPath, ok := strings.CutPrefix(importPath, modulePath+"/")
	if !ok {
		return false
	}
	return internalPath == packageDir || slices.Contains(allowedImports[packageDir], internalPath)
}

func isStandardLibrary(importPath string) bool {
	firstElement, _, _ := strings.Cut(importPath, "/")
	return !strings.Contains(firstElement, ".")
}

func shouldSkipDirectory(dir, name string) bool {
	if name == "testdata" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") {
		return true
	}
	_, err := os.Stat(filepath.Join(dir, "go.mod"))
	return err == nil
}

func moduleRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	require.NoError(t, err)
	for {
		_, err := os.Stat(filepath.Join(dir, "go.mod"))
		if err == nil {
			return dir
		}
		parentDir := filepath.Dir(dir)
		require.NotEqual(t, dir, parentDir, "no go.mod above the test directory")
		dir = parentDir
	}
}

func readModulePath(t *testing.T, moduleDir string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(moduleDir, "go.mod"))
	require.NoError(t, err)
	for line := range strings.Lines(string(content)) {
		modulePath, ok := strings.CutPrefix(line, "module ")
		if ok {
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
