package track

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"unicode/utf8"

	"github.com/sekogan/minime/internal/model"
)

// maxNameBytes is the most bytes of a ticket ID, a path or another name in an
// error text. Two such names and the words around them fit into the text of a
// model.UserFacingError.
const (
	maxNameBytes = 200
	nameEllipsis = "…"
)

// reason is the part of an error text after the colon.
type reason struct {
	text string
	// hidesCause is true if the text does not tell the exact cause.
	hidesCause bool
}

var (
	invalidRequest = reason{"the request is not valid", true}
	invalidData    = reason{"the data is not valid", true}
	badTicketID    = reason{"the ticket ID is not valid", true}
	badPrompt      = reason{"the prompt has characters that are not allowed", true}
	unknownType    = reason{"the type is unknown", true}
)

type fieldProblem struct {
	field   model.Field
	problem model.Problem
}

var fieldReasons = map[fieldProblem]reason{
	{model.FieldDirectory, model.ProblemMissing}:  {"the directory is missing", false},
	{model.FieldDirectory, model.ProblemRelative}: {"the directory is not a full path", false},
	{model.FieldDirectory, model.ProblemEncoding}: {"the directory name is not valid", true},
	{model.FieldPrompt, model.ProblemMissing}:     {"the prompt is missing", false},
	{model.FieldPrompt, model.ProblemTooLong}:     {"the prompt is too long", true},
	{model.FieldPrompt, model.ProblemEncoding}:    badPrompt,
	{model.FieldPrompt, model.ProblemCharacter}:   badPrompt,
	{model.FieldTicketID, model.ProblemMissing}:   badTicketID,
	{model.FieldTicketID, model.ProblemCharacter}: badTicketID,
	{model.FieldTitle, model.ProblemMissing}:      {"the title is missing", false},
	{model.FieldType, model.ProblemMissing}:       {"the type is missing", false},
	{model.FieldKind, model.ProblemMissing}:       unknownType,
	{model.FieldKind, model.ProblemUnknown}:       unknownType,
	{model.FieldPriority, model.ProblemMissing}:   {"the priority is missing", false},
	{model.FieldPriority, model.ProblemUnknown}:   {"the priority is unknown", true},
	{model.FieldCreatedAt, model.ProblemMissing}:  {"the creation time is missing", false},
	{model.FieldCreatedAt, model.ProblemTime}:     {"the creation time is wrong", true},
	{model.FieldUpdatedAt, model.ProblemMissing}:  {"the update time is missing", false},
	{model.FieldUpdatedAt, model.ProblemTime}:     {"the update time is wrong", true},
	{model.FieldTime, model.ProblemTime}:          {"the time of the request is wrong", true},
}

// failureReasons holds the reasons that depend only on the error. The first
// match counts.
var failureReasons = []struct {
	err    error
	reason reason
}{
	{errEarlyRequest, reason{"the time of the request is wrong", true}},
	{errLateRequest, reason{"the request came too late", false}},
	{errHiddenSession, reason{"the asking session was not on the screen", false}},
	{errNoVisibility, reason{"tmux did not respond", true}},
	{errNoOtherSession, reason{"it has no other session", false}},
	{ErrPickerOpen, reason{"the picker was open", false}},
	{ErrErrorListOpen, reason{"the list of errors was open", false}},
	{errSessionGone, reason{"the session is gone", false}},
	{errFailedResume, reason{"the session did not start", true}},
	{ErrWindowGone, reason{"the window of the session is gone", false}},
	{errFailedSwitch, reason{"the terminal did not switch", true}},
	{ErrDirectoryNotAllowed, reason{"the directory is not allowed", true}},
	{errUnusableDirectory, reason{"the directory is not accessible", true}},
	{model.ErrDamagedLine, reason{"the data is damaged", true}},
	{model.ErrIncompleteLine, reason{"the data is not complete", true}},
	{model.ErrUnknownStartSource, reason{"Claude Code started it in an unknown way", true}},
	{model.ErrAlreadyExists, reason{"it exists already", true}},
	{model.ErrNotFound, reason{"the ticket is unknown", false}},
}

// failureText returns the text that tells the user why the event failed. cause
// is empty if the text already tells the exact cause. The event can be one of a
// bad line.
func failureText(event model.SessionEvent, err error) (text, cause string) {
	action, why := describeFailure(event, err)
	if why.hidesCause {
		cause = causeText(err)
	}
	return fmt.Sprintf("Cannot %s: %s", action, why.text), cause
}

