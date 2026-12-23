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
	"strings"
	"time"
	"unicode"

	"github.com/sekogan/minime/internal/model"
)

const (
	hookSessionStart      = "SessionStart"
	hookUserPromptSubmit  = "UserPromptSubmit"
	hookPermissionRequest = "PermissionRequest"
	hookPostToolUse       = "PostToolUse"
	hookPostToolBatch     = "PostToolBatch"
	hookStop              = "Stop"
	hookInterrupt         = "Interrupt"
	hookSessionEnd        = "SessionEnd"

	endReasonClear  = "clear"
	endReasonResume = "resume"

	maxPromptHeadRunes   = 80
	maxResponseTailRunes = 200

	lastLineReadSize   = 4096
	logFilePermissions = 0o644
	logFileOpenFlags   = os.O_WRONLY | os.O_APPEND | os.O_CREATE

	transcriptCustomTitle = "custom-title"
	transcriptAITitle     = "ai-title"
)

var (
	errBadHookInput = errors.New("bad hook input")
	errNoSession    = errors.New("no session has started in this instance")
)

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
	ToolName             string            `json:"tool_name"`
	LastAssistantMessage string            `json:"last_assistant_message"`
	BackgroundTasks      []json.RawMessage `json:"background_tasks"`
	SessionCrons         []json.RawMessage `json:"session_crons"`
	Reason               string            `json:"reason"`
	AgentID              string            `json:"agent_id"`
}

// Report reads one hook input of Claude Code and appends its event to
// the log. A hook without an event appends nothing. PostToolUse and
// PostToolBatch have an event only right after a dialog of the same
// session and the same agent. The event is "dialog-end". Claude Code runs
// PostToolBatch of a subagent after the user answers its dialog with a
// yes or a no.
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
	event, ok, hookErr := r.eventFromHook(input, model.EventHeader{Time: now, SessionID: input.SessionID})
	if ok {
		err = r.appendEvent(event)
		if err != nil {
			return err
		}
	}
	if hookErr != nil {
		return fmt.Errorf("%s: %w", input.HookEventName, hookErr)
	}
	return nil
}

// CurrentSession returns the session of the last "start" line of the
// log. That is the session that runs in the instance now. A log without
// a "start" line is an error.
func (r *Reporter) CurrentSession() (model.SessionID, error) {
	if r.logPath == "" {
		return "", fmt.Errorf("%w: bridge log", errMissingPath)
	}
	text, err := os.ReadFile(r.logPath)
	if err != nil {
		return "", err
	}
	var currentID model.SessionID
	for {
		end := bytes.IndexByte(text, lineSeparator)
		if end < 0 {
			break
		}
		event, err := decodeLine(text[:end])
		if err != nil {
			return "", fmt.Errorf("%s: line %q: %w", r.logPath, text[:end], err)
		}
		if started, ok := event.(model.SessionStartedEvent); ok {
			currentID = started.SessionID
		}
		text = text[end+1:]
	}
	if currentID == "" {
		return "", fmt.Errorf("%s: %w", r.logPath, errNoSession)
	}
	return currentID, nil
}

// Tie appends the "ticket" line of the session.
func (r *Reporter) Tie(sessionID model.SessionID, ticket model.Ticket, now time.Time) error {
	return r.appendEvent(model.TicketTiedEvent{
		EventHeader: model.EventHeader{Time: now, SessionID: sessionID},
		Ticket:      ticket,
	})
}

