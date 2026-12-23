package bridge

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

func transcriptLine(t *testing.T, entry map[string]any) string {
	t.Helper()
	text, err := json.Marshal(entry)
	require.NoError(t, err)
	return string(text) + "\n"
}

func promptEntry(t *testing.T, text string) string {
	t.Helper()
	return transcriptLine(t, map[string]any{
		"type": "user", "origin": map[string]any{"kind": "human"},
		"message": map[string]any{"role": "user", "content": text},
	})
}

func responseEntry(t *testing.T, blocks ...map[string]any) string {
	t.Helper()
	return transcriptLine(t, map[string]any{
		"type": "assistant", "message": map[string]any{"role": "assistant", "content": blocks},
	})
}

func textBlock(text string) map[string]any {
	return map[string]any{"type": "text", "text": text}
}

func writeTranscript(t *testing.T, entries ...string) string {
	t.Helper()
	transcriptPath := filepath.Join(t.TempDir(), "transcript.jsonl")
	require.NoError(t, os.WriteFile(transcriptPath, []byte(strings.Join(entries, "")), 0o600))
	return transcriptPath
}

func reportTurnEnd(t *testing.T, transcriptPath, lastResponse string) (map[string]any, model.TurnEndedEvent) {
	t.Helper()
	var fields map[string]any
	require.NoError(t, json.Unmarshal(readHookInput(t, "stop-plain"), &fields))
	fields["transcript_path"] = transcriptPath
	fields["last_assistant_message"] = lastResponse
	input, err := json.Marshal(fields)
	require.NoError(t, err)
	log := newReportedLog(t)
	require.NoError(t, log.reporter.Report(bytes.NewReader(input), at(1)))
	line, event := log.onlyLine(t, eventTurnEnd)
	return line, event.(model.TurnEndedEvent)
}

func tailTextBytes(tail []model.TranscriptMessage) int {
	total := 0
	for _, message := range tail {
		total += len(message.Text)
	}
	return total
}

func TestTranscriptTailHoldsTheLastMessagesInOrder(t *testing.T) {
	t.Parallel()
	transcriptPath := writeTranscript(t,
		promptEntry(t, "fix the bug"),
		responseEntry(t, textBlock("Fixed.")),
		promptEntry(t, "commit it"),
		responseEntry(t, textBlock("Committed.")),
	)
	line, ended := reportTurnEnd(t, transcriptPath, "Committed.")
	require.Contains(t, line, "transcript-tail")
	require.Equal(t, []model.TranscriptMessage{
		{Role: model.MessageRoleUser, Text: "fix the bug"},
		{Role: model.MessageRoleAssistant, Text: "Fixed."},
		{Role: model.MessageRoleUser, Text: "commit it"},
		{Role: model.MessageRoleAssistant, Text: "Committed."},
	}, ended.TranscriptTail)
}

func TestTranscriptTailIsTheLimitOfTextAndKeepsTheEndOfTheOldestMessage(t *testing.T) {
	t.Parallel()
	var entries []string
	var texts []string
	for i := range 10 {
		text := strings.Repeat(string(rune('a'+i)), maxTranscriptTailBytes/3)
		texts = append(texts, text)
		entries = append(entries, responseEntry(t, textBlock(text)))
	}
	_, ended := reportTurnEnd(t, writeTranscript(t, entries...), texts[len(texts)-1])
	tail := ended.TranscriptTail
	require.Equal(t, maxTranscriptTailBytes, tailTextBytes(tail))
	require.Len(t, tail, 4)
	whole := []string{tail[1].Text, tail[2].Text, tail[3].Text}
	require.Equal(t, texts[len(texts)-3:], whole)
	require.Less(t, len(tail[0].Text), len(texts[6]))
	require.True(t, strings.HasSuffix(texts[6], tail[0].Text))
}

func TestTranscriptTailCutsOnARuneBoundary(t *testing.T) {
	t.Parallel()
	oldest := strings.Repeat("ё", maxTranscriptTailBytes)
	newest := "x" + strings.Repeat("ё", 100)
	_, ended := reportTurnEnd(t, writeTranscript(t, responseEntry(t, textBlock(oldest)), promptEntry(t, newest)), "")
	tail := ended.TranscriptTail
	require.Len(t, tail, 2)
	require.True(t, utf8.ValidString(tail[0].Text))
	require.True(t, strings.HasSuffix(oldest, tail[0].Text))
	require.Equal(t, newest, tail[1].Text)
	require.LessOrEqual(t, tailTextBytes(tail), maxTranscriptTailBytes)
	require.Greater(t, tailTextBytes(tail), maxTranscriptTailBytes-utf8.UTFMax)
}

