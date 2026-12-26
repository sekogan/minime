// Package process holds what a background process needs from Linux. It has a
// lock file and a wait for the end of another process. It also replaces the
// running program.
package process

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	runningProgramPath = "/proc/self/exe"
	lockPerm           = 0o600
	pidfdNonblock      = syscall.O_NONBLOCK
	pidfdOpenCall      = 434
	pollIn             = 1
)

// Lock is a held lock file. The system releases it when the process ends or
// runs another program.
type Lock struct {
	file *os.File
}

// TryLock takes the lock file at path and writes the text owner into it. It
// creates a missing file. Nobody may delete the file, because a new file
// gives a second lock. If another process holds the lock, TryLock returns
// nil and the text of that process. Until that process has written its text,
// the text is empty or that of an earlier owner.
func TryLock(path, owner string) (lock *Lock, currentOwner string, err error) {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, lockPerm)
	if err != nil {
		return nil, "", err
	}
	err = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		content, err := io.ReadAll(file)
		return nil, strings.TrimSpace(string(content)), errors.Join(err, file.Close())
	}
	if err != nil {
		return nil, "", errors.Join(fmt.Errorf("lock %s: %w", path, err), file.Close())
	}
	err = file.Truncate(0)
	if err == nil {
		_, err = file.WriteAt([]byte(owner+"\n"), 0)
	}
	if err != nil {
		return nil, "", errors.Join(err, file.Close())
	}
	return &Lock{file: file}, owner, nil
}

// Unlock releases the lock. The file stays.
func (l *Lock) Unlock() error {
	return errors.Join(syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN), l.file.Close())
}

// Touch sets the times of the file at path to now. A missing file is not an
// error.
func Touch(path string, now time.Time) error {
	err := os.Chtimes(path, now, now)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Other is another running process.
type Other struct {
	file *os.File
}

type pollFD struct {
	fd      int32
	events  int16
	revents int16
}

// Find returns the process with the ID. The error wraps syscall.ESRCH if it
// does not run.
func Find(pid int) (*Other, error) {
	fd, _, errno := syscall.Syscall(pidfdOpenCall, uintptr(pid), uintptr(pidfdNonblock), 0)
	if errno != 0 {
		return nil, fmt.Errorf("open process %d: %w", pid, errno)
	}
	return &Other{file: os.NewFile(fd, "pidfd")}, nil
}

// Wait returns nil when the process or the context ends.
func (o *Other) Wait(ctx context.Context) error {
	stop := context.AfterFunc(ctx, func() { _ = o.file.SetReadDeadline(time.Now()) })
	defer stop()
	conn, err := o.file.SyscallConn()
	if err != nil {
		return err
	}
	err = conn.Read(hasEnded)
	if ctx.Err() != nil {
		return nil
	}
	return err
}

func hasEnded(fd uintptr) bool {
	poll := pollFD{fd: int32(fd), events: pollIn}
	var noWait syscall.Timespec
	for {
		count, _, errno := syscall.Syscall6(syscall.SYS_PPOLL, uintptr(unsafe.Pointer(&poll)), 1, uintptr(unsafe.Pointer(&noWait)), 0, 0, 0)
		if errno != syscall.EINTR {
			return errno == 0 && count == 1
		}
	}
}

// IsReplaced reports whether the file at programPath is another file than
// the running program. A missing file is an error.
func IsReplaced(programPath string) (bool, error) {
	running, err := os.Stat(runningProgramPath)
	if err != nil {
		return false, err
	}
	installed, err := os.Stat(programPath)
	if err != nil {
		return false, err
	}
	return !os.SameFile(running, installed), nil
}

// Restart runs the program at programPath in place of this process, with
// the same arguments. It returns only on an error.
func Restart(programPath string) error {
	return fmt.Errorf("restart %s: %w", programPath, syscall.Exec(programPath, os.Args, os.Environ()))
}
