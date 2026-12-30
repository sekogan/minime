package bridge

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/sekogan/minime/internal/model"
)

const (
	hookSessionStart      = "SessionStart"
	hookUserPromptSubmit  = "UserPromptSubmit"
	hookPermissionRequest = "PermissionRequest"
	hookPostToolBatch     = "PostToolBatch"
	hookStop              = "Stop"
	hookInterrupt         = "Interrupt"
	hookSessionEnd        = "SessionEnd"

	startSourceCompact = "compact"

	endReasonClear  = "clear"
	endReasonResume = "resume"

	logFilePerm      = 0o644
	logFileOpenFlags = os.O_WRONLY | os.O_APPEND | os.O_CREATE

	transcriptCustomTitle = "custom-title"
	transcriptAITitle     = "ai-title"
)

var errBadHookInput = errors.New("bad hook input")

// Reporter writes the log of one instance. It runs in the container.
type Reporter struct {
	logPath string
}

// NewReporter returns the writer of the log at logPath.
func NewReporter(logPath string) *Reporter {
	return &Reporter{logPath: logPath}
}

// hookInput holds the fields of a Claude Code hook input that the bridge
// uses. Claude Code sends the input as one JSON object. Every hook input
// has "hook_event_name" and "session_id". The other fields depend on the
// hook.
type hookInput struct {
	HookEventName        string            `json:"hook_event_name"`
	SessionID            model.SessionID   `json:"session_id"`
	SessionTitle         string            `json:"session_title"`
	TranscriptPath       string            `json:"transcript_path"`
	Source               string            `json:"source"`
	Prompt               *string           `json:"prompt"`
	LastAssistantMessage string            `json:"last_assistant_message"`
	BackgroundTasks      []json.RawMessage `json:"background_tasks"`
	SessionCrons         []json.RawMessage `json:"session_crons"`
	Reason               string            `json:"reason"`
	AgentID              string            `json:"agent_id"`
}

// hookEffect is what one hook does to the state of the session and to the
// log.
type hookEffect struct {
	// change is nil if the line of the hook has no state.
	change func(*reporterState)
	// newEvent is nil if the hook reports nothing but the state. It then
	// writes a line only if the state changed.
	newEvent func(header model.EventHeader, previous model.PreviousSession) model.SessionEvent
	// isOfWindow is true if only the session in the window runs this hook.
	isOfWindow bool
}

// Report reads one hook input of Claude Code. It appends a line to the log
// if the hook has an event or changes the state of the session. A problem
// with the private file of the reporter is not an error. The state in the
// line can then be wrong.
func (r *Reporter) Report(hook io.Reader, now time.Time) error {
	if r.logPath == "" {
		return fmt.Errorf("%w: bridge log", errMissingPath)
	}
	var input hookInput
	err := json.NewDecoder(hook).Decode(&input)
	if err != nil {
		return fmt.Errorf("%w: %w", errBadHookInput, err)
	}
	if input.HookEventName == "" {
		return fmt.Errorf("%w: no hook_event_name", errBadHookInput)
	}
	if input.SessionID == "" {
		return fmt.Errorf("%w: no session_id in %s", errBadHookInput, input.HookEventName)
	}
	effect, err := effectOfHook(input)
	if err != nil {
		return fmt.Errorf("%s: %w", input.HookEventName, err)
	}
	if effect.change == nil && effect.newEvent == nil {
		return nil
	}
	return r.reportEffect(effect, model.EventHeader{Time: now, SessionID: input.SessionID})
}

func (r *Reporter) reportEffect(effect hookEffect, header model.EventHeader) error {
	log, err := r.openLog()
	if err != nil {
		return err
	}
	return errors.Join(r.writeEffect(log, effect, header), log.Close())
}

// writeEffect can leave a lock on the log. The caller must close the log to
// release it.
func (r *Reporter) writeEffect(log *os.File, effect hookEffect, header model.EventHeader) error {
	hasNewState := false
	var previous model.PreviousSession
	if effect.change != nil {
		_ = lockFile(log)
		stored, before, after := r.changeState(effect, header.SessionID)
		header.State, header.IsInTurn = after.sessionState(), after.isInTurn()
		hasNewState = before.sessionState() != after.sessionState()
		if stored.SessionID != header.SessionID {
			previous = stored.previousSession()
		}
	}
	switch {
	case effect.newEvent != nil:
		return writeEvent(log, effect.newEvent(header, previous))
	case hasNewState:
		return writeEvent(log, model.StateChangedEvent{EventHeader: header})
	default:
		return nil
	}
}