func TestTranscriptTailHoldsOnlyPromptsAndTextOfResponses(t *testing.T) {
	t.Parallel()
	transcriptPath := writeTranscript(t,
		promptEntry(t, "first prompt"),
		responseEntry(t,
			map[string]any{"type": "thinking", "thinking": "hidden thought"},
			textBlock("visible reply"),
			map[string]any{"type": "tool_use", "name": "Bash", "input": map[string]any{"command": "make"}},
		),
		transcriptLine(t, map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": []any{
			map[string]any{"type": "tool_result", "content": "tool output"},
		}}}),
		transcriptLine(t, map[string]any{"type": "user", "isMeta": true, "message": map[string]any{"role": "user", "content": "meta text"}}),
		transcriptLine(t, map[string]any{
			"type": "user", "origin": map[string]any{"kind": "task-notification"},
			"message": map[string]any{"role": "user", "content": "<task-notification>done</task-notification>"},
		}),
		transcriptLine(t, map[string]any{"type": "user", "isCompactSummary": true, "message": map[string]any{"role": "user", "content": "summary"}}),
		transcriptLine(t, map[string]any{"type": "assistant", "isSidechain": true, "message": map[string]any{"role": "assistant", "content": "subagent"}}),
		transcriptLine(t, map[string]any{"type": "api-request-blob", "message": map[string]any{"role": "assistant", "content": "blob"}}),
		transcriptLine(t, map[string]any{"type": "system", "content": "system text"}),
		transcriptLine(t, map[string]any{"type": "ai-title", "aiTitle": "a title"}),
		responseEntry(t, textBlock("  \n")),
		"not JSON\n",
		responseEntry(t, textBlock("last reply")),
	)
	_, ended := reportTurnEnd(t, transcriptPath, "last reply")
	require.Equal(t, []model.TranscriptMessage{
		{Role: model.MessageRoleUser, Text: "first prompt"},
		{Role: model.MessageRoleAssistant, Text: "visible reply"},
		{Role: model.MessageRoleAssistant, Text: "last reply"},
	}, ended.TranscriptTail)
}

func TestTranscriptTailEndsWithTheLastResponseOfTheHook(t *testing.T) {
	t.Parallel()
	notWrittenPath := writeTranscript(t, responseEntry(t, textBlock("Done.")), promptEntry(t, "again"))
	_, ended := reportTurnEnd(t, notWrittenPath, "Done.")
	require.Equal(t, []model.TranscriptMessage{
		{Role: model.MessageRoleAssistant, Text: "Done."},
		{Role: model.MessageRoleUser, Text: "again"},
		{Role: model.MessageRoleAssistant, Text: "Done."},
	}, ended.TranscriptTail)

	writtenPath := writeTranscript(t, promptEntry(t, "go"), responseEntry(t, textBlock("Done.\n")))
	_, ended = reportTurnEnd(t, writtenPath, "Done.")
	require.Len(t, ended.TranscriptTail, 2)

	_, ended = reportTurnEnd(t, writtenPath, "")
	require.Len(t, ended.TranscriptTail, 2)
}

func TestTurnEndLineIsWrittenWithoutAReadableTranscript(t *testing.T) {
	t.Parallel()
	for name, transcriptPath := range map[string]string{
		"no path":      "",
		"missing file": filepath.Join(t.TempDir(), "missing.jsonl"),
		"directory":    t.TempDir(),
		"not JSON":     writeTranscript(t, "not JSON\n", "{\n"),
	} {
		line, ended := reportTurnEnd(t, transcriptPath, "Done.")
		require.Equal(t, "Done.", line["message"], name)
		require.Equal(t, []model.TranscriptMessage{{Role: model.MessageRoleAssistant, Text: "Done."}}, ended.TranscriptTail, name)

		line, ended = reportTurnEnd(t, transcriptPath, "")
		require.NotContains(t, line, "transcript-tail", name)
		require.Empty(t, ended.TranscriptTail, name)
	}
}

func TestTranscriptTailKeepsTheEndOfALongMessage(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("long ", 30*maxTranscriptTailBytes) + "end"
	_, ended := reportTurnEnd(t, writeTranscript(t, promptEntry(t, "first"), responseEntry(t, textBlock(long))), "")
	require.Len(t, ended.TranscriptTail, 1)
	require.True(t, strings.HasSuffix(long, ended.TranscriptTail[0].Text))
	require.Len(t, ended.TranscriptTail[0].Text, maxTranscriptTailBytes)
}

func toolResultEntry(t *testing.T, size int) string {
	t.Helper()
	return transcriptLine(t, map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "tool_result", "content": strings.Repeat("x", size)},
	}}})
}

func TestTranscriptTailKeepsALineThatStartsAtTheReadLimit(t *testing.T) {
	t.Parallel()
	atLimit := promptEntry(t, "at the read limit")
	rest := maxTranscriptReadBytes - len(atLimit)
	toolResult := toolResultEntry(t, rest-len(toolResultEntry(t, 0)))
	require.Len(t, atLimit+toolResult, maxTranscriptReadBytes)
	transcriptPath := writeTranscript(t, promptEntry(t, "beyond the limit"), atLimit, toolResult)
	_, ended := reportTurnEnd(t, transcriptPath, "")
	require.Equal(t, []model.TranscriptMessage{{Role: model.MessageRoleUser, Text: "at the read limit"}}, ended.TranscriptTail)
}

func TestTranscriptTailStopsAtTheReadLimit(t *testing.T) {
	t.Parallel()
	toolResult := toolResultEntry(t, maxTranscriptReadBytes)
	transcriptPath := writeTranscript(t, promptEntry(t, "beyond the limit"), toolResult, responseEntry(t, textBlock("within the limit")))
	_, ended := reportTurnEnd(t, transcriptPath, "")
	require.Equal(t, []model.TranscriptMessage{{Role: model.MessageRoleAssistant, Text: "within the limit"}}, ended.TranscriptTail)
}
