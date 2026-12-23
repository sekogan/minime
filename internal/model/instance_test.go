package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInstanceLeavesTheModelWithItsLastSession(t *testing.T) {
	t.Parallel()
	for name, leave := range map[string]func(t *testing.T, m *Model){
		"end": func(t *testing.T, m *Model) {
			t.Helper()
			apply(t, m, instanceA, SessionEndedEvent{EventHeader: header(sessionA, 1)})
		},
		"end without a transcript": func(t *testing.T, m *Model) {
			t.Helper()
			apply(t, m, instanceA, SessionEndedEvent{EventHeader: header(sessionA, 1), HasNoTranscript: true})
		},
		"window is gone": func(_ *testing.T, m *Model) {
			m.StopSessionsNotIn(nil, at(1))
		},
		"resume in another instance": func(t *testing.T, m *Model) {
			t.Helper()
			require.NoError(t, m.StartSession(sessionB, workDirA, NoTicket, "", instanceB, at(1)))
			apply(t, m, instanceB, SessionStartedEvent{EventHeader: header(sessionA, 2), Source: StartSourceResume})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newModelWithLiveSession(t, NoTicket)
			m.AdvanceLog(instanceA, 42)
			leave(t, m)
			_, found := m.Instance(instanceA)
			require.False(t, found)
			requireInvariants(t, m)
		})
	}
}

func TestNewRejectsAnInvalidInstance(t *testing.T) {
	t.Parallel()
	live := Session{ID: sessionA, WorkDir: workDirA, State: StateReady, InstanceID: instanceA}
	for name, testCase := range map[string]struct {
		instances []Instance
		want      error
	}{
		"no ID":                        {instances: []Instance{{}}, want: ErrMissingInput},
		"duplicate":                    {instances: []Instance{{ID: instanceA}, {ID: instanceA}}, want: ErrDuplicateInstance},
		"unknown to the session":       {instances: []Instance{{ID: instanceB}}, want: ErrUnknownInstance},
		"unknown foreground":           {instances: []Instance{{ID: instanceA, ForegroundSessionID: sessionB}}, want: ErrInvalidInstance},
		"foreground is somewhere else": {instances: []Instance{{ID: instanceA}, {ID: instanceB, ForegroundSessionID: sessionA}}, want: ErrInvalidInstance},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := New(nil, testCase.instances, []Session{live})
			require.ErrorIs(t, err, testCase.want)
		})
	}
}
