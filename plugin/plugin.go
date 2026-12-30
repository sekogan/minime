// Package plugin holds the Claude Code plugin "mm" and writes it to
// disk.
//
// The plugin has these files and a link:
//
//   - ".claude-plugin/plugin.json", the manifest with the plugin name.
//   - "bin/mm", a symbolic link to the "mm" binary. Install makes it. The
//     hooks run it by its path. Claude Code adds "bin" to the PATH of the
//     commands of a session. So the skills run "mm" by its name.
//   - "hooks/hooks.json", the hooks. Each hook runs "mm bridge report".
//   - "skills/link-ticket/SKILL.md", the skill "/mm:link-ticket". It runs
//     the skill "/mm:sync-ticket". Then it runs "mm session link-ticket"
//     with the same ticket ID.
//   - "skills/unlink-ticket/SKILL.md", the skill "/mm:unlink-ticket". It runs
//     "mm session unlink-ticket".
//   - "skills/set-priority/SKILL.md", the skill "/mm:set-priority". It runs
//     "mm session priority" with the priority that the user typed.
//   - "skills/sync-ticket/SKILL.md", the skill "/mm:sync-ticket". It runs
//     "mm ticket sync" with the data of the ticket that the user named. The
//     agent fetches this data itself.
//   - "skills/add-session/SKILL.md", the skill "/mm:add-session". It runs
//     the skill "/mm:sync-ticket" if the new session has a ticket. Then it
//     runs "mm session add" with the values that the agent found in the
//     description.
//   - "skills/goto-session/SKILL.md", the skill "/mm:goto-session". It runs
//     "mm session goto" with the ID of the ticket that the user means. The
//     agent finds the ID itself.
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

// ProgramPath is the path of the link to "mm" inside the plugin directory.
const ProgramPath = "bin/mm"

// LinkTicketSkill is the name of the skill that syncs a ticket and links the
// session to it. A prompt runs it with the ticket ID as its argument.
const LinkTicketSkill = "/mm:link-ticket"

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

var (
	errMissingPath    = errors.New("missing path")
	errRelativeBinary = errors.New("the path of the binary is not absolute")
)

// Files returns the files of the plugin. Their paths are relative to the
// plugin directory.
func Files() fs.FS {
	files, err := fs.Sub(embedded, filesDir)
	if err != nil {
		panic(err)
	}
	return files
}

// Install writes the plugin files into a directory under parentDir and
// returns that directory. ProgramPath in it links to binaryPath, which must be
// absolute. Each version of the files and each binaryPath gets its own
// directory. So a running instance keeps the directory of its version.
func Install(parentDir, binaryPath string) (string, error) {
	if parentDir == "" {
		return "", fmt.Errorf("%w: plugin root", errMissingPath)
	}
	if !filepath.IsAbs(binaryPath) {
		return "", fmt.Errorf("%w: %q", errRelativeBinary, binaryPath)
	}
	files := Files()
	version, err := hashVersion(files, binaryPath)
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
	err = linkProgram(temporaryDir, binaryPath)
	if err != nil {
		return "", err
	}
	err = os.Rename(temporaryDir, versionDir)
	if err != nil && !isDir(versionDir) {
		return "", err
	}
	return versionDir, nil
}

func hashVersion(files fs.FS, binaryPath string) (string, error) {
	hash := sha256.New()
	_, _ = hash.Write(append([]byte(binaryPath), versionSeparator))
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

func linkProgram(dir, binaryPath string) error {
	linkPath := filepath.Join(dir, filepath.FromSlash(ProgramPath))
	err := os.Mkdir(filepath.Dir(linkPath), dirPerm)
	if err != nil {
		return err
	}
	return os.Symlink(binaryPath, linkPath)
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
