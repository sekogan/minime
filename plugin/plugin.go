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

// HooksFile is the path of the hooks file inside the plugin directory.
const HooksFile = "hooks/hooks.json"

const (
	filesRoot        = "files"
	versionHexLength = 16
	temporaryPattern = ".new-*"
	directoryMode    = 0o755
	fileMode         = 0o644
	versionSeparator = 0
)

//go:embed all:files
var embedded embed.FS

var errMissingPath = errors.New("missing path")

// Files returns the files of the plugin. Their paths are relative to the
// plugin directory.
func Files() fs.FS {
	files, err := fs.Sub(embedded, filesRoot)
	if err != nil {
		panic(err)
	}
	return files
}

// Install writes the plugin files into a directory under root and
// returns that directory. A hash of the files names the directory. So
// each version of the plugin gets its own directory, and Install writes
// it once. A running instance keeps the directory of its version.
// Install writes a new directory under a temporary name and renames it
// when it is complete.
func Install(root string) (string, error) {
	if root == "" {
		return "", fmt.Errorf("%w: plugin root", errMissingPath)
	}
	files := Files()
	version, err := versionOf(files)
	if err != nil {
		return "", err
	}
	target := filepath.Join(root, version)
	if isDirectory(target) {
		return target, nil
	}
	err = os.MkdirAll(root, directoryMode)
	if err != nil {
		return "", err
	}
	temporary, err := os.MkdirTemp(root, temporaryPattern)
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(temporary) }()
	err = writeFiles(files, temporary)
	if err != nil {
		return "", err
	}
	err = os.Rename(temporary, target)
	if err != nil && !isDirectory(target) {
		return "", err
	}
	return target, nil
}

// versionOf returns a hash of the paths and the content of all files.
func versionOf(files fs.FS) (string, error) {
	hash := sha256.New()
	err := fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		content, err := fs.ReadFile(files, name)
		if err != nil {
			return err
		}
		for _, part := range [][]byte{[]byte(name), {versionSeparator}, content, {versionSeparator}} {
			_, _ = hash.Write(part)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil))[:versionHexLength], nil
}

func writeFiles(files fs.FS, target string) error {
	err := os.Chmod(target, directoryMode)
	if err != nil {
		return err
	}
	return fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || name == "." {
			return err
		}
		destination := filepath.Join(target, filepath.FromSlash(name))
		if entry.IsDir() {
			return os.Mkdir(destination, directoryMode)
		}
		content, err := fs.ReadFile(files, name)
		if err != nil {
			return err
		}
		return os.WriteFile(destination, content, fileMode)
	})
}

func isDirectory(name string) bool {
	info, err := os.Stat(name)
	return err == nil && info.IsDir()
}
