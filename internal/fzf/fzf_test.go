package fzf

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

const (
	runMarker      = "minime-fzf-run"
	rowsMarker     = "minime-fzf-rows"
	previewMarker  = "minime-fzf-preview"
	dirsMarker     = "minime-fzf-directories"
	recentHeader   = "TEST-RECENT-HEADER"
	allHeader      = "TEST-ALL-HEADER"
	recentMode     = "test-recent"
	allMode        = "test-all"
	testSeparator  = "\t"
	testHeader     = "TEST-HEADER"
	ticketHeader   = "TEST-TICKET-HEADER"
	headerTail     = "TEST-HEADER-TAIL"
	headerID       = "id-header"
	alphaLabel     = "alpha 'label' {q} $(x)/"
	betaLabel      = "beta-label/"
	borderCorner   = "╭"
	borderLine     = "─"
	borderVertical = "│"
	widthMark      = "width="
	heightMark     = "height="
	menuHeight     = 30
	testPrompt     = "TEST-PROMPT-{q} > "
	previewPrefix  = "PREVIEW-OF-"
	resultFile     = "result.json"
	commandTimeout = 10 * time.Second
	waitTimeout    = 15 * time.Second
	waitInterval   = 20 * time.Millisecond
	testTicket     = model.TicketID("PROJ-7")
	menuWidth      = 160
	enterWords     = "TEST-ENTER-WORDS"
	escWords       = "TEST-ESC-WORDS"
	tabWords       = "TEST-TAB-WORDS"
)

// testKeys are the keys of every test menu. Ctrl-C has no hint.
var testKeys = []KeyHint{{Key: Enter, Words: enterWords}, {Key: Esc, Words: escWords}, {Key: Interrupt}}

// TestMain runs the test binary as a helper when its first argument is
// one of the markers. The helpers run fzf and print rows and previews.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case runMarker:
			os.Exit(runHelper(os.Args[2:]))
		case rowsMarker:
			os.Exit(printRows(os.Args[2:]))
		case previewMarker:
			os.Exit(printPreview(os.Args[2:]))
		case dirsMarker:
			os.Exit(printDirectories(os.Args[2:]))
		}
	}
	os.Exit(m.Run())
}

func testConfig(program string) Config {
	return Config{
		Commands: Commands{
			Rows:        []string{program, rowsMarker},
			Preview:     []string{program, previewMarker},
			Directories: []string{program, dirsMarker},
		},
		FieldSeparator: testSeparator,
	}
}

// runResult is the result of Run that the run helper records.
type runResult struct {
	Choice Choice
	Error  string
}

// directoryKeys are the keys of every test directory menu.
var directoryKeys = append([]KeyHint{{Key: Tab, Words: tabWords}}, testKeys...)

// runHelper takes the record directory, the kind of the menu, the mode of
// the directories, the ticket ID and the initial query. It writes the
// result of Run into the result file. The rename makes the file appear
// whole.
func runHelper(args []string) int {
	if len(args) != 5 {
		return 2
	}
	kind, err := strconv.Atoi(args[1])
	if err != nil {
		return 2
	}
	recordDirectory := args[0]
	menu := Menu{Kind: MenuKind(kind), Directories: DirectoryMode(args[2]), Ticket: model.TicketID(args[3]), Query: args[4]}
	program, err := os.Executable()
	if err != nil {
		return 1
	}
	var result runResult
	runner, err := New(testConfig(program))
	if err == nil {
		var header []string
		if menu.Kind == TicketList {
			header = []string{ticketHeader, headerTail, ""}
		}
		keys := testKeys
		if menu.Kind == DirectoryMenu {
			keys = directoryKeys
		}
		result.Choice, err = runner.Run(context.Background(), testPrompt, header, keys, menu)
	}
	if err != nil {
		result.Error = err.Error()
	}
	content, err := json.Marshal(result)
	if err != nil {
		return 1
	}
	path := filepath.Join(recordDirectory, resultFile)
	if os.WriteFile(path+".new", content, 0o600) != nil || os.Rename(path+".new", path) != nil {
		return 1
	}
	return 0
}

