// Package cli holds the command table of "mm" and connects all parts.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
)

var errUnknownCommand = errors.New("unknown command")

const (
	helpFlag         = "--help"
	shortHelpFlag    = "-h"
	helpPlumbingFlag = "--help-plumbing"
	versionFlag      = "--version"
)

// command is one entry of the command table.
type command struct {
	topic      string
	word       string
	arguments  string
	summary    string
	isPlumbing bool
	run        func(ctx context.Context, args []string) error
}

func (c command) name() string {
	return "mm " + c.topic + " " + c.word
}

var defaultCommand = commandKey{topic: "picker", word: "open"}

var commandTable = []command{
	{
		topic:   "picker",
		word:    "open",
		summary: "Pick a session or a ticket to work on",
		run:     runPickerOpen,
	},
	{
		topic:   "config",
		word:    "init",
		summary: "Create an example config file",
		run:     runConfigInit,
	},
	storeUpgradeCommand,
	{
		topic:     "session",
		word:      "link-ticket",
		arguments: "<ticket>",
		summary:   "Link the current session to a ticket",
		run:       runSessionLinkTicket,
	},
	{
		topic:   "session",
		word:    "unlink-ticket",
		summary: "Unlink the current session from its ticket",
		run:     runSessionUnlinkTicket,
	},
	{
		topic:     "session",
		word:      "goto",
		arguments: "--ticket <ticket>",
		summary:   "Go to another session",
		run:       runSessionGoTo,
	},
	{
		topic:     "session",
		word:      "priority",
		arguments: "<priority>",
		summary:   "Set the priority of the current session",
		run:       runSessionPriority,
	},
	{
		topic:      "session",
		word:       "add",
		arguments:  "<options>",
		summary:    "Request a new pending session",
		isPlumbing: true,
		run:        runSessionAdd,
	},
	{
		topic:      "ticket",
		word:       "sync",
		arguments:  "<ticket> <options>",
		summary:    "Add a ticket or update its data",
		isPlumbing: true,
		run:        runTicketSync,
	},
	{
		topic:      "picker",
		word:       "preview",
		arguments:  "[--show-removed-sessions] <width> <height> <id>",
		summary:    "Show the preview of a picker row",
		isPlumbing: true,
		run:        runPickerPreview,
	},
	{
		topic:      "picker",
		word:       "directories",
		arguments:  "(recent | all) [<ticket>]",
		summary:    "List directories for a new session",
		isPlumbing: true,
		run:        runPickerDirectories,
	},
	{
		topic:      "errors",
		word:       "show",
		summary:    "Show the errors of the sessions",
		isPlumbing: true,
		run:        runErrorsShow,
	},
	{
		topic:      "tmux",
		word:       "setup",
		summary:    "Set up tmux and start the background watcher",
		isPlumbing: true,
		run:        runTmuxSetup,
	},
	{
		topic:      "tmux",
		word:       "mark-seen",
		arguments:  "<instance>",
		summary:    "Mark the session in a window as seen",
		isPlumbing: true,
		run:        runTmuxMarkSeen,
	},
	{
		topic:      "tmux",
		word:       "status",
		arguments:  "[<instance>]",
		summary:    "Show the session counter for the status line",
		isPlumbing: true,
		run:        runTmuxStatus,
	},
	{
		topic:      "instance",
		word:       "run",
		arguments:  "[--env <name>=<value>]... <message> <command> [<args>]",
		summary:    "Run the start command of a session",
		isPlumbing: true,
		run:        runInstanceRun,
	},
	{
		topic:      "bridge",
		word:       "report",
		summary:    "Record a Claude Code hook event",
		isPlumbing: true,
		run:        runBridgeReport,
	},
	{
		topic:      "watcher",
		word:       "loop",
		summary:    "Run the background watcher",
		isPlumbing: true,
		run:        runWatcherLoop,
	},
	{
		topic:      "watcher",
		word:       "wake",
		summary:    "Wake up the background watcher",
		isPlumbing: true,
		run:        runWatcherWake,
	},
}

type commandKey struct {
	topic string
	word  string
}

// Main runs "mm" with the arguments of the process. It exits with status 1
// if the command fails.
func Main() {
	err := Run(context.Background(), os.Args[1:], os.Stdout)
	if err != nil {
		fmt.Fprintf(os.Stderr, "mm: %v\n", err)
		os.Exit(1)
	}
}

// Run runs one command of "mm". The arguments do not include the program
// name. The help and the version go to stdout.
func Run(ctx context.Context, args []string, stdout io.Writer) error {
	if len(args) == 1 {
		switch args[0] {
		case helpFlag, shortHelpFlag:
			return writeHelp(stdout, false)
		case helpPlumbingFlag:
			return writeHelp(stdout, true)
		case versionFlag:
			_, err := fmt.Fprintf(stdout, "minime %s\n", version)
			return err
		}
	}
	found, commandArgs, err := findCommand(args)
	if err != nil {
		return err
	}
	err = found.run(ctx, commandArgs)
	if err != nil {
		return fmt.Errorf("%s %s: %w", found.topic, found.word, err)
	}
	return nil
}

func findCommand(args []string) (command, []string, error) {
	key := defaultCommand
	var commandArgs []string
	if len(args) > 0 {
		if len(args) < 2 {
			return command{}, nil, unknownCommand(args)
		}
		key = commandKey{topic: args[0], word: args[1]}
		commandArgs = args[2:]
	}
	for _, candidate := range commandTable {
		if candidate.topic == key.topic && candidate.word == key.word {
			return candidate, commandArgs, nil
		}
	}
	return command{}, nil, unknownCommand(args)
}

func unknownCommand(args []string) error {
	return fmt.Errorf("%w %q. Run \"mm %s\" for the list of commands",
		errUnknownCommand, strings.Join(args, " "), helpFlag)
}

func writeHelp(stdout io.Writer, shouldShowPlumbing bool) error {
	lines := []string{
		"usage: mm [<topic> <word> [<args>]]",
		"",
		fmt.Sprintf("Without arguments, mm runs 'mm %s %s'.", defaultCommand.topic, defaultCommand.word),
		"",
		"Commands:",
	}
	lines = append(lines, commandLines(false)...)
	if shouldShowPlumbing {
		lines = append(lines, "", "Plumbing commands:")
		lines = append(lines, commandLines(true)...)
	}
	lines = append(lines,
		"",
		"Options:",
		fmt.Sprintf("  %s, %s\tShow this help", shortHelpFlag, helpFlag),
		fmt.Sprintf("  %s\tShow this help with the plumbing commands", helpPlumbingFlag),
		fmt.Sprintf("  %s\tShow the version", versionFlag),
	)
	table := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	for _, line := range lines {
		_, err := fmt.Fprintln(table, line)
		if err != nil {
			return err
		}
	}
	return table.Flush()
}

func commandLines(isPlumbing bool) []string {
	var lines []string
	for _, entry := range commandTable {
		if entry.isPlumbing != isPlumbing {
			continue
		}
		synopsis := entry.name()
		if entry.arguments != "" {
			synopsis += " " + entry.arguments
		}
		lines = append(lines, "  "+synopsis+"\t"+entry.summary)
	}
	return lines
}
