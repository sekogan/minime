// Package plugin holds the Claude Code plugin "minime" and writes it to
// disk.
//
// The plugin has five files:
//
//   - ".claude-plugin/plugin.json", the manifest with the plugin name.
//   - "hooks/hooks.json", the hooks. Each hook runs "mm bridge report"
//     with the bridge directory inside the container.
//   - "skills/ticket/SKILL.md", the skill "/minime:ticket". It runs
//     "mm session tie" with the ticket ID that the user typed.
//   - "skills/unticket/SKILL.md", the skill "/minime:unticket". It runs
//     "mm session untie".
//   - "skills/priority/SKILL.md", the skill "/minime:priority". It runs
//     "mm session priority" with the priority that the user typed.
package plugin

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// HooksPath is the path of the hooks file inside the plugin directory.
const HooksPath = "hooks/hooks.json"

const (
	filesDir         = "files"
	versionHexLength = 16
	temporaryPattern = ".new-*"
	dirPerm          = 0o755
	filePerm         = 0o644
	versionSeparator = 0
)

//go:embed all:files
var embedded embed.FS

var errMissingPath = errors.New("missing path")

// Files returns the files of the plugin. Their paths are relative to the
// plugin directory.
func Files() fs.FS {
	files, err := fs.Sub(embedded, filesDir)
	if err != nil {
		panic(err)
	}
	return files
}

// Install writes the plugin files into a directory under parentDir
// and returns that directory. A hash of the files names the directory. So
// each version of the plugin gets its own directory, and Install writes
// it once. A running instance keeps the directory of its version.
// Install writes a new directory under a temporary name and renames it
// when it is complete.
func Install(parentDir string) (string, error) {
	if parentDir == "" {
		return "", fmt.Errorf("%w: plugin root", errMissingPath)
	}
	files := Files()
	version, err := hashFiles(files)
	if err != nil {
		return "", err
	}
	versionDir := filepath.Join(parentDir, version)
	if isDir(versionDir) {
		return versionDir, nil
	}
	err = os.MkdirAll(parentDir, dirPerm)
	if err != nil {
		return "", err
	}
	temporaryDir, err := os.MkdirTemp(parentDir, temporaryPattern)
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(temporaryDir) }()
	err = writeFiles(files, temporaryDir)
	if err != nil {
		return "", err
	}
	err = os.Rename(temporaryDir, versionDir)
	if err != nil && !isDir(versionDir) {
		return "", err
	}
	return versionDir, nil
}

// hashFiles returns a hash of the paths and the content of all files.
func hashFiles(files fs.FS) (string, error) {
	hash := sha256.New()
	err := fs.WalkDir(files, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := fs.ReadFile(files, path)
		if err != nil {
			return err
		}
		for _, part := range [][]byte{[]byte(path), {versionSeparator}, content, {versionSeparator}} {
			_, _ = hash.Write(part)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil))[:versionHexLength], nil
}

func writeFiles(files fs.FS, dir string) error {
	err := os.Chmod(dir, dirPerm)
	if err != nil {
		return err
	}
	return fs.WalkDir(files, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || path == "." {
			return err
		}
		destinationPath := filepath.Join(dir, filepath.FromSlash(path))
		if entry.IsDir() {
			return os.Mkdir(destinationPath, dirPerm)
		}
		content, err := fs.ReadFile(files, path)
		if err != nil {
			return err
		}
		return os.WriteFile(destinationPath, content, filePerm)
	})
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
