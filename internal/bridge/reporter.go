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

	backgroundTaskShell    = "shell"
	backgroundTaskSubagent = "subagent"

	endReasonClear  = "clear"
	endReasonResume = "resume"

	maxPromptHeadRunes  = 80
	maxMessageTailRunes = 200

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
	BackgroundTasks      []backgroundTask  `json:"background_tasks"`
	SessionCrons         []json.RawMessage `json:"session_crons"`
	Reason               string            `json:"reason"`
	AgentID              string            `json:"agent_id"`
}

// backgroundTask is one entry of "background_tasks" in a hook input.
type backgroundTask struct {
	Type string `json:"type"`
}

// Report reads one hook input of Claude Code and appends its event to
// the log. A hook without an event appends nothing. PostToolUse and
// PostToolBatch of the main agent have an event only right after a
// dialog of the session.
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
	event, hasEvent, hookErr := r.eventOfHook(input, model.EventHeader{Time: now, SessionID: input.SessionID})
	if hasEvent {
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
	var current model.SessionID
	for {
		end := bytes.IndexByte(text, lineSeparator)
		if end < 0 {
			break
		}
		event, err := decodeLine(text[:end])
		if err != nil {
			return "", fmt.Errorf("%s: line %q: %w", r.logPath, text[:end], err)
		}
		if started, isStart := event.(model.SessionStartedEvent); isStart {
			current = started.SessionID
		}
		text = text[end+1:]
	}
	if current == "" {
		return "", fmt.Errorf("%s: %w", r.logPath, errNoSession)
	}
	return current, nil
}

// Tie appends the "ticket" line of the session.
func (r *Reporter) Tie(session model.SessionID, ticket model.Ticket, now time.Time) error {
	return r.appendEvent(model.TicketTiedEvent{
		EventHeader: model.EventHeader{Time: now, SessionID: session},
		Ticket:      ticket,
	})
}

// Untie appends the "untie" line of the session.
func (r *Reporter) Untie(session model.SessionID, now time.Time) error {
	return r.appendEvent(model.TicketUntiedEvent{
		EventHeader: model.EventHeader{Time: now, SessionID: session},
	})
}

// SetPriority appends the "priority" line of the session.
func (r *Reporter) SetPriority(session model.SessionID, priority model.Priority, now time.Time) error {
	return r.appendEvent(model.PrioritySetEvent{
		EventHeader: model.EventHeader{Time: now, SessionID: session},
		Priority:    priority,
	})
}

func (r *Reporter) eventOfHook(input hookInput, header model.EventHeader) (model.SessionEvent, bool, error) {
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
		return model.DialogOpenedEvent{EventHeader: header, Tool: input.ToolName}, true, nil
	case hookPostToolUse, hookPostToolBatch:
		// TODO(design): the exact rule for a hook of a subagent after a dialog. Today such a hook writes no line.
		if input.AgentID != "" {
			return nil, false, nil
		}
		isAfterDialog, err := r.isAfterDialog(input.SessionID)
		if err != nil || !isAfterDialog {
			return nil, false, err
		}
		return model.WorkStartedEvent{EventHeader: header, SessionName: input.SessionTitle}, true, nil
	case hookStop, hookInterrupt:
		waitsFor, err := wakeSourcesOf(input)
		return model.TurnEndedEvent{
			EventHeader:    header,
			ResponseTail:   messageTail(input.LastAssistantMessage),
			WaitsFor:       waitsFor,
			TranscriptTail: transcriptTail(input.TranscriptPath, input.LastAssistantMessage),
		}, true, err
	case hookSessionEnd:
		if input.Reason == "" {
			return nil, false, fmt.Errorf("%w: no reason", errBadHookInput)
		}
		if input.Reason == endReasonClear || input.Reason == endReasonResume {
			return nil, false, nil
		}
		name, isMissing := readTranscript(input.TranscriptPath)
		return model.SessionEndedEvent{EventHeader: header, SessionName: name, HasNoTranscript: isMissing}, true, nil
	default:
		return nil, false, nil
	}
}

// wakeSourcesOf returns the wake sources of the known entries. An entry
// of an unknown type gives an error too.
func wakeSourcesOf(input hookInput) ([]model.WakeSource, error) {
	waitsFor := []model.WakeSource{}
	var unknownTypes []string
	for _, task := range input.BackgroundTasks {
		switch task.Type {
		case backgroundTaskShell:
			waitsFor = append(waitsFor, model.WakeSourceCommand)
		case backgroundTaskSubagent:
			waitsFor = append(waitsFor, model.WakeSourceAgent)
		default:
			unknownTypes = append(unknownTypes, task.Type)
		}
	}
	for range input.SessionCrons {
		waitsFor = append(waitsFor, model.WakeSourceWakeup)
	}
	if len(unknownTypes) > 0 {
		return waitsFor, fmt.Errorf("%w: background tasks of unknown types %q", errBadHookInput, unknownTypes)
	}
	return waitsFor, nil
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

// readTranscript returns the name of the session from its transcript.
// The name is the last rename. Without a rename it is the last generated
// title. The name is "" if the transcript has neither or cannot be read.
// The format of the transcript is internal to Claude Code, so a
// transcript that the bridge cannot read costs only the name.
//
// isMissing is true when no file exists at a given path. Claude Code
// writes no transcript for a session without content. An empty path or
// another read error reports a transcript, so the session stays in the
// model.
func readTranscript(transcriptPath string) (name string, isMissing bool) {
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

func messageTail(message string) string {
	return lastRunes(strings.TrimRightFunc(message, unicode.IsSpace), maxMessageTailRunes)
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

func (r *Reporter) isAfterDialog(session model.SessionID) (bool, error) {
	last, err := readLastLine(r.logPath)
	if err != nil || last == nil {
		return false, err
	}
	event, err := decodeLine(last)
	if err != nil {
		return false, fmt.Errorf("%s: last line %q: %w", r.logPath, last, err)
	}
	dialog, isDialog := event.(model.DialogOpenedEvent)
	return isDialog && dialog.SessionID == session, nil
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
