package process

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSecondLockNamesTheOwnerUntilTheFirstEnds(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "lock")
	first, _, err := TryLock(path, "one with a long name")
	require.NoError(t, err)
	require.NotNil(t, first)

	second, owner, err := TryLock(path, "two")
	require.NoError(t, err)
	require.Nil(t, second)
	require.Equal(t, "one with a long name", owner)

	require.NoError(t, first.Unlock())
	second, _, err = TryLock(path, "two")
	require.NoError(t, err)
	require.NotNil(t, second)
	_, owner, err = TryLock(path, "three")
	require.NoError(t, err)
	require.Equal(t, "two", owner)
	require.NoError(t, second.Unlock())
}

func TestWaitReturnsWhenAKilledProcessEnds(t *testing.T) {
	t.Parallel()
	command := exec.Command("sleep", "100")
	require.NoError(t, command.Start())
	other, err := Find(command.Process.Pid)
	require.NoError(t, err)
	ended := make(chan error, 1)
	go func() { ended <- other.Wait(context.Background()) }()

	require.NoError(t, command.Process.Kill())
	require.NoError(t, <-ended)
	require.Error(t, command.Wait())
	_, err = Find(command.Process.Pid)
	require.ErrorIs(t, err, syscall.ESRCH)
}

func TestWaitReturnsWhenItsContextEnds(t *testing.T) {
	t.Parallel()
	self, err := Find(os.Getpid())
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan error, 1)
	go func() { ended <- self.Wait(ctx) }()
	cancel()
	require.NoError(t, <-ended)
}

func TestOnlyAnotherFileCountsAsAReplacedProgram(t *testing.T) {
	t.Parallel()
	programPath, err := os.Executable()
	require.NoError(t, err)
	isReplaced, err := IsReplaced(programPath)
	require.NoError(t, err)
	require.False(t, isReplaced)

	otherPath := filepath.Join(t.TempDir(), "program")
	_, err = IsReplaced(otherPath)
	require.ErrorIs(t, err, os.ErrNotExist)
	require.NoError(t, os.WriteFile(otherPath, nil, 0o700))
	isReplaced, err = IsReplaced(otherPath)
	require.NoError(t, err)
	require.True(t, isReplaced)
}
