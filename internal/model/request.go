package model

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// The limits of a session request, in bytes.
const (
	MaxSessionKeyBytes    = 200
	MaxInitialPromptBytes = 8 << 10
)

// promptCharacters are the invisible characters that a prompt can hold. Some
// scripts and emoji need the joiners U+200C and U+200D.
const promptCharacters = "\n\t\u200c\u200d"

// ErrInvalidRequest is the error for a session request with a bad field.
var ErrInvalidRequest = errors.New("invalid session request")

// SessionRequest describes a pending session that an agent asks for.
type SessionRequest struct {
	// Key names the session for its creators. A second request with the
	// same key adds no second session.
	Key string
	// WorkDir is an absolute path on the host.
	WorkDir       string
	InitialPrompt string
	// TicketID is NoTicket for a free session.
	TicketID TicketID
}

// Validate checks the fields without a look at the file system or the model.
// A missing field is an error that wraps ErrMissingInput. A bad ticket ID is
// the error of ParseTicketID. Any other bad field is an error that wraps
// ErrInvalidRequest. Each error is a FieldError.
func (r SessionRequest) Validate() error {
	if err := validateText(FieldKey, "key", r.Key, MaxSessionKeyBytes, ""); err != nil {
		return err
	}
	if isBlank(r.WorkDir) {
		return &FieldError{FieldDirectory, ProblemMissing, fmt.Errorf("%w: directory", ErrMissingInput)}
	}
	if !filepath.IsAbs(r.WorkDir) {
		return &FieldError{FieldDirectory, ProblemRelative, fmt.Errorf("%w: the directory %q is not an absolute path", ErrInvalidRequest, r.WorkDir)}
	}
	if !utf8.ValidString(r.WorkDir) {
		return &FieldError{FieldDirectory, ProblemEncoding, fmt.Errorf("%w: the directory %q is not valid UTF-8", ErrInvalidRequest, r.WorkDir)}
	}
	if err := validateText(FieldPrompt, "prompt", r.InitialPrompt, MaxInitialPromptBytes, promptCharacters); err != nil {
		return err
	}
	if r.TicketID == NoTicket {
		return nil
	}
	_, err := ParseTicketID(string(r.TicketID))
	return err
}

// validateText accepts an invisible character only if allowedCharacters
// holds it.
func validateText(field Field, name, text string, maxBytes int, allowedCharacters string) error {
	isForbidden := func(r rune) bool { return isInvisible(r) && !strings.ContainsRune(allowedCharacters, r) }
	switch {
	case isBlank(text):
		return &FieldError{field, ProblemMissing, fmt.Errorf("%w: %s", ErrMissingInput, name)}
	case len(text) > maxBytes:
		return &FieldError{field, ProblemTooLong, fmt.Errorf("%w: the %s has %d bytes, at most %d are allowed", ErrInvalidRequest, name, len(text), maxBytes)}
	case !utf8.ValidString(text):
		return &FieldError{field, ProblemEncoding, fmt.Errorf("%w: the %s is not valid UTF-8", ErrInvalidRequest, name)}
	case strings.ContainsFunc(text, isForbidden):
		return &FieldError{field, ProblemCharacter, fmt.Errorf("%w: the %s holds a control or invisible character", ErrInvalidRequest, name)}
	}
	return nil
}

// CheckSessionRequest checks everything about the event that needs only the
// model. sessions must hold all sessions of the instance that owns the log.
// The creator must be one of them. The time of the event must pass
// ValidateReportedTime and must be after the start of 1970 in UTC. Each error
// wraps ErrInvalidEvent. A bad field is also a FieldError. Another creator is an
// error that wraps ErrForeignSession.
func CheckSessionRequest(event SessionRequestedEvent, sessions []Session, now time.Time) error {
	err := event.Request.Validate()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidEvent, err)
	}
	return checkRequester(event, sessions, now)
}

// checkRequester checks what every request of a session needs, as
// CheckSessionRequest describes it.
func checkRequester(event SessionEvent, sessions []Session, now time.Time) error {
	header := event.header()
	if header.State != "" {
		return fmt.Errorf("%w: a state in %T", ErrInvalidEvent, event)
	}
	err := ValidateReportedTime(header.Time, now)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidEvent, &FieldError{FieldTime, ProblemTime, err})
	}
	if header.Time.UnixMilli() <= 0 {
		beforeEpoch := fmt.Errorf("%w: the time %s is before 1970", ErrInvalidRequest, header.Time.Format(time.RFC3339Nano))
		return fmt.Errorf("%w: %w", ErrInvalidEvent, &FieldError{FieldTime, ProblemTime, beforeEpoch})
	}
	if _, found := findSession(sessions, header.SessionID); !found {
		return foreignSession(header.SessionID)
	}
	return nil
}

func foreignSession(sessionID SessionID) error {
	return fmt.Errorf("%w: session %q: %w", ErrInvalidEvent, sessionID, ErrForeignSession)
}