// printRows takes the width and an optional ticket ID. Each row ends
// with the width. The rows of the main list have a preview label. The
// header and the row of the ticket list have none. A width that is not
// a number is an error.
func printRows(args []string) int {
	if len(args) < 1 || len(args) > 2 {
		return 2
	}
	if _, err := strconv.Atoi(args[0]); err != nil {
		return 2
	}
	width := widthMark + args[0]
	rows := []string{
		"id-alpha" + testSeparator + alphaLabel + testSeparator + "alpha row " + width,
		"id-beta" + testSeparator + betaLabel + testSeparator + "beta row " + width,
	}
	if len(args) == 2 {
		rows = []string{"id-gamma" + testSeparator + testSeparator + "gamma row of " + args[1] + " " + width}
	}
	for _, row := range append([]string{headerID + testSeparator + testSeparator + testHeader}, rows...) {
		fmt.Println(row)
	}
	return 0
}

// printDirectories takes the mode and an optional ticket ID. recentMode
// prints three rows. The first is the longer one of the two that start
// with "recent". allMode prints three other rows. Each row names
// the ticket ID. Any other mode is an error.
func printDirectories(args []string) int {
	if len(args) < 1 || len(args) > 2 {
		return 2
	}
	ticket := "no-ticket"
	if len(args) == 2 {
		ticket = args[1]
	}
	var rows []string
	switch args[0] {
	case recentMode:
		rows = []string{recentHeader, "recent-longer-one", "recent-two", "show-all"}
	case allMode:
		rows = []string{allHeader, "all-one", "all-two", "all-three"}
	default:
		return 2
	}
	for i, row := range rows {
		id, text := "id-"+row, row+" of "+ticket
		if i == 0 {
			id, text = headerID, row
		}
		fmt.Println(id + testSeparator + testSeparator + text)
	}
	return 0
}

// printPreview takes the width, the height and the row ID. It prints the
// row ID, the width and the height. A width or a height that is not a
// number is an error.
func printPreview(args []string) int {
	if len(args) != 3 {
		return 2
	}
	for _, size := range args[:2] {
		if _, err := strconv.Atoi(size); err != nil {
			return 2
		}
	}
	fmt.Println(previewPrefix + args[2] + " " + widthMark + args[0] + " " + heightMark + args[1])
	return 0
}

type menu struct {
	t               *testing.T
	socket          string
	recordDirectory string
}

// openMenu runs Run in the pane of a private tmux server and waits until
// fzf shows its rows.
func openMenu(t *testing.T, shown Menu, shownText string) menu {
	t.Helper()
	for _, program := range []string{"tmux", fzfProgram} {
		_, err := exec.LookPath(program)
		require.NoError(t, err, "the tests need %s", program)
	}
	program, err := os.Executable()
	require.NoError(t, err)
	m := menu{t: t, socket: filepath.Join(t.TempDir(), "tmux"), recordDirectory: t.TempDir()}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
		defer cancel()
		_ = exec.CommandContext(ctx, "tmux", "-S", m.socket, "kill-server").Run()
	})
	m.tmux("-f", os.DevNull, "new-session", "-d", "-x", strconv.Itoa(menuWidth), "-y", strconv.Itoa(menuHeight),
		"env", "-u", "FZF_DEFAULT_OPTS", "-u", "FZF_DEFAULT_OPTS_FILE",
		program, runMarker, m.recordDirectory, strconv.Itoa(int(shown.Kind)), string(shown.Directories), string(shown.Ticket), shown.Query)
	m.waitForScreen(shownText)
	return m
}

func (m menu) tmux(args ...string) string {
	m.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	output, err := exec.CommandContext(ctx, "tmux", append([]string{"-S", m.socket}, args...)...).CombinedOutput()
	require.NoError(m.t, err, "tmux %q: %s", args, output)
	return string(output)
}

func (m menu) screen() string {
	m.t.Helper()
	return m.tmux("capture-pane", "-p")
}

// waitFor waits until the screen is as wanted. It fails with the
// description and the screen after waitTimeout.
func (m menu) waitFor(description string, isWanted func(screen string) bool) {
	m.t.Helper()
	deadline := time.Now().Add(waitTimeout)
	for time.Now().Before(deadline) {
		if isWanted(m.screen()) {
			return
		}
		time.Sleep(waitInterval)
	}
	require.FailNow(m.t, "the screen is not as wanted", "%s in\n%s", description, m.screen())
}

func (m menu) waitForScreen(text string) {
	m.t.Helper()
	m.waitFor(strconv.Quote(text), func(screen string) bool { return strings.Contains(screen, text) })
}

func (m menu) typeText(text string) {
	m.t.Helper()
	m.tmux("send-keys", "-l", text)
}

