package store

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

const otherInstance model.InstanceID = "instance-0"

func liveSession(id model.SessionID, instanceID model.InstanceID) model.Session {
	return model.Session{ID: id, State: model.StateReady, StateSince: startTime, LastSeenAt: startTime, InstanceID: instanceID}
}

func TestInstancesAndSessionsChangeInEveryOrder(t *testing.T) {
	t.Parallel()
	models := map[string]*model.Model{
		"empty": newModel(t, nil, nil, nil),
		"foreground a": newModel(t, nil, []model.Instance{{ID: tiedInstance, ForegroundSessionID: "a"}},
			[]model.Session{liveSession("a", tiedInstance), liveSession("b", tiedInstance)}),
		"foreground b": newModel(t, nil, []model.Instance{{ID: tiedInstance, ForegroundSessionID: "b"}},
			[]model.Session{liveSession("a", tiedInstance), liveSession("b", tiedInstance)}),
		"no foreground": newModel(t, nil, []model.Instance{{ID: tiedInstance}}, []model.Session{liveSession("b", tiedInstance)}),
		"no session": newModel(t, nil, []model.Instance{{ID: tiedInstance, LogOffset: 7}},
			[]model.Session{{ID: "a", State: model.StateStopped, StateSince: startTime, LastSeenAt: startTime}}),
		"two instances": newModel(t, nil, []model.Instance{{ID: tiedInstance, ForegroundSessionID: "a"}, {ID: otherInstance, ForegroundSessionID: "b"}},
			[]model.Session{liveSession("a", tiedInstance), liveSession("b", otherInstance)}),
		"swapped": newModel(t, nil, []model.Instance{{ID: tiedInstance, ForegroundSessionID: "b"}, {ID: otherInstance, ForegroundSessionID: "a"}},
			[]model.Session{liveSession("a", otherInstance), liveSession("b", tiedInstance)}),
		"a took the place of b": newModel(t, nil, []model.Instance{{ID: otherInstance, ForegroundSessionID: "a"}},
			[]model.Session{liveSession("a", otherInstance), {ID: "b", State: model.StateStopped, StateSince: startTime, LastSeenAt: startTime}}),
	}
	for from, first := range models {
		for to, second := range models {
			t.Run(from+" to "+to, func(t *testing.T) {
				t.Parallel()
				store := newStore(t, t.TempDir())
				require.NoError(t, Create(context.Background(), store.dir, first))
				require.NoError(t, store.Update(context.Background(), func(m *model.Model) error {
					*m = *second
					return nil
				}))
				loaded := loadModel(t, store)
				require.Equal(t, second.Instances(), loaded.Instances())
				require.Equal(t, second.Sessions(), loaded.Sessions())
			})
		}
	}
}

func TestDatabaseRejectsAForegroundSessionOutsideTheInstance(t *testing.T) {
	t.Parallel()
	for name, query := range map[string]string{
		"unknown session":              "UPDATE instances SET foreground_session_id = 'x' WHERE id = 'instance-1'",
		"session elsewhere":            "UPDATE instances SET foreground_session_id = 'free-session' WHERE id = 'instance-1'",
		"foreground session stops":     "UPDATE sessions SET instance_id = NULL WHERE id = 'tied-session'",
		"foreground session is gone":   "DELETE FROM sessions WHERE id = 'tied-session'",
		"instance with a session goes": "UPDATE instances SET foreground_session_id = NULL; DELETE FROM instances",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			store := newStore(t, t.TempDir())
			require.NoError(t, store.Update(context.Background(), addTicketAndTwoSessions))
			db := openRaw(t, store)
			_, err := db.ExecContext(context.Background(), "BEGIN")
			require.NoError(t, err)
			_, err = db.ExecContext(context.Background(), query)
			require.ErrorContains(t, err, "FOREIGN KEY")
		})
	}
}
