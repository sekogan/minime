package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
	"github.com/sekogan/minime/internal/tmux"
)

func TestInstanceRunNeedsAMessageAndACommand(t *testing.T) {
	t.Parallel()
	for _, args := range [][]string{
		{"instance", "run"},
		{"instance", "run", "sh"},
	} {
		err := Run(context.Background(), args, &bytes.Buffer{})
		require.ErrorIs(t, err, errWrongArgumentCount, "%q", args)
		require.ErrorContains(t, err, "instance run")
	}
}

func TestInstanceRunFailsOnAMissingProgram(t *testing.T) {
	t.Parallel()
	err := Run(context.Background(), []string{"instance", "run", "message", "/nonexistent/program"}, &bytes.Buffer{})
	require.Error(t, err)
}

func TestMessageAndErrorOfAFailedInstanceCommandStayVisible(t *testing.T) {
	t.Parallel()
	server, socketPath, _ := startTmuxServer(t)
	programPath := buildProgram(t)
	ctx, cancel := context.WithTimeout(context.Background(), tmuxTimeout)
	defer cancel()
	instanceID := model.InstanceID("k3f9")
	err := server.OpenWindow(ctx, tmux.Window{
		InstanceID: instanceID,
		TicketID:   model.NoTicket,
		WorkDir:    t.TempDir(),
		Command: []string{programPath, "instance", "run", "mm: the window message",
			"sh", "-c", "echo 'the failed command printed this'; exit 3"},
	})
	require.NoError(t, err)

	var pane tmux.Pane
	require.Eventually(t, func() bool {
		var found bool
		pane, found, err = server.FindPane(ctx, instanceID)
		return err == nil && found && pane.IsDead
	}, tmuxTimeout, recordWaitPeriod)
	require.Equal(t, "3", strings.TrimSpace(runTmux(t, socketPath, "display-message", "-p", "-t", pane.ID, "#{pane_dead_status}")))
	visible := runTmux(t, socketPath, "capture-pane", "-p", "-t", pane.ID)
	require.Contains(t, visible, "mm: the window message")
	require.Contains(t, visible, "the failed command printed this")
}
