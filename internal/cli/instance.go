package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"
)

const (
	envFlag         = "env"
	plainCharacters = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_@%+=:,./-"
)

var errBadVariable = errors.New("expected <name>=<value>")

// The window of an instance runs this command. tmux scrolls the top row of
// a dead pane out of view. The blank line takes that row, so the message
// and the error of a failed command stay visible.
//
// The variables are arguments. So they are also there if tmux runs the command
// of the window again.
func runInstanceRun(_ context.Context, args []string) error {
	var variables [][2]string
	flags := flag.NewFlagSet("", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Func(envFlag, "", func(text string) error {
		name, value, ok := strings.Cut(text, "=")
		if !ok || name == "" {
			return errBadVariable
		}
		variables = append(variables, [2]string{name, value})
		return nil
	})
	err := flags.Parse(args)
	if err != nil {
		return fmt.Errorf("%w: %w", errBadFlag, err)
	}
	if flags.NArg() < 2 {
		return fmt.Errorf("%w: expected a message and a command, got %q", errWrongArgumentCount, args)
	}
	message, command := flags.Arg(0), flags.Args()[1:]
	_, err = fmt.Printf("\n%s\n%s\n", message, shellCommand(variables, command))
	if err != nil {
		return err
	}
	path, err := exec.LookPath(command[0])
	if err != nil {
		return err
	}
	for _, variable := range variables {
		err = os.Setenv(variable[0], variable[1])
		if err != nil {
			return err
		}
	}
	return syscall.Exec(path, command, os.Environ())
}

// shellCommand returns one line for bash that runs the command with the
// variables. The line holds only printable characters. A program such as "A=b"
// gets quotes, because bash would take it for a variable.
func shellCommand(variables [][2]string, command []string) string {
	var words []string
	for _, variable := range variables {
		words = append(words, variable[0]+"="+quoteForShell(variable[1]))
	}
	program := quoteForShell(command[0])
	if program == command[0] && strings.Contains(program, "=") {
		program = "'" + program + "'"
	}
	words = append(words, program)
	for _, argument := range command[1:] {
		words = append(words, quoteForShell(argument))
	}
	return strings.Join(words, " ")
}

func quoteForShell(text string) string {
	isUnprintable := func(r rune) bool { return !strconv.IsPrint(r) }
	switch {
	case text != "" && strings.Trim(text, plainCharacters) == "":
		return text
	case utf8.ValidString(text) && !strings.ContainsFunc(text, isUnprintable):
		return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'"
	}
	var quoted strings.Builder
	quoted.WriteString("$'")
	for len(text) > 0 {
		r, size := utf8.DecodeRuneInString(text)
		isInvalid := r == utf8.RuneError && size == 1
		switch {
		case r == '\n':
			quoted.WriteString(`\n`)
		case r == '\'' || r == '\\':
			quoted.WriteString(`\` + string(r))
		case isInvalid || isUnprintable(r):
			for _, character := range []byte(text[:size]) {
				fmt.Fprintf(&quoted, `\x%02x`, character)
			}
		default:
			quoted.WriteRune(r)
		}
		text = text[size:]
	}
	quoted.WriteString("'")
	return quoted.String()
}
