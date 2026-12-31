package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func requireFieldError(t *testing.T, err error, field Field, problem Problem, name string) {
	t.Helper()
	var fieldError *FieldError
	require.ErrorAs(t, err, &fieldError, name)
	require.Equal(t, field, fieldError.Field, name)
	require.Equal(t, problem, fieldError.Problem, name)
	require.EqualError(t, fieldError, fieldError.Err.Error(), name)
}

func TestErrorOfARequestNamesTheFieldAndTheProblem(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		change  func(*SessionRequestedEvent)
		field   Field
		problem Problem
	}{
		"key":       {func(e *SessionRequestedEvent) { e.Request.Key = "" }, FieldKey, ProblemMissing},
		"directory": {func(e *SessionRequestedEvent) { e.Request.WorkDir = "a" }, FieldDirectory, ProblemRelative},
		"encoding":  {func(e *SessionRequestedEvent) { e.Request.WorkDir = "/\xff" }, FieldDirectory, ProblemEncoding},
		"prompt":    {func(e *SessionRequestedEvent) { e.Request.InitialPrompt = "\x1b" }, FieldPrompt, ProblemCharacter},
		"ticket ID": {func(e *SessionRequestedEvent) { e.Request.TicketID = " " }, FieldTicketID, ProblemMissing},
		"future":    {func(e *SessionRequestedEvent) { e.Time = at(100) }, FieldTime, ProblemTime},
		"1970":      {func(e *SessionRequestedEvent) { e.Time = time.Unix(0, 0) }, FieldTime, ProblemTime},
	} {
		event := SessionRequestedEvent{EventHeader: header(sessionA, 1), Request: validRequest()}
		test.change(&event)
		requireFieldError(t, CheckSessionRequest(event, []Session{newSession(sessionA, instanceA)}, at(1)), test.field, test.problem, name)
	}
}

func TestErrorOfATicketNamesTheFieldAndTheProblem(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		change  func(*Ticket)
		field   Field
		problem Problem
	}{
		"title":           {func(ticket *Ticket) { ticket.Title = " " }, FieldTitle, ProblemMissing},
		"kind":            {func(ticket *Ticket) { ticket.Kind = "" }, FieldKind, ProblemMissing},
		"unknown kind":    {func(ticket *Ticket) { ticket.Kind = "chore" }, FieldKind, ProblemUnknown},
		"priority":        {func(ticket *Ticket) { ticket.Priority = "urgent" }, FieldPriority, ProblemUnknown},
		"creation time":   {func(ticket *Ticket) { ticket.CreatedAt = time.Time{} }, FieldCreatedAt, ProblemMissing},
		"future update":   {func(ticket *Ticket) { ticket.UpdatedAt = at(1000) }, FieldUpdatedAt, ProblemTime},
		"future creation": {func(ticket *Ticket) { ticket.CreatedAt = at(1000) }, FieldCreatedAt, ProblemTime},
	} {
		m := newModelWithLiveSession(t, NoTicket)
		ticket := syncedTicket(1)
		test.change(&ticket)
		requireFieldError(t, m.Apply(instanceA, TicketSyncedEvent{EventHeader: header(sessionA, 1), Ticket: ticket}), test.field, test.problem, name)
	}
}
