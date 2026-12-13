package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

// runInstanceRun prints a blank line and the message. Then it replaces
// "mm" with the command. The window of an instance runs it. tmux scrolls
// the top row of a dead pane out of view. The blank line takes that row,
// so the message and the error of a failed command stay visible.
func runInstanceRun(_ context.Context, args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("%w: want a message and a command, got %q", errWrongArgumentCount, args)
	}
	message, command := args[0], args[1:]
	path, err := exec.LookPath(command[0])
	if err != nil {
		return err
	}
	_, err = fmt.Printf("\n%s\n", message)
	if err != nil {
		return err
	}
	return syscall.Exec(path, command, os.Environ())
}
