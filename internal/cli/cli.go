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
		summary: "Show the sessions or the tickets. Act on the chosen row.",
		run:     runPickerOpen,
	},
	{
		topic:   "config",
		word:    "init",
		summary: "Write an example config file. An existing file stays as it is.",
		run:     runConfigInit,
	},
	storeUpgradeCommand,
	{
		topic:   "watcher",
		word:    "install",
		summary: "Install a systemd user timer that runs the watchers every 5 minutes.",
		run:     runWatcherInstall,
	},
	{
		topic:   "watcher",
		word:    "uninstall",
		summary: "Remove the timer of the watchers.",
		run:     runWatcherUninstall,
	},
	{
		topic:     "session",
		word:      "link-ticket",
		arguments: "TICKET",
		summary:   "Link the current session to a ticket that minime holds. Works inside the container of an instance.",
		run:       runSessionLinkTicket,
	},
	{
		topic:   "session",
		word:    "unlink-ticket",
		summary: "Unlink the current session from its ticket. Works inside the container of an instance.",
		run:     runSessionUnlinkTicket,
	},
	{
		topic:     "session",
		word:      "priority",
		arguments: "PRIORITY",
		summary:   "Set the priority of the current session. Works inside the container of an instance.",
		run:       runSessionPriority,
	},
	{
		topic:      "session",
		word:       "add",
		arguments:  "FLAGS",
		summary:    "Request a pending session. The flag --directory is required. The first message is required too. --prompt TEXT gives it, or --prompt-file PATH names a file with it. The path \"-\" is the standard input. The flags --key and --ticket are optional. Works inside the container of an instance.",
		isPlumbing: true,
		run:        runSessionAdd,
	},
	{
		topic:      "ticket",
		word:       "sync",
		arguments:  "TICKET FLAGS",
		summary:    "Add the ticket to minime or update its data. The flags --title, --type, --kind, --created and --updated are required. The flag --priority is optional. Works inside the container of an instance.",
		isPlumbing: true,
		run:        runTicketSync,
	},
	{
		topic:      "picker",
		word:       "rows",
		arguments:  "WIDTH MODE [TICKET]",
		summary:    "Print the rows of the picker. MODE \"sessions\" prints the sessions. MODE \"tickets\" prints the tickets. TICKET prints the rows of one ticket in either mode. The tables fill WIDTH cells.",
		isPlumbing: true,
		run:        runPickerRows,
	},
	{
		topic:      "picker",
		word:       "preview",
		arguments:  "WIDTH HEIGHT ID",
		summary:    "Print the preview of one row. A table in it fills WIDTH cells. Window text fills at most HEIGHT lines.",
		isPlumbing: true,
		run:        runPickerPreview,
	},
	{
		topic:      "picker",
		word:       "directories",
		arguments:  "MODE [TICKET]",
		summary:    "Print the rows of the directory menu. MODE \"recent\" prints the recent directories, first those of TICKET. MODE \"all\" prints all directories under HOME.",
		isPlumbing: true,
		run:        runPickerDirectories,
	},
	{
		topic:      "tmux",
		word:       "setup",
		summary:    "Set the popup key, the chooser keys, the hooks and the status counter of tmux.",
		isPlumbing: true,
		run:        runTmuxSetup,
	},
	{
		topic:      "tmux",
		word:       "mark-seen",
		arguments:  "INSTANCE",
		summary:    "Record that the user sees the window of the instance now.",
		isPlumbing: true,
		run:        runTmuxMarkSeen,
	},
	{
		topic:      "tmux",
		word:       "status",
		arguments:  "[INSTANCE]",
		summary:    "Print the counter of the asking sessions and the unread ready sessions for the tmux status line. The counter leaves out the foreground session of the instance.",
		isPlumbing: true,
		run:        runTmuxStatus,
	},
	{
		topic:      "instance",
		word:       "run",
		arguments:  "MESSAGE COMMAND [ARGUMENTS]",
		summary:    "Print a blank line and the message. Then run the command in place of mm.",
		isPlumbing: true,
		run:        runInstanceRun,
	},
	{
		topic:      "bridge",
		word:       "report",
		arguments:  "DIRECTORY",
		summary:    "Read a Claude Code hook input. Append one line to the log of the bridge directory.",
		isPlumbing: true,
		run:        runBridgeReport,
	},
	{
		topic:      "bridge",
		word:       "check",
		summary:    "Print the instances that the next refresh has work for. Print nothing if there are none.",
		isPlumbing: true,
		run:        runBridgeCheck,
	},
	{
		topic:      "watcher",
		word:       "run",
		summary:    "Refresh the sessions, run the watchers and start the pending sessions. The timer calls it.",
		isPlumbing: true,
		run:        runWatcherRun,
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
		"Usage: mm [TOPIC WORD [ARGUMENTS]]",
		"",
		fmt.Sprintf("\"mm\" without arguments runs \"mm %s %s\".", defaultCommand.topic, defaultCommand.word),
		"",
		"Commands:",
	}
	lines = append(lines, commandLines(false)...)
	if shouldShowPlumbing {
		lines = append(lines, "", "Plumbing commands. Other programs call them:")
		lines = append(lines, commandLines(true)...)
	}
	lines = append(lines,
		"",
		"Options:",
		fmt.Sprintf("  %s, %s\tShow this help.", shortHelpFlag, helpFlag),
		fmt.Sprintf("  %s\tShow the help with the plumbing commands.", helpPlumbingFlag),
		fmt.Sprintf("  %s\tShow the version.", versionFlag),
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