// Untie appends the "untie" line of the session.
func (r *Reporter) Untie(sessionID model.SessionID, now time.Time) error {
	return r.appendEvent(model.TicketUntiedEvent{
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

func (r *Reporter) eventFromHook(input hookInput, header model.EventHeader) (model.SessionEvent, bool, error) {
	switch input.HookEventName {
	case hookSessionStart:
		if input.Source == "" {
			return nil, false, fmt.Errorf("%w: no source", errBadHookInput)
		}
		return model.SessionStartedEvent{
			EventHeader: header,
			Source:      model.StartSource(input.Source),
			SessionName: input.SessionTitle,
		}, true, nil
	case hookUserPromptSubmit:
		if input.Prompt == nil {
			return nil, false, fmt.Errorf("%w: no prompt", errBadHookInput)
		}
		return model.WorkStartedEvent{
			EventHeader: header,
			SessionName: input.SessionTitle,
			PromptHead:  promptHead(*input.Prompt),
		}, true, nil
	case hookPermissionRequest:
		if input.ToolName == "" {
			return nil, false, fmt.Errorf("%w: no tool_name", errBadHookInput)
		}
		return model.DialogOpenedEvent{EventHeader: header, Tool: input.ToolName, AgentID: input.AgentID}, true, nil
	case hookPostToolUse, hookPostToolBatch:
		isAfterDialog, err := r.isAfterDialog(input.SessionID, input.AgentID)
		if err != nil || !isAfterDialog {
			return nil, false, err
		}
		return model.DialogClosedEvent{EventHeader: header, AgentID: input.AgentID}, true, nil
	case hookStop, hookInterrupt:
		return model.TurnEndedEvent{
			EventHeader:    header,
			ResponseTail:   responseTail(input.LastAssistantMessage),
			IsWaiting:      len(input.BackgroundTasks) > 0 || len(input.SessionCrons) > 0,
			TranscriptTail: transcriptTail(input.TranscriptPath, input.LastAssistantMessage),
		}, true, nil
	case hookSessionEnd:
		if input.Reason == "" {
			return nil, false, fmt.Errorf("%w: no reason", errBadHookInput)
		}
		if input.Reason == endReasonClear || input.Reason == endReasonResume {
			return nil, false, nil
		}
		name, transcriptMissing := readSessionName(input.TranscriptPath)
		return model.SessionEndedEvent{EventHeader: header, SessionName: name, HasNoTranscript: transcriptMissing}, true, nil
	default:
		return nil, false, nil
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

// readSessionName returns the name of the session from its transcript.
// The name is the last rename. Without a rename it is the last generated
// title. The name is "" if the transcript has neither or cannot be read.
// The format of the transcript is internal to Claude Code, so a
// transcript that the bridge cannot read costs only the name.
//
// transcriptMissing is true when no file exists at a given path. Claude Code
// writes no transcript for a session without content. An empty path or
// another read error reports a transcript, so the session stays in the
// model.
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

func promptHead(prompt string) string {
	for promptLine := range strings.Lines(prompt) {
		trimmed := strings.TrimSpace(promptLine)
		if trimmed != "" {
			return firstRunes(trimmed, maxPromptHeadRunes)
		}
	}
	return ""
}

func responseTail(message string) string {
	return lastRunes(strings.TrimRightFunc(message, unicode.IsSpace), maxResponseTailRunes)
}

func firstRunes(text string, count int) string {
	runes := []rune(text)
	if len(runes) <= count {
		return text
	}
	return string(runes[:count])
}

func lastRunes(text string, count int) string {
	runes := []rune(text)
	if len(runes) <= count {
		return text
	}
	return string(runes[len(runes)-count:])
}

func (r *Reporter) isAfterDialog(sessionID model.SessionID, agent string) (bool, error) {
	last, err := readLastLine(r.logPath)
	if err != nil || last == nil {
		return false, err
	}
	event, err := decodeLine(last)
	if err != nil {
		return false, fmt.Errorf("%s: last line %q: %w", r.logPath, last, err)
	}
	dialog, ok := event.(model.DialogOpenedEvent)
	return ok && dialog.SessionID == sessionID && dialog.AgentID == agent, nil
}

func (r *Reporter) appendEvent(event model.SessionEvent) error {
	if r.logPath == "" {
		return fmt.Errorf("%w: bridge log", errMissingPath)
	}
	text, err := encodeLine(event)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(r.logPath, logFileOpenFlags, logFilePermissions)
	if err != nil {
		return err
	}
	_, err = file.Write(text)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	return closeErr
}

// readLastLine returns the last complete line of the log without its
// newline. It returns nil if the log is missing or holds no complete line.
func readLastLine(path string) ([]byte, error) {
	file, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	var tail []byte
	for start := info.Size(); start > 0; {
		chunkStart := max(start-lastLineReadSize, 0)
		chunk := make([]byte, start-chunkStart)
		_, err = file.ReadAt(chunk, chunkStart)
		if err != nil {
			return nil, err
		}
		tail = append(chunk, tail...)
		start = chunkStart
		lastEnd := bytes.LastIndexByte(tail, lineSeparator)
		if lastEnd < 0 {
			continue
		}
		lastStart := bytes.LastIndexByte(tail[:lastEnd], lineSeparator)
		if lastStart >= 0 {
			return tail[lastStart+1 : lastEnd], nil
		}
		if start == 0 {
			return tail[:lastEnd], nil
		}
	}
	return nil, nil
}
