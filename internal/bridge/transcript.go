package bridge

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/sekogan/minime/internal/model"
)

const (
	maxTranscriptTailBytes = 4 * 1024
	maxTranscriptReadBytes = 1024 * 1024
	transcriptOriginHuman  = "human"
	transcriptBlockText    = "text"
)

// transcriptMessageEntry holds the fields of a transcript entry that the
// transcript tail uses. An entry with "type" set to "user" or "assistant"
// holds a message in "message". Its "content" is a string or a list of
// blocks. Only a block with "type" set to "text" holds text. The other
// blocks are tool calls, tool results, thinking and the like. Claude Code
// marks its own text in an entry of the user with "isMeta" or with an
// "origin" whose "kind" is not "human". It marks a summary of earlier
// messages with "isCompactSummary". An entry of a subagent has
// "isSidechain".
type transcriptMessageEntry struct {
	Type             string            `json:"type"`
	IsMeta           bool              `json:"isMeta"`
	IsSidechain      bool              `json:"isSidechain"`
	IsCompactSummary bool              `json:"isCompactSummary"`
	Origin           *transcriptOrigin `json:"origin"`
	Message          struct {
		Role    model.MessageRole `json:"role"`
		Content json.RawMessage   `json:"content"`
	} `json:"message"`
}

// transcriptOrigin is the "origin" of a transcript entry.
type transcriptOrigin struct {
	Kind string `json:"kind"`
}

// transcriptBlock is one block of the "content" of a transcript message.
type transcriptBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// transcriptTail returns the last messages of the transcript, oldest
// first. Their text is at most maxTranscriptTailBytes. The oldest message
// can miss its start. lastResponse is the last message of the agent as the
// hook got it. Claude Code may not have written it to the transcript yet.
// The tail ends with it unless lastResponse is blank. A transcript that the
// bridge cannot read costs only its messages.
func transcriptTail(transcriptPath, lastResponse string) []model.TranscriptMessage {
	messages := readTranscriptMessages(transcriptPath)
	if strings.TrimSpace(lastResponse) != "" && !endsWithResponse(messages, lastResponse) {
		messages = append(messages, model.TranscriptMessage{Role: model.MessageRoleAssistant, Text: lastResponse})
	}
	return cutToTailLimit(messages)
}

func endsWithResponse(messages []model.TranscriptMessage, response string) bool {
	if len(messages) == 0 {
		return false
	}
	last := messages[len(messages)-1]
	return last.Role == model.MessageRoleAssistant && strings.TrimSpace(last.Text) == strings.TrimSpace(response)
}

// readTranscriptMessages returns the last messages of the transcript,
// oldest first. It reads at most the last maxTranscriptReadBytes of the
// file and keeps only its complete lines. It stops when the messages
// hold maxTranscriptTailBytes of text.
func readTranscriptMessages(transcriptPath string) []model.TranscriptMessage {
	if transcriptPath == "" {
		return nil
	}
	file, err := os.Open(transcriptPath)
	if err != nil {
		return nil
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		return nil
	}
	windowStart := max(info.Size()-maxTranscriptReadBytes, 0)
	readStart := max(windowStart-1, 0)
	text := make([]byte, info.Size()-readStart)
	_, err = file.ReadAt(text, readStart)
	if err != nil {
		return nil
	}
	if windowStart > 0 {
		_, text, _ = bytes.Cut(text, []byte{lineSeparator})
	}
	var newestFirst []model.TranscriptMessage
	textBytes := 0
	for _, entryText := range slices.Backward(bytes.Split(text, []byte{lineSeparator})) {
		message, ok := messageFromEntry(entryText)
		if !ok {
			continue
		}
		newestFirst = append(newestFirst, message)
		textBytes += len(message.Text)
		if textBytes >= maxTranscriptTailBytes {
			break
		}
	}
	slices.Reverse(newestFirst)
	return newestFirst
}

func messageFromEntry(entryText []byte) (model.TranscriptMessage, bool) {
	var entry transcriptMessageEntry
	if json.Unmarshal(entryText, &entry) != nil {
		return model.TranscriptMessage{}, false
	}
	role := model.MessageRole(entry.Type)
	if !slices.Contains(model.MessageRoles, role) || entry.Message.Role != role {
		return model.TranscriptMessage{}, false
	}
	if entry.IsMeta || entry.IsSidechain || entry.IsCompactSummary {
		return model.TranscriptMessage{}, false
	}
	if entry.Origin != nil && entry.Origin.Kind != transcriptOriginHuman {
		return model.TranscriptMessage{}, false
	}
	text := textFromContent(entry.Message.Content)
	if strings.TrimSpace(text) == "" {
		return model.TranscriptMessage{}, false
	}
	return model.TranscriptMessage{Role: role, Text: text}, true
}

func textFromContent(content json.RawMessage) string {
	trimmed := bytes.TrimLeft(content, " \t\r\n")
	if len(trimmed) == 0 {
		return ""
	}
	switch trimmed[0] {
	case '"':
		var text string
		if json.Unmarshal(content, &text) != nil {
			return ""
		}
		return text
	case '[':
		var blocks []transcriptBlock
		if json.Unmarshal(content, &blocks) != nil {
			return ""
		}
		var texts []string
		for _, block := range blocks {
			if block.Type == transcriptBlockText {
				texts = append(texts, block.Text)
			}
		}
		return strings.Join(texts, "\n\n")
	default:
		return ""
	}
}

// cutToTailLimit returns the last messages whose text is at most
// maxTranscriptTailBytes. It cuts the oldest kept message from its start
// on a rune boundary.
func cutToTailLimit(messages []model.TranscriptMessage) []model.TranscriptMessage {
	left := maxTranscriptTailBytes
	for i, message := range slices.Backward(messages) {
		if len(message.Text) <= left {
			left -= len(message.Text)
			continue
		}
		start := len(message.Text) - left
		for start < len(message.Text) && !utf8.RuneStart(message.Text[start]) {
			start++
		}
		kept := messages[i+1:]
		if start == len(message.Text) {
			return kept
		}
		message.Text = message.Text[start:]
		return append([]model.TranscriptMessage{message}, kept...)
	}
	return messages
}
