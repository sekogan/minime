// Package notify reports changes in a directory of directories and of two
// files. It works on Linux only.
package notify

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
)

const (
	rootMask   = syscall.IN_CREATE | syscall.IN_MOVED_TO | syscall.IN_DELETE_SELF | syscall.IN_MOVE_SELF | syscall.IN_ONLYDIR
	dirMask    = syscall.IN_MODIFY | syscall.IN_ONLYDIR
	touchMask  = syscall.IN_ATTRIB
	editMask   = syscall.IN_CLOSE_WRITE | syscall.IN_MOVED_TO | syscall.IN_CREATE | syscall.IN_ONLYDIR
	rootPerm   = 0o700
	bufferSize = 16 * 1024
	maxLinks   = 40
)

// Config names what a Watcher watches. Every path is required.
type Config struct {
	// RootDir is a directory of directories. A write to a file in one of
	// them is a change. A new directory and a removal are no changes.
	RootDir string
	// TouchPath is an existing file. A change of its times is a change.
	TouchPath string
	// EditPath is a file that the user edits. A write is a change after the
	// writer closed the file. Another file in its place is a change too. A
	// removal is no change. The path can be a symbolic link. Then the same
	// holds for each link and for the file at the end.
	EditPath string
}

// Watcher reports the changes that its Config describes.
type Watcher struct {
	config  Config
	file    *os.File
	changes chan struct{}

	mutex     sync.Mutex
	fd        int
	isClosed  bool
	rootWatch int
	// editPaths holds the paths of the edited file and of its links by the
	// watch of their directory.
	editPaths map[int][]string
}

// New starts to watch. It creates a missing root directory. The caller
// closes the Watcher.
func New(config Config) (*Watcher, error) {
	fd, err := syscall.InotifyInit1(syscall.IN_CLOEXEC | syscall.IN_NONBLOCK)
	if err != nil {
		return nil, os.NewSyscallError("inotify_init1", err)
	}
	w := &Watcher{
		config:    config,
		file:      os.NewFile(uintptr(fd), "inotify"),
		changes:   make(chan struct{}, 1),
		fd:        fd,
		editPaths: map[int][]string{},
	}
	err = w.Rescan()
	if err != nil {
		return nil, errors.Join(err, w.Close())
	}
	go w.read()
	return w, nil
}

// Changes returns the channel that gets a value after a change. It also
// gets one if the Watcher failed to watch something new. Then Rescan
// returns the error. Values that the caller has not read yet are one value.
func (w *Watcher) Changes() <-chan struct{} {
	return w.changes
}

// Rescan watches what is not watched yet. It is needed after an error. It is
// also needed after a replacement of the touched file or of a directory of
// the edited file. The same holds for a directory above a watched one. Rescan
// creates a missing root directory.
func (w *Watcher) Rescan() error {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	if w.isClosed {
		return fs.ErrClosed
	}
	err := os.MkdirAll(w.config.RootDir, rootPerm)
	if err != nil {
		return err
	}
	w.rootWatch, err = w.add(w.config.RootDir, rootMask)
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(w.config.RootDir)
	if err != nil {
		return err
	}
	var errs []error
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		_, err = w.add(filepath.Join(w.config.RootDir, entry.Name()), dirMask)
		if !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	_, err = w.add(w.config.TouchPath, touchMask)
	return errors.Join(append(errs, err, w.addEditPath())...)
}

func (w *Watcher) addEditPath() error {
	clear(w.editPaths)
	path := w.config.EditPath
	for range maxLinks {
		dir, _ := filepath.Split(path)
		watch, err := w.add(dir, editMask)
		if err != nil {
			return err
		}
		w.editPaths[watch] = append(w.editPaths[watch], path)
		target, err := os.Readlink(path)
		if err != nil {
			return nil
		}
		if !filepath.IsAbs(target) {
			target = dir + target
		}
		path = target
	}
	return nil
}

// Close stops the Watcher. The channel of Changes stays open.
func (w *Watcher) Close() error {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	w.isClosed = true
	return w.file.Close()
}

func (w *Watcher) add(path string, mask uint32) (int, error) {
	watch, err := syscall.InotifyAddWatch(w.fd, path, mask)
	if err != nil {
		return 0, fmt.Errorf("watch %s: %w", path, err)
	}
	return watch, nil
}

func (w *Watcher) read() {
	buffer := make([]byte, bufferSize)
	for {
		count, err := w.file.Read(buffer)
		if err != nil {
			return
		}
		isChanged, needsRescan := w.inspect(buffer[:count])
		if needsRescan && w.Rescan() != nil {
			isChanged = true
		}
		if !isChanged {
			continue
		}
		select {
		case w.changes <- struct{}{}:
		default:
		}
	}
}

func (w *Watcher) inspect(events []byte) (isChanged, needsRescan bool) {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	for len(events) >= syscall.SizeofInotifyEvent {
		watch := int(int32(binary.NativeEndian.Uint32(events)))
		mask := binary.NativeEndian.Uint32(events[4:])
		nameEnd := syscall.SizeofInotifyEvent + int(binary.NativeEndian.Uint32(events[12:]))
		name := strings.TrimRight(string(events[syscall.SizeofInotifyEvent:nameEnd]), "\x00")
		events = events[nameEnd:]
		switch {
		case watch == w.rootWatch:
			needsRescan = true
		case mask&syscall.IN_Q_OVERFLOW != 0 || isEdit(w.editPaths[watch], name, mask):
			isChanged, needsRescan = true, true
		case mask&(syscall.IN_MODIFY|syscall.IN_ATTRIB) != 0:
			isChanged = true
		}
	}
	return isChanged, needsRescan
}

// isEdit reports whether the event is a change of one of the paths. A new
// file is no change yet, because its writer closes it later. A new link is a
// change.
func isEdit(paths []string, name string, mask uint32) bool {
	i := slices.IndexFunc(paths, func(path string) bool { return filepath.Base(path) == name })
	if i < 0 {
		return false
	}
	if mask&syscall.IN_CREATE == 0 {
		return true
	}
	info, err := os.Lstat(paths[i])
	return err == nil && info.Mode().Type() == fs.ModeSymlink
}
