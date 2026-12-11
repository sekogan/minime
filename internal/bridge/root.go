package bridge

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/sekogan/minime/internal/model"
)

// LogFileName is the name of the log in a bridge directory.
const LogFileName = "log"

var (
	errBadInstance = errors.New("bad instance ID")
	errBadOffset   = errors.New("bad log offset")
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
func (r *Root) Events(instance model.InstanceID, from model.LogOffset) ([]model.SessionEvent, model.LogOffset, error) {
	path, err := r.logPath(instance)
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

func (r *Root) logPath(instance model.InstanceID) (string, error) {
	if r.dir == "" {
		return "", fmt.Errorf("%w: bridge root", errMissingPath)
	}
	name := string(instance)
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name {
		return "", fmt.Errorf("%w %q", errBadInstance, instance)
	}
	return filepath.Join(r.dir, name, LogFileName), nil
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
