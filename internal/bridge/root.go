package bridge

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/sekogan/minime/internal/model"
)

// LogFileName is the name of the log in a bridge directory.
const LogFileName = "log"

const bridgeDirectoryPermissions = 0o700

var (
	errBadInstance     = errors.New("bad instance ID")
	errBadOffset       = errors.New("bad log offset")
	errUnexpectedEntry = errors.New("unexpected entry in the bridge root")
)

// Root is the host side. It is the directory that holds one bridge
// directory per instance. The instance ID names the directory.
type Root struct {
	dir string
}

// NewRoot returns the host side of the bridge under dir.
func NewRoot(dir string) *Root {
	return &Root{dir: dir}
}

// Events returns the events of the log of the instance from the offset
// on. It also returns the offset after the last complete line. A line
// without its newline is not complete yet. A line that is not a valid
// event is an error that names the line. The error returns no events.
func (r *Root) Events(instanceID model.InstanceID, from model.LogOffset) ([]model.SessionEvent, model.LogOffset, error) {
	path, err := r.logPath(instanceID)
	if err != nil {
		return nil, from, err
	}
	text, err := readFrom(path, from)
	if err != nil {
		return nil, from, err
	}
	var events []model.SessionEvent
	next := from
	for {
		end := bytes.IndexByte(text, lineSeparator)
		if end < 0 {
			return events, next, nil
		}
		event, err := decodeLine(text[:end])
		if err != nil {
			// TODO(design): what "mm" does with a log line of an older format.
			return nil, from, fmt.Errorf("%s: line at offset %d: %q: %w", path, next, text[:end], err)
		}
		events = append(events, event)
		next += model.LogOffset(end + 1)
		text = text[end+1:]
	}
}

// Instances returns the instances that have a bridge directory, ordered
// by ID. A missing root holds no bridge directory. An entry of the root
// that is not a directory is an error.
func (r *Root) Instances() ([]model.InstanceID, error) {
	if r.dir == "" {
		return nil, fmt.Errorf("%w: bridge root", errMissingPath)
	}
	entries, err := os.ReadDir(r.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	instances := make([]model.InstanceID, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			return nil, fmt.Errorf("%w: %s", errUnexpectedEntry, filepath.Join(r.dir, entry.Name()))
		}
		instances = append(instances, model.InstanceID(entry.Name()))
	}
	return instances, nil
}

// CreateBridge creates the bridge directory of a new instance with an
// empty log. It returns the path of the directory. It creates the root if
// it is missing. An existing bridge directory of the instance is an error.
func (r *Root) CreateBridge(instanceID model.InstanceID) (string, error) {
	dir, err := r.bridgePath(instanceID)
	if err != nil {
		return "", err
	}
	err = os.MkdirAll(r.dir, bridgeDirectoryPermissions)
	if err != nil {
		return "", err
	}
	err = os.Mkdir(dir, bridgeDirectoryPermissions)
	if err != nil {
		return "", err
	}
	log, err := os.OpenFile(filepath.Join(dir, LogFileName), os.O_WRONLY|os.O_CREATE|os.O_EXCL, logFilePermissions)
	if err != nil {
		return "", err
	}
	return dir, log.Close()
}

// RemoveBridge removes the bridge directory of the instance with all its
// content. A missing directory is not an error.
func (r *Root) RemoveBridge(instanceID model.InstanceID) error {
	dir, err := r.bridgePath(instanceID)
	if err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

func (r *Root) logPath(instanceID model.InstanceID) (string, error) {
	dir, err := r.bridgePath(instanceID)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, LogFileName), nil
}

func (r *Root) bridgePath(instanceID model.InstanceID) (string, error) {
	if r.dir == "" {
		return "", fmt.Errorf("%w: bridge root", errMissingPath)
	}
	name := string(instanceID)
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name {
		return "", fmt.Errorf("%w %q", errBadInstance, instanceID)
	}
	return filepath.Join(r.dir, name), nil
}

func readFrom(path string, from model.LogOffset) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if from < 0 || int64(from) > info.Size() {
		return nil, fmt.Errorf("%s: %w %d. The log has %d bytes", path, errBadOffset, from, info.Size())
	}
	return io.ReadAll(io.NewSectionReader(file, int64(from), info.Size()-int64(from)))
}