func (m menu) pressKey(key string) {
	m.t.Helper()
	m.tmux("send-keys", key)
}

// waitForChoice waits until Run returned. It fails on an error of Run
// and returns the choice.
func (m menu) waitForChoice() Choice {
	m.t.Helper()
	path := filepath.Join(m.recordDirectory, resultFile)
	deadline := time.Now().Add(waitTimeout)
	for time.Now().Before(deadline) {
		content, err := os.ReadFile(path)
		if err == nil {
			var result runResult
			require.NoError(m.t, json.Unmarshal(content, &result))
			require.Empty(m.t, result.Error)
			return result.Choice
		}
		require.ErrorIs(m.t, err, os.ErrNotExist)
		time.Sleep(waitInterval)
	}
	require.FailNow(m.t, "Run did not return", "screen:\n%s", m.screen())
	return Choice{}
}

func TestRowsShowTheirTextAndHideTheirID(t *testing.T) {
	t.Parallel()
	m := openMenu(t, Menu{Kind: MainList}, "beta row")
	m.waitForScreen(previewPrefix + "id-alpha")
	screen := m.screen()
	require.Contains(t, screen, "alpha row")
	require.Contains(t, screen, testHeader)
	require.Contains(t, screen, strings.TrimSpace(testPrompt), "fzf shows the prompt as it is")
	require.NotContains(t, screen, "id-beta")
	require.NotContains(t, screen, headerID)
	require.Less(t, strings.Index(screen, testHeader), strings.Index(screen, "alpha row"), "the header is above the rows")
	require.Less(t, strings.Index(screen, "alpha row"), strings.Index(screen, "beta row"), "the first row is on top")
	m.pressKey("Escape")
	require.Equal(t, Esc, m.waitForChoice().Key)
}

func TestPreviewLabelShowsTheHiddenLabelOfTheFocusedRow(t *testing.T) {
	t.Parallel()
	m := openMenu(t, Menu{Kind: MainList}, "beta row")
	m.waitForScreen(alphaLabel)
	require.Equal(t, 1, strings.Count(m.screen(), alphaLabel))
	require.Contains(t, m.screen(), borderCorner+" "+alphaLabel+" "+borderLine, "the label is padded at the left corner")
	require.NotContains(t, m.screen(), betaLabel, "the list hides the label")
	m.pressKey("Down")
	m.waitForScreen(betaLabel)
	require.NotContains(t, m.screen(), alphaLabel)
	m.pressKey("Escape")
	require.Equal(t, Esc, m.waitForChoice().Key)
}

func TestHeaderStaysWhileTheUserTypesAndCannotBeChosen(t *testing.T) {
	t.Parallel()
	m := openMenu(t, Menu{Kind: MainList}, "beta row")
	m.typeText("nothing matches")
	m.waitForScreen("0/2")
	require.Contains(t, m.screen(), testHeader, "typed text does not filter the header")
	m.pressKey("C-u")
	m.waitForScreen("2/2")
	m.pressKey("Down")
	m.waitForScreen(previewPrefix + "id-beta")
	for range 3 {
		m.pressKey("Up")
	}
	m.waitForScreen(previewPrefix + "id-alpha")
	require.NotContains(t, m.screen(), previewPrefix+headerID)
	m.pressKey("Enter")

	require.Equal(t, "id-alpha", m.waitForChoice().RowID)
}

// shownNumber returns the number that the screen shows right after the
// text. It returns false if the screen does not show the text.
func shownNumber(screen, text string) (int, bool) {
	match := regexp.MustCompile(regexp.QuoteMeta(text) + `(-?\d+)`).FindStringSubmatch(screen)
	if match == nil {
		return 0, false
	}
	number, err := strconv.Atoi(match[1])
	return number, err == nil
}

// requireShownNumber returns the number that the screen shows right
// after the text. It fails if the screen does not show the text.
func (m menu) requireShownNumber(screen, text string) int {
	m.t.Helper()
	number, isShown := shownNumber(screen, text)
	require.True(m.t, isShown, "%q in\n%s", text, screen)
	return number
}