func describeFailure(event model.SessionEvent, err error) (action string, why reason) {
	switch typed := event.(type) {
	case model.SessionRequestedEvent:
		return describeSessionRequest(typed.Request, err)
	case model.GoToSessionRequestedEvent:
		why = failureReason(err, invalidRequest)
		var missing *MissingDirectoryError
		if errors.As(err, &missing) {
			why.text = fmt.Sprintf("the directory %s does not exist", shortName(missing.Dir))
		}
		return ticketAction("go to", typed.TicketID), why
	case model.TicketLinkedEvent:
		return ticketAction("link to", typed.TicketID), failureReason(err, invalidRequest)
	case model.TicketUnlinkedEvent:
		return "unlink from the ticket", failureReason(err, invalidRequest)
	case model.TicketSyncedEvent:
		return ticketAction("sync", typed.Ticket.ID), failureReason(err, invalidRequest)
	case model.PrioritySetEvent:
		action = "set the priority"
		if errors.Is(err, model.ErrUnknownPriority) && !errors.Is(err, model.ErrForeignSession) {
			action += fmt.Sprintf(" to \"%s\"", shortName(string(typed.Priority)))
		}
		return action, failureReason(err, invalidRequest)
	case model.UnreadableEvent:
		return "read a request", failureReason(err, invalidData)
	case model.SessionStartedEvent:
		if errors.Is(err, model.ErrUnknownStartSource) || errors.Is(err, model.ErrAlreadyExists) {
			return "show a new session", failureReason(err, invalidData)
		}
	}
	return "update the state of the session", invalidData
}

func describeSessionRequest(request model.SessionRequest, err error) (action string, why reason) {
	action, why = "add a session", failureReason(err, invalidRequest)
	var field *model.FieldError
	isAboutDirectory := errors.Is(err, errUnusableDirectory) || errors.As(err, &field) && field.Field == model.FieldDirectory
	switch {
	case errors.Is(err, model.ErrForeignSession):
	case isAboutDirectory && strings.TrimSpace(request.WorkDir) != "":
		action += " in " + shortName(request.WorkDir)
	case errors.Is(err, model.ErrNotFound):
		why.text = fmt.Sprintf("ticket %s is unknown", shortName(string(request.TicketID)))
	}
	return action, why
}

// ticketAction names no ticket if its ID is not valid.
func ticketAction(verb string, ticketID model.TicketID) string {
	if ticketID == model.NoTicket {
		return verb + " a ticket"
	}
	return fmt.Sprintf("%s ticket %s", verb, shortName(string(ticketID)))
}

// failureReason returns the fallback for an error without a reason of its own.
func failureReason(err error, fallback reason) reason {
	if errors.Is(err, model.ErrForeignSession) {
		return reason{"the request names a session of another window", true}
	}
	var field *model.FieldError
	if errors.As(err, &field) {
		why, ok := fieldReasons[fieldProblem{field.Field, field.Problem}]
		if ok {
			return why
		}
		return fallback
	}
	var refused *model.RequestRefusedError
	if errors.As(err, &refused) {
		if refused.Limit.IsPerCreator {
			return reason{"this session has too many pending sessions", true}
		}
		return reason{"too many sessions are pending", true}
	}
	var unknown *model.UnknownEventError
	if errors.As(err, &unknown) {
		return reason{fmt.Sprintf("\"%s\" is unknown", shortName(unknown.Name)), false}
	}
	var missingDirectory *MissingDirectoryError
	if errors.As(err, &missingDirectory) {
		return reason{"the directory does not exist", false}
	}
	var missingProgram *MissingProgramError
	if errors.As(err, &missingProgram) {
		return reason{fmt.Sprintf("the program %s is missing", shortName(missingProgram.Program)), false}
	}
	for _, failure := range failureReasons {
		if errors.Is(err, failure.err) {
			return failure.reason
		}
	}
	return fallback
}

// causeText returns the exact cause for the user. It leaves out the path of a
// directory that cannot be used. The error text must name this path.
func causeText(err error) string {
	var pathError *fs.PathError
	if errors.Is(err, errUnusableDirectory) && errors.As(err, &pathError) {
		return fmt.Sprintf("%s: %v", pathError.Op, pathError.Err)
	}
	return err.Error()
}

// shortName cuts the middle out of a long name. So two names that differ only at
// the end stay different.
func shortName(name string) string {
	name = strings.ToValidUTF8(name, string(utf8.RuneError))
	if len(name) <= maxNameBytes {
		return name
	}
	half := (maxNameBytes - len(nameEllipsis)) / 2
	start, end := half, len(name)-half
	for !utf8.RuneStart(name[start]) {
		start--
	}
	for end < len(name) && !utf8.RuneStart(name[end]) {
		end++
	}
	return name[:start] + nameEllipsis + name[end:]
}