// changeState returns the state in the private file and the states before
// and after the effect. The stored state can be of another session.
// changeState also saves the state after the effect in the private file. It
// does not report a failed save. The caller should hold the lock on the log.
// Without the lock a change by another hook can get lost.
//
// A late hook of another session does not change the file. The states before
// and after such a hook come from this hook alone.
func (r *Reporter) changeState(effect hookEffect, sessionID model.SessionID) (stored, before, after reporterState) {
	dir := filepath.Dir(r.logPath)
	path := filepath.Join(dir, stateFileName)
	stored = readReporterState(path)
	before = stored
	if stored.SessionID != sessionID {
		before = newReporterState(sessionID)
	}
	after = before.clone()
	effect.change(&after)
	if effect.isOfWindow && stored.SessionID != sessionID {
		after.DialogAgentIDs = stored.backgroundDialogs()
	}
	if effect.isOfWindow || stored.SessionID == "" || stored.SessionID == sessionID {
		_ = after.write(path, filepath.Join(dir, temporaryStateFileName))
	}
	return stored, before, after
}

// LinkTicket appends the "link-ticket" line of the session.
func (r *Reporter) LinkTicket(sessionID model.SessionID, ticketID model.TicketID, now time.Time) error {
	return r.appendEvent(model.TicketLinkedEvent{
		EventHeader: model.EventHeader{Time: now, SessionID: sessionID},
		TicketID:    ticketID,
	})
}

// SyncTicket appends the "sync-ticket" line of the session. A ticket that
// is not complete is an error.
func (r *Reporter) SyncTicket(sessionID model.SessionID, ticket model.Ticket, now time.Time) error {
	return r.appendEvent(model.TicketSyncedEvent{
		EventHeader: model.EventHeader{Time: now, SessionID: sessionID},
		Ticket:      ticket,
	})
}

// AddSession appends the "add-session" line of the session. A request that
// is not valid is an error.
func (r *Reporter) AddSession(creatorID model.SessionID, request model.SessionRequest, now time.Time) error {
	return r.appendEvent(model.SessionRequestedEvent{
		EventHeader: model.EventHeader{Time: now, SessionID: creatorID},
		Request:     request,
	})
}

// GoToSession appends the "goto-session" line of the session.
func (r *Reporter) GoToSession(sessionID model.SessionID, ticketID model.TicketID, now time.Time) error {
	return r.appendEvent(model.GoToSessionRequestedEvent{
		EventHeader: model.EventHeader{Time: now, SessionID: sessionID},
		TicketID:    ticketID,
	})
}

// UnlinkTicket appends the "unlink-ticket" line of the session.
func (r *Reporter) UnlinkTicket(sessionID model.SessionID, now time.Time) error {
	return r.appendEvent(model.TicketUnlinkedEvent{
		EventHeader: model.EventHeader{Time: now, SessionID: sessionID},
	})
}

// SetPriority appends the "priority" line of the session.
func (r *Reporter) SetPriority(sessionID model.SessionID, priority model.Priority, now time.Time) error {
	return r.appendEvent(model.PrioritySetEvent{
		EventHeader: model.EventHeader{Time: now, SessionID: sessionID},
		Priority:    priority,
	})
}