func TestRowsAndPreviewGetTheSizeOfTheirTextAndRowsFollowAResize(t *testing.T) {
	t.Parallel()
	m := openMenu(t, Menu{Kind: MainList}, "beta row")
	m.waitForScreen(previewPrefix + "id-alpha")
	screen := m.screen()
	listWidth := m.requireShownNumber(screen, "alpha row "+widthMark)
	previewWidth := m.requireShownNumber(screen, previewPrefix+"id-alpha "+widthMark)
	require.Positive(t, listWidth)
	require.Positive(t, previewWidth)
	require.Less(t, listWidth+previewWidth, menuWidth)
	previewHeight := m.requireShownNumber(screen, heightMark)
	require.Positive(t, previewHeight)
	require.Less(t, previewHeight, menuHeight)

	m.tmux("resize-window", "-x", strconv.Itoa(menuWidth/2))
	m.waitFor("narrower rows after a resize", func(screen string) bool {
		width, isShown := shownNumber(screen, "alpha row "+widthMark)
		return isShown && width < listWidth
	})
	m.pressKey("Escape")
	require.Equal(t, Esc, m.waitForChoice().Key)
}

func TestEnterReturnsTheTypedTextAndTheRowID(t *testing.T) {
	t.Parallel()
	m := openMenu(t, Menu{Kind: MainList}, "beta row")
	m.typeText("beta")
	m.waitForScreen(previewPrefix + "id-beta")
	m.pressKey("Enter")

	require.Equal(t, Choice{Key: Enter, Query: "beta", RowID: "id-beta"}, m.waitForChoice())
}

func TestEnterWithoutAMatchingRowReturnsAnEmptyRowID(t *testing.T) {
	t.Parallel()
	m := openMenu(t, Menu{Kind: MainList}, "beta row")
	m.typeText("PROJ-1 'x")
	m.waitForScreen("0/2")
	m.pressKey("Enter")

	require.Equal(t, Choice{Key: Enter, Query: "PROJ-1 'x", RowID: ""}, m.waitForChoice())
}

func TestRowsKeepTheirOrderWhileTheUserTypes(t *testing.T) {
	t.Parallel()
	m := openMenu(t, Menu{Kind: MainList}, "beta row")
	m.typeText("row")
	m.waitForScreen("2/2")
	m.pressKey("Enter")

	require.Equal(t, "id-alpha", m.waitForChoice().RowID, "fzf would put the shorter row first if it sorted")
}

func TestEscReturnsEscWithAndWithoutAMatchingRow(t *testing.T) {
	t.Parallel()
	for _, typed := range []string{"", "nothing matches"} {
		t.Run(typed, func(t *testing.T) {
			t.Parallel()
			m := openMenu(t, Menu{Kind: MainList}, "beta row")
			if typed != "" {
				m.typeText(typed)
				m.waitForScreen("0/2")
			}
			m.pressKey("Escape")
			require.Equal(t, Esc, m.waitForChoice().Key)
		})
	}
}

func TestCtrlCReturnsInterrupt(t *testing.T) {
	t.Parallel()
	m := openMenu(t, Menu{Kind: MainList}, "beta row")
	m.pressKey("C-c")

	require.Equal(t, Interrupt, m.waitForChoice().Key)
}

// screenLines returns the lines of the screen without the trailing
// spaces.
func screenLines(screen string) []string {
	lines := strings.Split(screen, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " ")
	}
	return lines
}

func TestPromptLineShowsTheCountAndTheHeaderFollowsIt(t *testing.T) {
	t.Parallel()
	m := openMenu(t, Menu{Kind: MainList}, "beta row")
	m.waitForScreen("2/2")
	lines := screenLines(m.screen())
	require.Contains(t, lines[0], strings.TrimSpace(testPrompt), "%q", lines)
	require.Contains(t, lines[0], "2/2", "%q", lines)
	require.Contains(t, lines[1], testHeader, "no separator stands between the prompt and the header: %q", lines)
	m.pressKey("Escape")
	require.Equal(t, Esc, m.waitForChoice().Key)
}

// footerLine returns the last line of the screen that is not empty.
func footerLine(screen string) string {
	lines := screenLines(screen)
	for i := len(lines) - 1; i >= 0; i-- {
		if lines[i] != "" {
			return lines[i]
		}
	}
	return ""
}

