package picker

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	escape                 = '\x1b'
	bell                   = '\a'
	controlSequenceStart   = '['
	operatingCommandStart  = ']'
	stringTerminatorEnd    = '\\'
	controlSequenceLowest  = 0x40
	controlSequenceHighest = 0x7e
	ellipsis               = "…"
	// wholeText is the width of a text that is neither cut nor padded.
	wholeText = 0
)

// cleanLine returns the text as one line that cannot break a row or change
// the terminal.
func cleanLine(text string) string {
	var line strings.Builder
	for _, piece := range splitEscapes(text) {
		for _, r := range piece {
			switch {
			case unicode.IsSpace(r) || unicode.In(r, unicode.Zl, unicode.Zp):
				line.WriteRune(' ')
			case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			default:
				line.WriteRune(r)
			}
		}
	}
	return strings.TrimSpace(line.String())
}

// cleanText returns the text with its line breaks. Every line is clean
// as cleanLine makes it, except that it keeps its leading spaces.
func cleanText(text string) string {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i, line := range lines {
		indent := len(line) - len(strings.TrimLeft(line, " "))
		lines[i] = strings.Repeat(" ", indent) + cleanLine(line)
	}
	return strings.Join(lines, "\n")
}

// splitEscapes returns the parts of the text between escape sequences.
// An escape sequence is a control sequence, an operating system command
// or an escape with one more character. Invalid UTF-8 becomes U+FFFD.
func splitEscapes(text string) []string {
	text = strings.ToValidUTF8(text, string(utf8.RuneError))
	var pieces []string
	for {
		start := strings.IndexRune(text, escape)
		if start < 0 {
			return append(pieces, text)
		}
		pieces = append(pieces, text[:start])
		text = text[start+1:]
		if text == "" {
			return pieces
		}
		switch text[0] {
		case controlSequenceStart:
			end := strings.IndexFunc(text[1:], func(r rune) bool {
				return r >= controlSequenceLowest && r <= controlSequenceHighest
			})
			if end < 0 {
				return pieces
			}
			text = text[end+2:]
		case operatingCommandStart:
			text = afterOperatingCommand(text[1:])
		default:
			_, size := utf8.DecodeRuneInString(text)
			text = text[size:]
		}
	}
}

// afterOperatingCommand returns the text after the end of an operating
// system command. The command ends with a bell or with an escape and a
// backslash.
func afterOperatingCommand(text string) string {
	for i := 0; i < len(text); i++ {
		switch {
		case text[i] == bell:
			return text[i+1:]
		case text[i] == escape && i+1 < len(text) && text[i+1] == stringTerminatorEnd:
			return text[i+2:]
		}
	}
	return ""
}

func truncate(line string, width int) string {
	if utf8.RuneCountInString(line) <= width {
		return line
	}
	return string([]rune(line)[:width-1]) + ellipsis
}

func padding(line string, width int) string {
	return strings.Repeat(" ", max(width-utf8.RuneCountInString(line), 0))
}

func alignRight(text string, width int) string {
	return padding(text, width) + text
}

// fit cuts or pads the line to width characters. The width wholeText
// leaves it as it is.
func fit(line string, width int) string {
	if width == wholeText {
		return line
	}
	truncated := truncate(line, width)
	return truncated + padding(truncated, width)
}
