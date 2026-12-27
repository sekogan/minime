package bridge

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"unicode"

	"github.com/sekogan/minime/internal/model"
)

const (
	stateFileName          = "reporter-state.json"
	temporaryStateFileName = stateFileName + ".new"
	stateFilePerm          = 0o644

	// mainAgentID stands for the main agent. Every other ID names a
	// subagent as Claude Code does.
	mainAgentID = ""

	taskTypeSubagent = "subagent"
	taskTypeShell    = "shell"
	taskTypeMonitor  = "monitor"
)

// reporterState is what the reporter remembers from one hook to the next.
// It is one JSON object in the file "reporter-state.json" of the bridge
// directory.
//
// The file is private to the reporter. Its format can change in any version.
// A lost or damaged file is not an error. The state in the log can then be
// wrong until the next prompt or turn end. An open dialog can be missing
// for longer. The next start line can miss the previous session. Example:
//
//	{"session":"2ab00538-…","main-agent":"waiting","dialogs":["a297f25adbc9bb043"]}
type reporterState struct {
	SessionID model.SessionID `json:"session"`
	// MainAgent is the state that the session has without an open dialog.
	MainAgent model.SessionState `json:"main-agent"`
	// DialogAgentIDs names each agent with an open dialog once.
	DialogAgentIDs []string `json:"dialogs"`
	// Left is nil while the session runs in the window.
	Left *leftSession `json:"left,omitempty"`
}

// leftSession is what the reporter knows about a session that left the
// window.
type leftSession struct {
	Name            string `json:"name"`
	HasNoTranscript bool   `json:"no-transcript"`
}

// newReporterState returns the state of a session that the reporter knows
// nothing about. It assumes that a turn of the main agent runs.
func newReporterState(sessionID model.SessionID) reporterState {
	return reporterState{SessionID: sessionID, MainAgent: model.StateWorking}
}

func (s *reporterState) clone() reporterState {
	next := *s
	next.DialogAgentIDs = slices.Clone(s.DialogAgentIDs)
	return next
}

func (s *reporterState) sessionState() model.SessionState {
	if len(s.DialogAgentIDs) > 0 {
		return model.StateAsking
	}
	return s.MainAgent
}

func (s *reporterState) isInTurn() bool {
	return s.MainAgent == model.StateWorking
}

func (s *reporterState) startSession() {
	s.MainAgent = model.StateReady
	s.DialogAgentIDs = nil
	s.Left = nil
}

func (s *reporterState) leaveWindow(name string, hasNoTranscript bool) {
	s.Left = &leftSession{Name: name, HasNoTranscript: hasNoTranscript}
}

// previousSession returns an empty value if the session did not leave the
// window.
func (s *reporterState) previousSession() model.PreviousSession {
	if s.Left == nil {
		return model.PreviousSession{}
	}
	return model.PreviousSession{ID: s.SessionID, Name: s.Left.Name, HasNoTranscript: s.Left.HasNoTranscript}
}

func (s *reporterState) startTurn() {
	s.MainAgent = model.StateWorking
	s.closeDialogs(mainAgentID)
	s.Left = nil
}

// endTurn closes the dialogs of the main agent and of each subagent that is
// not in runningSubagentIDs. runningSubagentIDs is nil if the running
// subagents are not known. The dialogs of all subagents then stay open.
func (s *reporterState) endTurn(mainAgent model.SessionState, runningSubagentIDs []string) {
	s.MainAgent = mainAgent
	s.closeDialogs(mainAgentID)
	if runningSubagentIDs == nil {
		return
	}
	s.DialogAgentIDs = slices.DeleteFunc(s.DialogAgentIDs, func(agentID string) bool {
		return !slices.Contains(runningSubagentIDs, agentID)
	})
}

// backgroundDialogs returns the subagents with an open dialog that go on if
// the window changes to another session. It returns nil if they may have
// stopped.
func (s *reporterState) backgroundDialogs() []string {
	// A normal turn end proves that these subagents run. It leaves the main
	// agent waiting or asking. An interrupt leaves it ready and can end a
	// subagent together with its dialog.
	if s.MainAgent != model.StateWaiting && s.MainAgent != model.StateAsking {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(s.DialogAgentIDs), func(id string) bool { return id == mainAgentID })
}

func (s *reporterState) openDialog(agentID string) {
	if !slices.Contains(s.DialogAgentIDs, agentID) {
		s.DialogAgentIDs = append(s.DialogAgentIDs, agentID)
	}
}

func (s *reporterState) closeDialogs(agentID string) {
	s.DialogAgentIDs = slices.DeleteFunc(s.DialogAgentIDs, func(id string) bool { return id == agentID })
}

func stateAtEndOfTurn(lastMessage string, isWaiting bool) model.SessionState {
	switch {
	case strings.HasSuffix(strings.TrimRightFunc(lastMessage, unicode.IsSpace), "?"):
		return model.StateAsking
	case isWaiting:
		return model.StateWaiting
	default:
		return model.StateReady
	}
}

// backgroundTask is an item of "background_tasks" in a hook input. For a
// subagent "id" is the "agent_id" of its hooks. A workflow has an item, but
// its agents have none. Other task types that are not known here can have
// agents too. Claude Code gives no task list for an interrupt.
type backgroundTask struct {
	ID   string `json:"id"`
	Type string `json:"type"`
}

// runningSubagentIDs returns nil if the tasks may not name every running
// subagent. An empty result that is not nil means that no subagent runs.
func runningSubagentIDs(tasks []json.RawMessage) []string {
	if tasks == nil {
		return nil
	}
	agentIDs := []string{}
	for _, text := range tasks {
		var task backgroundTask
		err := json.Unmarshal(text, &task)
		if err != nil || task.ID == "" {
			return nil
		}
		switch task.Type {
		case taskTypeSubagent:
			agentIDs = append(agentIDs, task.ID)
		case taskTypeShell, taskTypeMonitor:
		default:
			return nil
		}
	}
	return agentIDs
}

// readReporterState returns a state without a session if the file is
// missing or damaged.
func readReporterState(path string) reporterState {
	text, err := os.ReadFile(path)
	if err != nil {
		return reporterState{}
	}
	var state reporterState
	err = json.Unmarshal(text, &state)
	if err != nil || !slices.Contains(model.LiveStates, state.MainAgent) {
		return reporterState{}
	}
	return state
}

// write replaces the file at path. temporaryPath must be in the same
// directory.
func (s *reporterState) write(path, temporaryPath string) error {
	text, err := json.Marshal(s)
	if err != nil {
		return err
	}
	err = os.WriteFile(temporaryPath, text, stateFilePerm)
	if err != nil {
		return err
	}
	return os.Rename(temporaryPath, path)
}