func TestFooterShowsTheHintOfEachKeyWithWordsInOrder(t *testing.T) {
	t.Parallel()
	for _, shown := range []Menu{{Kind: MainList}, recentMenu(model.NoTicket)} {
		m := openMenu(t, shown, "TEST-")
		m.waitFor("the footer", func(screen string) bool {
			return strings.Contains(screen, enterWords)
		})
		footer := footerLine(m.screen())
		enter := strings.Index(footer, "Enter "+enterWords)
		esc := strings.Index(footer, "Esc "+escWords)
		require.GreaterOrEqual(t, enter, 0, "%q", footer)
		require.Greater(t, esc, enter, "%q", footer)
		require.NotContains(t, footer, "Ctrl-C", "a key without words has no hint")
		require.NotContains(t, m.screen(), borderLine+borderLine+borderLine+"\n", "the footer has no border")
		m.pressKey("C-c")
		require.Equal(t, Interrupt, m.waitForChoice().Key, "a key without words still works")
	}
}

func TestTicketListShowsTheRowsOfTheTicket(t *testing.T) {
	t.Parallel()
	m := openMenu(t, Menu{Kind: TicketList, Ticket: testTicket}, "gamma row of "+string(testTicket))
	require.NotContains(t, m.screen(), "alpha row")
	require.Contains(t, m.screen(), borderCorner+borderLine, "an empty label leaves no gap in the border")
	lines := screenLines(m.screen())
	require.Contains(t, lines[1], ticketHeader, "the header follows the prompt: %q", lines)
	require.Contains(t, lines[2], headerTail, "%q", lines)
	require.Empty(t, strings.TrimSpace(strings.Split(lines[3], borderVertical)[0]), "the empty last line is blank: %q", lines)
	require.Contains(t, lines[4], testHeader, "the column names follow the header: %q", lines)
	m.pressKey("Up")
	m.pressKey("Enter")

	require.Equal(t, "id-gamma", m.waitForChoice().RowID)
}

func recentMenu(ticket model.TicketID) Menu {
	return Menu{Kind: DirectoryMenu, Ticket: ticket, Directories: recentMode}
}

func TestDirectoryMenuShowsTheRowsOfItsMode(t *testing.T) {
	t.Parallel()
	m := openMenu(t, recentMenu(testTicket), "show-all of "+string(testTicket))
	screen := m.screen()
	require.Contains(t, screen, recentHeader)
	require.NotContains(t, screen, "all-one")
	require.NotContains(t, screen, previewPrefix, "the directory menu has no preview")
	require.NotContains(t, screen, borderCorner, "the directory menu has no preview")

	m = openMenu(t, Menu{Kind: DirectoryMenu, Ticket: testTicket, Directories: allMode}, "all-three of "+string(testTicket))
	screen = m.screen()
	require.Contains(t, screen, allHeader)
	require.NotContains(t, screen, "recent-two")
	m.typeText("two")
	m.waitForScreen("1/3")
	m.pressKey("Enter")

	require.Equal(t, Choice{Key: Enter, Query: "two", RowID: "id-all-two"}, m.waitForChoice())
}

func TestDirectoryMenuSortsTheRowsByTheMatch(t *testing.T) {
	t.Parallel()
	m := openMenu(t, recentMenu(model.NoTicket), "show-all of no-ticket")
	m.typeText("recent")
	m.waitForScreen("2/3")
	m.pressKey("Enter")

	require.Equal(t, "id-recent-two", m.waitForChoice().RowID, "the shorter row comes first on an equal match")
}

func TestDirectoryMenuReturnsTheTypedTextWithoutAMatchingRow(t *testing.T) {
	t.Parallel()
	m := openMenu(t, recentMenu(model.NoTicket), "show-all of no-ticket")
	m.typeText("~/new place")
	m.waitForScreen("0/3")
	m.pressKey("Enter")

	require.Equal(t, Choice{Key: Enter, Query: "~/new place", RowID: ""}, m.waitForChoice())
}

func TestTabEndsTheDirectoryMenuWithTheTypedText(t *testing.T) {
	t.Parallel()
	m := openMenu(t, recentMenu(model.NoTicket), "show-all of no-ticket")
	require.Contains(t, footerLine(m.screen()), "Tab "+tabWords)
	m.typeText("rec")
	m.waitForScreen("2/3")
	m.pressKey("Tab")

	require.Equal(t, Choice{Key: Tab, Query: "rec", RowID: "id-recent-two"}, m.waitForChoice())
}

func TestMenuStartsWithTheQuery(t *testing.T) {
	t.Parallel()
	shown := Menu{Kind: DirectoryMenu, Directories: allMode, Query: "two"}
	m := openMenu(t, shown, "all-two of no-ticket")
	m.waitForScreen("1/3")
	m.pressKey("Enter")

	require.Equal(t, Choice{Key: Enter, Query: "two", RowID: "id-all-two"}, m.waitForChoice())
}

