package model

import (
	"errors"
	"fmt"
)

// The errors of a line that names no usable event. UnknownEventError is another
// one.
var (
	// ErrDamagedLine means that the line does not have the format of the log.
	ErrDamagedLine = errors.New("damaged line")
	// ErrIncompleteLine means that the time, the session or the kind is missing.
	ErrIncompleteLine = errors.New("incomplete line")
	// ErrUnexpectedState means that the line has a state and must not have one.
	ErrUnexpectedState = errors.New("unexpected state")
)

// UnknownEventError is the error for a line of an unknown kind.
type UnknownEventError struct {
	// Name is the kind as the line names it.
	Name string
}

func (e *UnknownEventError) Error() string {
	return fmt.Sprintf("unknown event %q", e.Name)
}

// LogLine is one line of a bridge log.
type LogLine struct {
	// Event is never nil. If Err is set, it holds only what could be read and
	// must not be applied. Its ticket ID is then empty if it is not valid.
	Event SessionEvent
	// Err tells why the line is no valid event. It is nil for a valid one.
	Err error
	// RawText is the line without the line break. Nobody may change it. All lines
	// of one read can share their memory.
	RawText []byte
}

// SessionID returns the session that the line names. It is empty if the line
// names none or if it could not be read. The session can belong to another
// instance.
func (l LogLine) SessionID() SessionID {
	return l.Event.header().SessionID
}

// ValidEvents returns the events of the lines without an error.
func ValidEvents(lines []LogLine) []SessionEvent {
	var events []SessionEvent
	for _, line := range lines {
		if line.Err == nil {
			events = append(events, line.Event)
		}
	}
	return events
}