// effectOfHook returns an empty effect for a hook that the bridge does not
// use.
func effectOfHook(input hookInput) (hookEffect, error) {
	switch input.HookEventName {
	case hookSessionStart:
		if input.Source == "" {
			return hookEffect{}, fmt.Errorf("%w: no source", errBadHookInput)
		}
		effect := hookEffect{change: (*reporterState).startSession, isOfWindow: true}
		if input.Source == startSourceCompact {
			effect = hookEffect{change: func(*reporterState) {}}
		}
		effect.newEvent = func(header model.EventHeader, previous model.PreviousSession) model.SessionEvent {
			return model.SessionStartedEvent{EventHeader: header, Source: model.StartSource(input.Source), SessionName: input.SessionTitle, Previous: previous}
		}
		return effect, nil
	case hookUserPromptSubmit:
		if input.Prompt == nil {
			return hookEffect{}, fmt.Errorf("%w: no prompt", errBadHookInput)
		}
		return hookEffect{
			change:     (*reporterState).startTurn,
			isOfWindow: true,
			newEvent: func(header model.EventHeader, _ model.PreviousSession) model.SessionEvent {
				return model.PromptSubmittedEvent{EventHeader: header, SessionName: input.SessionTitle, PromptHead: model.PromptHead(*input.Prompt)}
			},
		}, nil
	case hookPermissionRequest:
		return hookEffect{change: func(state *reporterState) { state.openDialog(input.AgentID) }}, nil
	case hookPostToolBatch:
		return hookEffect{change: func(state *reporterState) { state.closeDialogs(input.AgentID) }}, nil
	case hookStop, hookInterrupt:
		isWaiting := len(input.BackgroundTasks) > 0 || len(input.SessionCrons) > 0
		mainAgent := stateAtEndOfTurn(input.LastAssistantMessage, isWaiting)
		subagentIDs := runningSubagentIDs(input.BackgroundTasks)
		tail := transcriptTail(input.TranscriptPath, input.LastAssistantMessage)
		return hookEffect{
			change: func(state *reporterState) { state.endTurn(mainAgent, subagentIDs) },
			newEvent: func(header model.EventHeader, _ model.PreviousSession) model.SessionEvent {
				return model.TurnEndedEvent{EventHeader: header, TranscriptTail: tail}
			},
		}, nil
	case hookSessionEnd:
		if input.Reason == "" {
			return hookEffect{}, fmt.Errorf("%w: no reason", errBadHookInput)
		}
		name, transcriptMissing := readSessionName(input.TranscriptPath)
		if input.Reason == endReasonClear || input.Reason == endReasonResume {
			return hookEffect{change: func(state *reporterState) { state.leaveWindow(name, transcriptMissing) }}, nil
		}
		return hookEffect{newEvent: func(header model.EventHeader, _ model.PreviousSession) model.SessionEvent {
			return model.SessionEndedEvent{EventHeader: header, SessionName: name, HasNoTranscript: transcriptMissing}
		}}, nil
	default:
		return hookEffect{}, nil
	}
}

// transcriptEntry holds the fields of a transcript entry that the bridge
// uses. A transcript of Claude Code has one JSON object per line. Each
// rename of the session appends an entry with "type" set to
// "custom-title" and the new name in "customTitle". Claude Code also
// appends entries with "type" set to "ai-title" and a title that it
// generated in "aiTitle". It keeps appending them after a rename, with
// the generated title.
type transcriptEntry struct {
	Type        string `json:"type"`
	CustomTitle string `json:"customTitle"`
	AITitle     string `json:"aiTitle"`
}

// readSessionName returns the last rename of the session. Without a rename
// it returns the last generated title. The format of the transcript is
// internal to Claude Code. So a transcript that the bridge cannot read
// costs only the name.
//
// transcriptMissing is true only when no file exists at a given path.
// Claude Code writes no transcript for a session without content.
func readSessionName(transcriptPath string) (name string, transcriptMissing bool) {
	if transcriptPath == "" {
		return "", false
	}
	text, err := os.ReadFile(transcriptPath)
	if err != nil {
		return "", errors.Is(err, fs.ErrNotExist)
	}
	customTitle := ""
	aiTitle := ""
	for entryText := range bytes.Lines(text) {
		if !bytes.Contains(entryText, []byte(transcriptCustomTitle)) && !bytes.Contains(entryText, []byte(transcriptAITitle)) {
			continue
		}
		var entry transcriptEntry
		if json.Unmarshal(entryText, &entry) != nil {
			continue
		}
		switch entry.Type {
		case transcriptCustomTitle:
			customTitle = entry.CustomTitle
		case transcriptAITitle:
			aiTitle = entry.AITitle
		}
	}
	return cmp.Or(customTitle, aiTitle), false
}

func (r *Reporter) appendEvent(event model.SessionEvent) error {
	log, err := r.openLog()
	if err != nil {
		return err
	}
	return errors.Join(writeEvent(log, event), log.Close())
}

func (r *Reporter) openLog() (*os.File, error) {
	if r.logPath == "" {
		return nil, fmt.Errorf("%w: bridge log", errMissingPath)
	}
	return os.OpenFile(r.logPath, logFileOpenFlags, logFilePerm)
}

// writeEvent appends the event as one line. The line stays in one piece
// without a lock on the log.
func writeEvent(log io.Writer, event model.SessionEvent) error {
	text, err := encodeLine(event)
	if err != nil {
		return err
	}
	_, err = log.Write(text)
	return err
}

// lockFile waits for the lock. The lock ends when the file is closed.
func lockFile(file *os.File) error {
	for {
		err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}
