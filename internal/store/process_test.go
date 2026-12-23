package store

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

const (
	childMarker     = "minime-store-child"
	childAddsOne    = "add-one"
	childAddsMany   = "add-many"
	childTimeout    = time.Minute
	childArgCount   = 4
	processesAtOnce = 16
	killRounds      = 20
)

// TestMain runs the test binary as another user of the store when its
// first argument is the child marker. The next arguments are the action,
// the directory of the store and the prefix of the ticket IDs.
func TestMain(m *testing.M) {
	if len(os.Args) == childArgCount+1 && os.Args[1] == childMarker {
		err := runChild(os.Args[2], os.Args[3], os.Args[4])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func runChild(action, dir, prefix string) error {
	store, err := Open(context.Background(), dir)
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()
	if action == childAddsOne {
		return addTicket(store, prefix)
	}
	for number := 0; ; number++ {
		id := prefix + strconv.Itoa(number)
		err = addTicket(store, id)
		if err != nil {
			return err
		}
		_, err = fmt.Println(id)
		if err != nil {
			return err
		}
	}
}

func addTicket(store *Store, id string) error {
	return store.UpdateModel(context.Background(), func(m *model.Model) error {
		return m.AddTicket(model.Ticket{ID: model.TicketID(id), Kind: model.TicketKindBug})
	})
}

func childCommand(ctx context.Context, action, dir, prefix string) *exec.Cmd {
	return exec.CommandContext(ctx, os.Args[0], childMarker, action, dir, prefix)
}

func TestProcessesThatCreateTheStoreAtOnceLoseNoChange(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), childTimeout)
	defer cancel()
	dir := t.TempDir()
	errs := make(chan error, processesAtOnce)
	for number := range processesAtOnce {
		go func() {
			output, err := childCommand(ctx, childAddsOne, dir, "PROJ-"+strconv.Itoa(number)).CombinedOutput()
			if err != nil {
				err = fmt.Errorf("%w: %s", err, output)
			}
			errs <- err
		}()
	}
	for range processesAtOnce {
		require.NoError(t, <-errs)
	}

	require.Len(t, loadModel(t, newStore(t, dir)).Tickets(), processesAtOnce)
	requireNoPrivateDirectory(t, dir)
}

func TestKilledProcessLosesNoCommit(t *testing.T) {
	t.Parallel()
	for round := range killRounds {
		t.Run(strconv.Itoa(round), func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), childTimeout)
			defer cancel()
			dir := t.TempDir()
			child := childCommand(ctx, childAddsMany, dir, "PROJ-")
			output, err := child.StdoutPipe()
			require.NoError(t, err)
			require.NoError(t, child.Start())

			var committed []model.TicketID
			lines := bufio.NewScanner(output)
			for lines.Scan() {
				committed = append(committed, model.TicketID(lines.Text()))
				if len(committed) == 1 {
					time.AfterFunc(time.Duration(round)*3*time.Millisecond, func() { _ = child.Process.Kill() })
				}
			}
			require.Error(t, child.Wait())
			require.NoError(t, ctx.Err())
			require.NotEmpty(t, committed)

			loaded := loadModel(t, newStore(t, dir))
			for _, id := range committed {
				_, found := loaded.Ticket(id)
				require.True(t, found, "%q is committed", id)
			}
			require.NoError(t, addTicket(newStore(t, dir), "PROJ-after"))
		})
	}
}
