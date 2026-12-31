package model

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func validRequest() SessionRequest {
	return SessionRequest{Key: "PROJ-1 fix", WorkDir: workDirA, InitialPrompt: "fix it", TicketID: ticketA}
}

func TestSessionRequestAcceptsItsLimits(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*SessionRequest){
		"plain":              func(*SessionRequest) {},
		"no ticket":          func(r *SessionRequest) { r.TicketID = NoTicket },
		"longest key":        func(r *SessionRequest) { r.Key = strings.Repeat("k", MaxSessionKeyBytes) },
		"longest prompt":     func(r *SessionRequest) { r.InitialPrompt = strings.Repeat("p", MaxInitialPromptBytes) },
		"lines and tabs":     func(r *SessionRequest) { r.InitialPrompt = "\nfix\n\n\t# it\n" },
		"text of any script": func(r *SessionRequest) { r.Key, r.InitialPrompt = "почини", "修理 🙂" },
		"emoji sequences": func(r *SessionRequest) {
			r.InitialPrompt = "\U0001f469\u200d\U0001f4bb \u2764\ufe0f \U0001f44d\U0001f3fd \U0001f1eb\U0001f1f7"
		},
		"non-joiner":     func(r *SessionRequest) { r.InitialPrompt = "\u0645\u06cc\u200c\u062e\u0648\u0627\u0647\u0645" },
		"no-break space": func(r *SessionRequest) { r.Key, r.InitialPrompt = "fix\u00a0it", "fix\u00a0it" },
	} {
		request := validRequest()
		change(&request)
		require.NoError(t, request.Validate(), name)
	}
}

func TestSessionRequestRejectsABadField(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		change func(*SessionRequest)
		want   error
	}{
		"no key":                   {func(r *SessionRequest) { r.Key = "" }, ErrMissingInput},
		"blank key":                {func(r *SessionRequest) { r.Key = " " }, ErrMissingInput},
		"long key":                 {func(r *SessionRequest) { r.Key = strings.Repeat("k", MaxSessionKeyBytes+1) }, ErrInvalidRequest},
		"long key in bytes":        {func(r *SessionRequest) { r.Key = strings.Repeat("ё", MaxSessionKeyBytes/2+1) }, ErrInvalidRequest},
		"key with a newline":       {func(r *SessionRequest) { r.Key = "a\nb" }, ErrInvalidRequest},
		"key with a tab":           {func(r *SessionRequest) { r.Key = "a\tb" }, ErrInvalidRequest},
		"key with bad UTF-8":       {func(r *SessionRequest) { r.Key = "a\xff" }, ErrInvalidRequest},
		"no directory":             {func(r *SessionRequest) { r.WorkDir = "" }, ErrMissingInput},
		"relative directory":       {func(r *SessionRequest) { r.WorkDir = "work/a" }, ErrInvalidRequest},
		"home directory":           {func(r *SessionRequest) { r.WorkDir = "~/work" }, ErrInvalidRequest},
		"directory with bad UTF-8": {func(r *SessionRequest) { r.WorkDir = "/a\xff" }, ErrInvalidRequest},
		"no prompt":                {func(r *SessionRequest) { r.InitialPrompt = "" }, ErrMissingInput},
		"blank prompt":             {func(r *SessionRequest) { r.InitialPrompt = "\n\t " }, ErrMissingInput},
		"long prompt":              {func(r *SessionRequest) { r.InitialPrompt = strings.Repeat("p", MaxInitialPromptBytes+1) }, ErrInvalidRequest},
		"prompt with an escape":    {func(r *SessionRequest) { r.InitialPrompt = "\x1b[31mfix" }, ErrInvalidRequest},
		"prompt with a zero":       {func(r *SessionRequest) { r.InitialPrompt = "fix\x00it" }, ErrInvalidRequest},
		"prompt with a return":     {func(r *SessionRequest) { r.InitialPrompt = "fix\r\nit" }, ErrInvalidRequest},
		"prompt with hidden tags":  {func(r *SessionRequest) { r.InitialPrompt = "review\U000e0041\U000e0042" }, ErrInvalidRequest},
		"prompt with an override":  {func(r *SessionRequest) { r.InitialPrompt = "fix\u202eit" }, ErrInvalidRequest},
		"prompt with a zero width": {func(r *SessionRequest) { r.InitialPrompt = "fix\u200bit" }, ErrInvalidRequest},
		"prompt with a separator":  {func(r *SessionRequest) { r.InitialPrompt = "fix\u2028it" }, ErrInvalidRequest},
		"key with a hidden tag":    {func(r *SessionRequest) { r.Key = "fix\U000e0041" }, ErrInvalidRequest},
		"key with a joiner":        {func(r *SessionRequest) { r.Key = "a\u200db" }, ErrInvalidRequest},
		"prompt with bad UTF-8":    {func(r *SessionRequest) { r.InitialPrompt = "fix\xff" }, ErrInvalidRequest},
		"blank ticket ID":          {func(r *SessionRequest) { r.TicketID = " " }, ErrMissingInput},
		"ticket ID with an unseen": {func(r *SessionRequest) { r.TicketID = "PROJ\u200b-1" }, ErrInvalidTicketID},
	} {
		request := validRequest()
		test.change(&request)
		require.ErrorIs(t, request.Validate(), test.want, name)
		event := SessionRequestedEvent{EventHeader: header(sessionA, 1), Request: request}
		err := CheckSessionRequest(event, []Session{newSession(sessionA, instanceA)}, at(1))
		require.ErrorIs(t, err, ErrInvalidEvent, name)
		require.ErrorIs(t, err, test.want, name)
	}
}

func TestSessionRequestNeedsACreatorOfTheInstanceAndARealTime(t *testing.T) {
	t.Parallel()
	sessions := []Session{newSession(sessionA, instanceA), newSession(sessionB, instanceA)}
	for name, test := range map[string]struct {
		header EventHeader
		want   error
	}{
		"foreground creator": {header(sessionA, 1), nil},
		"other creator":      {header(sessionB, 1), nil},
		"small clock skew":   {header(sessionA, 6), nil},
		"foreign creator":    {header(sessionC, 1), ErrForeignSession},
		"no creator":         {header("", 1), ErrInvalidEvent},
		"with a state":       {headerWithState(StateReady, sessionA, 1), ErrInvalidEvent},
		"future":             {header(sessionA, 7), ErrFutureTime},
		"no time":            {EventHeader{SessionID: sessionA}, ErrInvalidRequest},
		"1970":               {EventHeader{SessionID: sessionA, Time: time.Unix(0, 0)}, ErrInvalidRequest},
	} {
		err := CheckSessionRequest(SessionRequestedEvent{EventHeader: test.header, Request: validRequest()}, sessions, at(1))
		if test.want == nil {
			require.NoError(t, err, name)
			continue
		}
		require.ErrorIs(t, err, ErrInvalidEvent, name)
		require.ErrorIs(t, err, test.want, name)
	}
}
