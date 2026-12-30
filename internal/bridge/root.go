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

const bridgeDirPerm = 0o700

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

// Events returns the events of the log from the offset on, and the offset
// after the last complete line. badLines holds one error for each line
// that is not a valid event. The error names the line. A log that cannot
// be read is an error and returns no events. The text of this error stays
// the same while the log grows and still cannot be read.
func (r *Root) Events(instanceID model.InstanceID, from model.LogOffset) (events []model.SessionEvent, badLines []error, next model.LogOffset, err error) {
	path, err := r.logPath(instanceID)
	if err != nil {
		return nil, nil, from, err
	}
	text, err := readFrom(path, from)
	if err != nil {
		return nil, nil, from, err
	}
	next = from
	for {
		end := bytes.IndexByte(text, lineSeparator)
		if end < 0 {
			return events, badLines, next, nil
		}
		event, err := decodeLine(text[:end])
		if err != nil {
			badLines = append(badLines, fmt.Errorf("%s: line at offset %d: %q: %w", path, next, text[:end], err))
		} else {
			events = append(events, event)
		}
		next += model.LogOffset(end + 1)
		text = text[end+1:]
	}
}

// Instances returns the instances that have a bridge directory, ordered by
// ID. A missing root holds none. An entry that is not a directory is an
// error.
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
// empty log and returns its path. An existing directory is an error.
func (r *Root) CreateBridge(instanceID model.InstanceID) (string, error) {
	dir, err := r.BridgeDir(instanceID)
	if err != nil {
		return "", err
	}
	err = os.MkdirAll(r.dir, bridgeDirPerm)
	if err != nil {
		return "", err
	}
	err = os.Mkdir(dir, bridgeDirPerm)
	if err != nil {
		return "", err
	}
	log, err := os.OpenFile(filepath.Join(dir, LogFileName), os.O_WRONLY|os.O_CREATE|os.O_EXCL, logFilePerm)
	if err != nil {
		return "", err
	}
	return dir, log.Close()
}

// RemoveBridge removes the bridge directory of the instance with all its
// content. A missing directory is not an error.
func (r *Root) RemoveBridge(instanceID model.InstanceID) error {
	dir, err := r.BridgeDir(instanceID)
	if err != nil {
		return err
	}
	return os.RemoveAll(dir)
}

func (r *Root) logPath(instanceID model.InstanceID) (string, error) {
	dir, err := r.BridgeDir(instanceID)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, LogFileName), nil
}

// BridgeDir returns the path of the bridge directory of the instance. The
// directory can be missing.
func (r *Root) BridgeDir(instanceID model.InstanceID) (string, error) {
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
		return nil, fmt.Errorf("%s: %w %d", path, errBadOffset, from)
	}
	return io.ReadAll(io.NewSectionReader(file, int64(from), info.Size()-int64(from)))
}