func TestTabDoesNotEndAMenuWithoutIt(t *testing.T) {
	t.Parallel()
	m := openMenu(t, Menu{Kind: MainList}, "beta row")
	m.pressKey("Tab")
	m.typeText("beta")
	m.waitForScreen(previewPrefix + "id-beta")
	m.pressKey("Enter")

	require.Equal(t, Choice{Key: Enter, Query: "beta", RowID: "id-beta"}, m.waitForChoice())
}

func TestDirectoryMenuEndsOnEscAndCtrlC(t *testing.T) {
	t.Parallel()
	for key, wanted := range map[string]Key{"Escape": Esc, "C-c": Interrupt} {
		m := openMenu(t, recentMenu(model.NoTicket), "show-all of no-ticket")
		m.pressKey(key)
		require.Equal(t, wanted, m.waitForChoice().Key, key)
	}
}

func TestUnexpectedOutputIsAnError(t *testing.T) {
	t.Parallel()
	runner, err := New(testConfig("/bin/mm"))
	require.NoError(t, err)
	names, _, err := keyArguments(testKeys)
	require.NoError(t, err)
	for _, output := range []string{"", "query only\n", "query\nctrl-x\n", "query\n\nrow\n", "query\nenter\nrow\nmore\n"} {
		_, err := runner.parseOutput(output, testKeys, names)
		require.ErrorIs(t, err, errBadOutput, "%q", output)
	}
}

func TestArgumentsRejectABadMenu(t *testing.T) {
	t.Parallel()
	runner, err := New(testConfig("/bin/mm"))
	require.NoError(t, err)
	_, _, err = runner.arguments(testPrompt, nil, testKeys, Menu{Kind: TicketList})
	require.ErrorIs(t, err, model.ErrMissingInput)
	_, _, err = runner.arguments(testPrompt, nil, testKeys, Menu{Kind: TicketList, Ticket: "{q}"})
	require.ErrorIs(t, err, errBadCommand)
	_, _, err = runner.arguments(testPrompt, nil, testKeys, Menu{})
	require.ErrorIs(t, err, errBadMenu)
	_, _, err = runner.arguments(testPrompt, nil, testKeys, Menu{Kind: DirectoryMenu})
	require.ErrorIs(t, err, model.ErrMissingInput)
	_, _, err = runner.arguments(testPrompt, nil, testKeys, Menu{Kind: DirectoryMenu, Directories: "{q}"})
	require.ErrorIs(t, err, errBadCommand)
}

func TestArgumentsRejectABadKey(t *testing.T) {
	t.Parallel()
	runner, err := New(testConfig("/bin/mm"))
	require.NoError(t, err)
	_, _, err = runner.arguments(testPrompt, nil, []KeyHint{{Key: Enter, Words: "choose"}, {Key: Key(0), Words: "nothing"}}, Menu{Kind: MainList})
	require.ErrorIs(t, err, errUnknownKey)
}

func TestNewRejectsABadConfig(t *testing.T) {
	t.Parallel()
	good := testConfig("/bin/mm")
	_, err := New(good)
	require.NoError(t, err)

	for _, drop := range []func(*Commands){
		func(c *Commands) { c.Rows = nil },
		func(c *Commands) { c.Preview = nil },
		func(c *Commands) { c.Directories = nil },
	} {
		missing := good
		drop(&missing.Commands)
		_, err = New(missing)
		require.ErrorIs(t, err, model.ErrMissingInput)
	}

	braced := good
	braced.Commands.Rows = []string{"/bin/mm", "{q}"}
	_, err = New(braced)
	require.ErrorIs(t, err, errBadCommand)

	noSeparator := good
	noSeparator.FieldSeparator = ""
	_, err = New(noSeparator)
	require.ErrorIs(t, err, errBadSeparator)
}

func TestShellLineKeepsEachArgumentWhole(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	args := []string{"it's", "two words", `"$HOME"`, "a;b", ""}
	output, err := exec.CommandContext(ctx, "sh", "-c", "printf '[%s]' "+shellLine(args)).Output()
	require.NoError(t, err)
	require.Equal(t, `[it's][two words]["$HOME"][a;b][]`, string(output))
}
