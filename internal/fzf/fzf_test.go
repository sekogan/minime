package fzf

import (
	"context"
	"encoding/json"
	"errors"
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
	checkMarker    = "minime-fzf-check"
	recentHeader   = "TEST-RECENT-HEADER"
	allHeader      = "TEST-ALL-HEADER"
	recentMode     = "test-recent"
	allMode        = "test-all"
	slowMode       = "test-slow"
	listMode       = "test-view"
	modeMark       = "mode="
	testSeparator  = "\t"
	testHeader     = "TEST-HEADER"
	ticketHeader   = "TEST-TICKET-HEADER"
	headerTail     = "TEST-HEADER-TAIL"
	headerID       = "id-header"
	borderCorner   = "╭"
	borderLine     = "─"
	borderVertical = "│"
	widthMark      = "width="
	longRowEnd     = "TEST-ROW-END"
	heightMark     = "height="
	menuHeight     = 30
	testPrompt     = "TEST-PROMPT-{q} > "
	previewPrefix  = "PREVIEW-OF-"
	resultFileName = "result.json"
	commandTimeout = 10 * time.Second
	waitTimeout    = 15 * time.Second
	waitInterval   = 20 * time.Millisecond
	testTicket     = model.TicketID("PROJ-7")
	menuWidth      = 160
	enterWords     = "TEST-ENTER-WORDS"
	escWords       = "TEST-ESC-WORDS"
	tabWords       = "TEST-TAB-WORDS"
	testHint       = "TEST-HINT, + for more"
	ctrlXWords     = "TEST-CTRL-X-WORDS"
	altEnterWords  = "TEST-ALT-ENTER-WORDS"
	// rowsFileVariable names the file of the rows that the rows helper
	// prints in place of its own rows.
	rowsFileVariable = "TEST_ROWS_FILE"
	rowsFileName     = "rows"
	// pendingFileName names a file next to the rows file. The file makes
	// the check helper report a change. The rows helper removes it.
	pendingFileName = "pending"
	// rowsRunsFileName and checkRunsFileName name the files that get one
	// line for each run of the rows helper and of the check helper. The line
	// holds the arguments.
	rowsRunsFileName  = "rows-runs"
	checkRunsFileName = "check-runs"

	// slowRowsDelay is the time that the rows helper needs in the slow mode.
	slowRowsDelay = time.Second

	testCheckInterval = 100 * time.Millisecond
	// noFullReload is a full reload interval that no test outlasts.
	noFullReload = time.Hour
)

// The lists of the tests. Both have a mode.
var (
	mainList   = Menu{Kind: MainList, Mode: listMode}
	ticketList = Menu{Kind: TicketList, TicketID: testTicket, Mode: listMode}
)

// testKeys are the keys of the main list. Every other test menu has more.
// Ctrl-C has no hint.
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
		case checkMarker:
			os.Exit(printCheck(os.Args[2:]))
		}
	}
	os.Exit(m.Run())
}

func testConfig(programPath string) Config {
	return Config{
		Commands: Commands{
			Rows:        []string{programPath, rowsMarker},
			Preview:     []string{programPath, previewMarker},
			Directories: []string{programPath, dirsMarker},
			Check:       []string{programPath, checkMarker},
		},
		FieldSeparator:     testSeparator,
		CheckInterval:      testCheckInterval,
		FullReloadInterval: noFullReload,
	}
}

// runResult is the result of Run that the run helper records.
type runResult struct {
	Choice Choice
	Error  string
}

// directoryKeys are the keys of every test directory menu.
var directoryKeys = append([]KeyHint{{Key: Tab, Words: tabWords}, {Key: AltEnter, Words: altEnterWords}}, testKeys...)

var ticketListKeys = append([]KeyHint{{Key: CtrlX, Words: ctrlXWords}, {Key: AltEnter, Words: altEnterWords}}, testKeys...)

// runHelper takes the record directory, the initial menu and the full
// reload interval. The order is the one in openMenuWithFullReload. The
// rename makes the result file appear whole.
func runHelper(args []string) int {
	if len(args) != 7 {
		return 2
	}
	kind, err := strconv.Atoi(args[1])
	if err != nil {
		return 2
	}
	position, err := strconv.Atoi(args[6])
	if err != nil {
		return 2
	}
	recordDir := args[0]
	menu := Menu{Kind: MenuKind(kind), Mode: Mode(args[2]), TicketID: model.TicketID(args[3]), Query: args[4], Position: position}
	programPath, err := os.Executable()
	if err != nil {
		return 1
	}
	config := testConfig(programPath)
	config.FullReloadInterval, err = time.ParseDuration(args[5])
	if err != nil {
		return 2
	}
	var result runResult
	runner, err := New(config)
	if err == nil {
		var header []string
		keys := testKeys
		if menu.Kind == TicketList {
			header = []string{ticketHeader, headerTail, ""}
			keys = ticketListKeys
		}
		if menu.Kind == DirectoryMenu {
			keys = directoryKeys
		}
		result.Choice, err = runner.Run(context.Background(), testPrompt, testHint, header, keys, menu)
	}
	if err != nil {
		result.Error = err.Error()
	}
	content, err := json.Marshal(result)
	if err != nil {
		return 1
	}
	path := filepath.Join(recordDir, resultFileName)
	if os.WriteFile(path+".new", content, 0o600) != nil || os.Rename(path+".new", path) != nil {
		return 1
	}
	return 0
}

// printRows takes the mode and an optional ticket ID. If the rows file
// exists, printRows prints its content in place of its own rows. In the slow
// mode it waits first.
func printRows(args []string) int {
	if len(args) < 1 || len(args) > 2 || args[0] == "" {
		return 2
	}
	if args[0] == slowMode {
		time.Sleep(slowRowsDelay)
	}
	header := headerID + testSeparator + testHeader
	rowsPath := os.Getenv(rowsFileVariable)
	if recordRun(filepath.Join(filepath.Dir(rowsPath), rowsRunsFileName), args) != nil {
		return 1
	}
	err := os.Remove(filepath.Join(filepath.Dir(rowsPath), pendingFileName))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return 1
	}
	content, err := os.ReadFile(rowsPath)
	if err == nil {
		fmt.Println(header)
		fmt.Print(string(content))
		return 0
	}
	if !errors.Is(err, os.ErrNotExist) {
		return 1
	}
	mode := modeMark + args[0]
	rows := []string{
		"id-alpha" + testSeparator + "alpha row " + mode,
		"id-beta" + testSeparator + "beta row " + mode,
	}
	if len(args) == 2 {
		rows = []string{"id-gamma" + testSeparator + "gamma row of " + args[1] + " " + mode}
	}
	for _, row := range append([]string{header}, rows...) {
		fmt.Println(row)
	}
	return 0
}

func printCheck(args []string) int {
	if len(args) != 0 {
		return 2
	}
	dir := filepath.Dir(os.Getenv(rowsFileVariable))
	if recordRun(filepath.Join(dir, checkRunsFileName), args) != nil {
		return 1
	}
	_, err := os.Stat(filepath.Join(dir, pendingFileName))
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		return 1
	}
	fmt.Println(pendingFileName)
	return 0
}

func recordRun(path string, args []string) error {
	runs, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(runs, "%q\n", args)
	return errors.Join(err, runs.Close())
}

// printDirectories takes the mode and an optional ticket ID. The longer of
// the two rows that start with "recent" comes first. In the slow mode the
// helper goes on after its last row. fzf ends it.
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
		rows = []string{recentHeader, "recent-longer-one", "recent-two", "other-three"}
	case allMode:
		rows = []string{allHeader, "all-one", "all-two", "all-three"}
	case slowMode:
		rows = []string{allHeader, "slow-one", "slow-two"}
		defer time.Sleep(2 * waitTimeout)
	default:
		return 2
	}
	for i, row := range rows {
		id, text := "id-"+row, row+" of "+ticket
		if i == 0 {
			id, text = headerID, row
		}
		fmt.Println(id + testSeparator + text)
	}
	return 0
}

// printPreview takes the width, the height and the row ID.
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
	t          *testing.T
	socketPath string
	recordDir  string
}

// openMenu runs Run in the pane of a private tmux server and waits until
// fzf shows its rows.
func openMenu(t *testing.T, shown Menu, shownText string) menu {
	t.Helper()
	return openMenuWithFullReload(t, shown, shownText, noFullReload)
}

// openMenuWithFullReload is openMenu with this full reload interval.
func openMenuWithFullReload(t *testing.T, shown Menu, shownText string, interval time.Duration) menu {
	t.Helper()
	for _, program := range []string{"tmux", fzfProgram} {
		_, err := exec.LookPath(program)
		require.NoError(t, err, "the tests need %s", program)
	}
	programPath, err := os.Executable()
	require.NoError(t, err)
	m := menu{t: t, socketPath: filepath.Join(t.TempDir(), "tmux"), recordDir: t.TempDir()}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
		defer cancel()
		_ = exec.CommandContext(ctx, "tmux", "-S", m.socketPath, "kill-server").Run()
	})
	m.tmux("-f", os.DevNull, "new-session", "-d", "-x", strconv.Itoa(menuWidth), "-y", strconv.Itoa(menuHeight),
		"env", "-u", "FZF_DEFAULT_OPTS", "-u", "FZF_DEFAULT_OPTS_FILE",
		rowsFileVariable+"="+filepath.Join(m.recordDir, rowsFileName),
		programPath, runMarker, m.recordDir, strconv.Itoa(int(shown.Kind)), string(shown.Mode), string(shown.TicketID), shown.Query,
		interval.String(), strconv.Itoa(shown.Position))
	m.waitForScreen(shownText)
	return m
}

func (m menu) tmux(args ...string) string {
	m.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	output, err := exec.CommandContext(ctx, "tmux", append([]string{"-S", m.socketPath}, args...)...).CombinedOutput()
	require.NoError(m.t, err, "tmux %q: %s", args, output)
	return string(output)
}

func (m menu) screen() string {
	m.t.Helper()
	return m.tmux("capture-pane", "-p")
}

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
	path := filepath.Join(m.recordDir, resultFileName)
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
	m := openMenu(t, mainList, "beta row")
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

func TestHeaderStaysWhileTheUserTypesAndCannotBeChosen(t *testing.T) {
	t.Parallel()
	m := openMenu(t, mainList, "beta row")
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

func (m menu) requireShownNumber(screen, text string) int {
	m.t.Helper()
	number, ok := shownNumber(screen, text)
	require.True(m.t, ok, "%q in\n%s", text, screen)
	return number
}

func TestRowsAndPreviewFitTheirSizeAlsoAfterAResize(t *testing.T) {
	t.Parallel()
	m := openMenu(t, mainList, "beta row")
	m.setRows("id-long" + testSeparator + strings.Repeat("0123456789", menuWidth/10) + longRowEnd)
	m.waitForScreen(previewPrefix + "id-long")
	runs := m.runs(rowsRunsFileName)
	rowLength := func(screen string) int { return strings.Index(screen, ellipsis) - strings.Index(screen, "0123456789") }
	screen := m.screen()
	previewWidth := m.requireShownNumber(screen, previewPrefix+"id-long "+widthMark)
	require.Positive(t, previewWidth)
	length := rowLength(screen)
	require.Positive(t, length)
	require.Less(t, length+previewWidth, menuWidth)
	previewHeight := m.requireShownNumber(screen, heightMark)
	require.Positive(t, previewHeight)
	require.Less(t, previewHeight, menuHeight)

	m.tmux("resize-window", "-x", strconv.Itoa(menuWidth/2))
	m.waitFor("a shorter row and a narrower preview", func(screen string) bool {
		width, ok := shownNumber(screen, previewPrefix+"id-long "+widthMark)
		return ok && width < previewWidth && rowLength(screen) > 0 && rowLength(screen) < length
	})
	require.Equal(t, runs, m.runs(rowsRunsFileName), "the resize loads no rows")

	m.typeText(longRowEnd)
	m.waitForScreen("1/1")
	require.NotContains(t, strings.ReplaceAll(m.screen(), testPrompt+longRowEnd, ""), longRowEnd, "a match beyond the end does not move the row")
	require.Positive(t, rowLength(m.screen()))
}

func TestEnterReturnsTheTypedTextAndTheRowID(t *testing.T) {
	t.Parallel()
	m := openMenu(t, mainList, "beta row")
	m.typeText("beta")
	m.waitForScreen(previewPrefix + "id-beta")
	m.pressKey("Enter")

	require.Equal(t, Choice{Key: Enter, Query: "beta", RowID: "id-beta", Position: 1}, m.waitForChoice())
}

func TestEnterWithoutAMatchingRowReturnsAnEmptyRowID(t *testing.T) {
	t.Parallel()
	m := openMenu(t, mainList, "beta row")
	m.typeText("PROJ-1 'x")
	m.waitForScreen("0/2")
	m.pressKey("Enter")

	require.Equal(t, Choice{Key: Enter, Query: "PROJ-1 'x", RowID: ""}, m.waitForChoice())
}

// pasteAndPress sends the text and the key in one tmux command. So fzf gets
// the key before it has searched for the text.
func (m menu) pasteAndPress(text, key string) {
	m.t.Helper()
	m.tmux("send-keys", "-l", text, ";", "send-keys", key)
}

func TestKeyRightAfterAPasteReturnsTheRowOfThePastedText(t *testing.T) {
	t.Parallel()
	const rowCount = 600_000
	rows := make([]string, 0, rowCount)
	for i := range rowCount - 1 {
		rows = append(rows, testRow("filler-"+strconv.Itoa(i)))
	}
	rows = append(rows, testRow("wanted"))
	count := strconv.Itoa(rowCount)
	for _, pressed := range []struct {
		menu Menu
		name string
		key  Key
	}{
		{menu: mainList, name: "Enter", key: Enter},
		{menu: ticketList, name: "Enter", key: Enter},
		{menu: ticketList, name: "C-x", key: CtrlX},
		{menu: ticketList, name: "M-Enter", key: AltEnter},
	} {
		m := openMenu(t, pressed.menu, " row")
		m.setRows(rows...)
		m.waitForScreen(count + "/" + count)
		m.pasteAndPress("wanted", pressed.name)

		require.Equal(t, Choice{Key: pressed.key, Query: "wanted", RowID: "id-wanted", Position: 1}, m.waitForChoice())
	}
}

func TestKeysInTheDirectoryMenuDoNotWaitForASlowCommand(t *testing.T) {
	t.Parallel()
	for name, key := range map[string]Key{"Enter": Enter, "M-Enter": AltEnter} {
		m := openMenu(t, Menu{Kind: DirectoryMenu, Mode: slowMode}, "slow-two")
		m.typeText("two")
		m.waitForScreen("1/2")
		m.pressKey(name)

		require.Equal(t, Choice{Key: key, Query: "two", RowID: "id-slow-two"}, m.waitForChoice())
	}
}

func TestAltEnterRightAfterAPasteReturnsTheTypedText(t *testing.T) {
	t.Parallel()
	for _, shown := range []Menu{ticketList, recentMenu(model.NoTicket)} {
		m := openMenu(t, shown, "of ")
		require.Contains(t, footerLine(m.screen()), "Alt-Enter "+altEnterWords)
		m.pasteAndPress("nothing", "M-Enter")

		choice := m.waitForChoice()
		require.Equal(t, AltEnter, choice.Key)
		require.Equal(t, "nothing", choice.Query)
	}
}

func TestRowsKeepTheirOrderWhileTheUserTypes(t *testing.T) {
	t.Parallel()
	m := openMenu(t, mainList, "beta row")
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
			m := openMenu(t, mainList, "beta row")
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
	m := openMenu(t, mainList, "beta row")
	m.pressKey("C-c")

	require.Equal(t, Interrupt, m.waitForChoice().Key)
}

func screenLines(screen string) []string {
	lines := strings.Split(screen, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " ")
	}
	return lines
}

func TestPromptLineShowsTheCountAndTheHeaderFollowsIt(t *testing.T) {
	t.Parallel()
	m := openMenu(t, mainList, "beta row")
	m.waitForScreen("2/2")
	lines := screenLines(m.screen())
	require.Contains(t, lines[0], strings.TrimSpace(testPrompt), "%q", lines)
	require.Contains(t, lines[0], "2/2", "%q", lines)
	require.Contains(t, lines[1], testHeader, "no separator stands between the prompt and the header: %q", lines)
	m.pressKey("Escape")
	require.Equal(t, Esc, m.waitForChoice().Key)
}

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
	for _, shown := range []Menu{mainList, recentMenu(model.NoTicket)} {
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

func TestListsPassTheirModeToTheRowsCommand(t *testing.T) {
	t.Parallel()
	for _, shown := range []Menu{mainList, ticketList} {
		m := openMenu(t, shown, " row")
		m.waitForScreen(modeMark + listMode)
		m.pressKey("Escape")
		require.Equal(t, Esc, m.waitForChoice().Key)
	}
}

func TestTicketListShowsTheRowsOfTheTicket(t *testing.T) {
	t.Parallel()
	m := openMenu(t, ticketList, "gamma row of "+string(testTicket))
	require.NotContains(t, m.screen(), "alpha row")
	lines := screenLines(m.screen())
	require.Contains(t, lines[1], ticketHeader, "the header follows the prompt: %q", lines)
	require.Contains(t, lines[2], headerTail, "%q", lines)
	require.Empty(t, strings.TrimSpace(strings.Split(lines[3], borderVertical)[0]), "the empty last line is blank: %q", lines)
	require.Contains(t, lines[4], testHeader, "the column names follow the header: %q", lines)
	m.pressKey("Up")
	m.pressKey("Enter")

	require.Equal(t, "id-gamma", m.waitForChoice().RowID)
}

func recentMenu(ticketID model.TicketID) Menu {
	return Menu{Kind: DirectoryMenu, TicketID: ticketID, Mode: recentMode}
}

// awkwardTickets are IDs with characters that fzf, the shell or a path
// treats in a special way.
var awkwardTickets = []model.TicketID{"group/project#5", "a{q}b", "{}", "{1}", `\{q}`, "{{q}'{+f}", "a'b\"$(c)`d`", "https://example.com/browse/PROJ-1?a=b&c=d", "-h", "a, b)+abort"}

func TestMenusPassAnyTicketToTheirCommandsAsItIs(t *testing.T) {
	t.Parallel()
	for _, ticketID := range awkwardTickets {
		for _, shown := range []Menu{{Kind: TicketList, TicketID: ticketID, Mode: listMode}, recentMenu(ticketID)} {
			m := openMenu(t, shown, "of "+string(ticketID))
			m.typeText("of")
			m.waitForScreen("> of")
			m.pressKey("Enter")
			require.NotEmpty(t, m.waitForChoice().RowID, "%q", ticketID)
		}
	}
}

func TestRefreshOfATicketListKeepsAnyTicketAsItIs(t *testing.T) {
	t.Parallel()
	for _, ticketID := range awkwardTickets {
		for _, interval := range []time.Duration{noFullReload, testCheckInterval} {
			m := openMenuWithFullReload(t, Menu{Kind: TicketList, TicketID: ticketID, Mode: listMode}, "of "+string(ticketID), interval)
			m.typeText("row")
			m.waitForScreen("> row")
			seen := m.runs(rowsRunsFileName)
			if interval == noFullReload {
				require.NoError(t, os.WriteFile(filepath.Join(m.recordDir, pendingFileName), nil, 0o600))
			}
			m.waitFor("a refresh", func(string) bool { return m.runs(rowsRunsFileName) > seen })
			content, err := os.ReadFile(filepath.Join(m.recordDir, rowsRunsFileName))
			require.NoError(t, err)
			for line := range strings.Lines(string(content)) {
				require.True(t, strings.HasSuffix(line, fmt.Sprintf(" %q]\n", ticketID)), "%q: %s", ticketID, line)
			}
		}
	}
}

func TestDirectoryMenuShowsTheRowsOfItsMode(t *testing.T) {
	t.Parallel()
	m := openMenu(t, recentMenu(testTicket), "other-three of "+string(testTicket))
	screen := m.screen()
	require.Contains(t, screen, recentHeader)
	require.NotContains(t, screen, "all-one")
	require.NotContains(t, screen, previewPrefix, "the directory menu has no preview")
	require.NotContains(t, screen, borderCorner, "the directory menu has no preview")

	m = openMenu(t, Menu{Kind: DirectoryMenu, TicketID: testTicket, Mode: allMode}, "all-three of "+string(testTicket))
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
	m := openMenu(t, recentMenu(model.NoTicket), "other-three of no-ticket")
	m.typeText("recent")
	m.waitForScreen("2/3")
	m.pressKey("Enter")

	require.Equal(t, "id-recent-two", m.waitForChoice().RowID, "the shorter row comes first on an equal match")
}

func TestDirectoryMenuReturnsTheTypedTextWithoutAMatchingRow(t *testing.T) {
	t.Parallel()
	m := openMenu(t, recentMenu(model.NoTicket), "other-three of no-ticket")
	m.typeText("~/new place")
	m.waitForScreen("0/3")
	m.pressKey("Enter")

	require.Equal(t, Choice{Key: Enter, Query: "~/new place", RowID: ""}, m.waitForChoice())
}

func TestTabEndsTheDirectoryMenuWithTheTypedText(t *testing.T) {
	t.Parallel()
	m := openMenu(t, recentMenu(model.NoTicket), "other-three of no-ticket")
	require.Contains(t, footerLine(m.screen()), "Tab "+tabWords)
	m.typeText("rec")
	m.waitForScreen("2/3")
	m.pressKey("Tab")

	require.Equal(t, Choice{Key: Tab, Query: "rec", RowID: "id-recent-two"}, m.waitForChoice())
}

func TestHintShowsOnlyWhileTheSearchLineIsEmpty(t *testing.T) {
	t.Parallel()
	m := openMenu(t, mainList, testHint)
	m.typeText("beta")
	m.waitFor("no hint next to typed text", func(screen string) bool {
		return strings.Contains(screen, testPrompt+"beta") && !strings.Contains(screen, testHint)
	})
	m.pressKey("C-u")
	m.waitForScreen(testPrompt + testHint)
	m.pressKey("Enter")
	require.Equal(t, Choice{Key: Enter, RowID: "id-alpha", Position: 1}, m.waitForChoice(), "the hint is no typed text")
}

func TestMenuStartsWithTheQuery(t *testing.T) {
	t.Parallel()
	shown := Menu{Kind: DirectoryMenu, Mode: allMode, Query: "two"}
	m := openMenu(t, shown, "all-two of no-ticket")
	m.waitForScreen("1/3")
	m.pressKey("Enter")

	require.Equal(t, Choice{Key: Enter, Query: "two", RowID: "id-all-two"}, m.waitForChoice())
}

func TestTabDoesNotEndAMenuWithoutIt(t *testing.T) {
	t.Parallel()
	m := openMenu(t, mainList, "beta row")
	m.pressKey("Tab")
	m.typeText("beta")
	m.waitForScreen(previewPrefix + "id-beta")
	m.pressKey("Enter")

	require.Equal(t, Choice{Key: Enter, Query: "beta", RowID: "id-beta", Position: 1}, m.waitForChoice())
}

func TestCtrlXEndsAListWithTheTypedTextAndTheChosenRow(t *testing.T) {
	t.Parallel()
	m := openMenu(t, ticketList, "gamma row")
	require.Contains(t, footerLine(m.screen()), "Ctrl-X "+ctrlXWords)
	m.typeText("gam")
	m.waitForScreen("1/1")
	m.pressKey("C-x")

	require.Equal(t, Choice{Key: CtrlX, Query: "gam", RowID: "id-gamma", Position: 1}, m.waitForChoice())
}

func TestCtrlXReturnsThePositionAmongTheMatchingRows(t *testing.T) {
	t.Parallel()
	m := openMenu(t, ticketList, "gamma row")
	m.setRows(testRow("alpha"), testRow("beta"), testRow("zeta"))
	m.waitForScreen("zeta row")
	m.typeText("eta")
	m.waitForScreen("2/3")
	m.pressKey("Down")
	m.waitForScreen(previewPrefix + "id-zeta")
	m.pressKey("C-x")

	require.Equal(t, Choice{Key: CtrlX, Query: "eta", RowID: "id-zeta", Position: 2}, m.waitForChoice())
}

func TestCtrlXWithoutAMatchingRowReturnsNoRowAndNoPosition(t *testing.T) {
	t.Parallel()
	m := openMenu(t, ticketList, "gamma row")
	m.typeText("nothing")
	m.waitForScreen("0/1")
	m.pressKey("C-x")

	require.Equal(t, Choice{Key: CtrlX, Query: "nothing"}, m.waitForChoice())
}

func TestListOpensWithTheCursorAtThePosition(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		query    string
		position int
		rowID    string
		shown    int
	}{
		{position: 0, rowID: "id-alpha", shown: 1},
		{position: 1, rowID: "id-alpha", shown: 1},
		{position: 2, rowID: "id-beta", shown: 2},
		{position: 9, rowID: "id-beta", shown: 2},
		{query: "row", position: 2, rowID: "id-beta", shown: 2},
		{query: "alpha", position: 2, rowID: "id-alpha", shown: 1},
	} {
		shown := mainList
		shown.Query, shown.Position = test.query, test.position
		m := openMenu(t, shown, previewPrefix+test.rowID)
		m.pressKey("Enter")
		require.Equal(t, Choice{Key: Enter, Query: test.query, RowID: test.rowID, Position: test.shown}, m.waitForChoice(), "%+v", test)
	}
}

func TestCursorAtAStartPositionFollowsItsRowAndCanMove(t *testing.T) {
	t.Parallel()
	shown := mainList
	shown.Position = 2
	m := openMenu(t, shown, previewPrefix+"id-beta")
	m.setRows(testRow("beta"), testRow("alpha"), testRow("gamma"))
	m.waitForOrder("beta", "alpha", "gamma")
	m.pressKey("Down")
	m.waitForScreen(previewPrefix + "id-alpha")
	m.setRows(testRow("gamma"), testRow("beta"), testRow("alpha"))
	m.waitForOrder("gamma", "beta", "alpha")
	m.pressKey("Enter")

	require.Equal(t, "id-alpha", m.waitForChoice().RowID)
}

// openLoadingMenu opens a ticket list at its second row and returns before the
// rows are there. The rows are alpha, beta and gamma.
func openLoadingMenu(t *testing.T) menu {
	t.Helper()
	shown := ticketList
	shown.Mode, shown.Position = slowMode, 2
	m := openMenu(t, shown, ticketHeader)
	m.setRowsUnseen(testRow("alpha"), testRow("beta"), testRow("gamma"))
	return m
}

func TestKeyDuringTheLoadTakesTheRowAtTheStartPosition(t *testing.T) {
	t.Parallel()
	for name, key := range map[string]Key{"Enter": Enter, "C-x": CtrlX, "M-Enter": AltEnter} {
		m := openLoadingMenu(t)
		m.pressKey(name)

		require.Equal(t, Choice{Key: key, RowID: "id-beta", Position: 2}, m.waitForChoice())
	}
}

func TestTextTypedDuringTheLoadCancelsTheStartPosition(t *testing.T) {
	t.Parallel()
	m := openLoadingMenu(t)
	m.pasteAndPress("row", "Enter")

	require.Equal(t, Choice{Key: Enter, Query: "row", RowID: "id-alpha", Position: 1}, m.waitForChoice())
}

func TestStartPositionWorksWithSpecialCharactersInTheQuery(t *testing.T) {
	t.Parallel()
	for _, query := range []string{"row | it's", "row | {q}", "row | a)+abort", `row | \n\`, "row | $HOME", "!nothing"} {
		shown := mainList
		shown.Query, shown.Position = query, 2
		m := openMenu(t, shown, previewPrefix+"id-beta")
		m.pressKey("Enter")

		require.Equal(t, Choice{Key: Enter, Query: query, RowID: "id-beta", Position: 2}, m.waitForChoice())
	}
}

func TestCtrlXDoesNotEndAMenuWithoutIt(t *testing.T) {
	t.Parallel()
	m := openMenu(t, mainList, "beta row")
	m.pressKey("C-x")
	m.typeText("beta")
	m.waitForScreen(previewPrefix + "id-beta")
	m.pressKey("Enter")

	require.Equal(t, Choice{Key: Enter, Query: "beta", RowID: "id-beta", Position: 1}, m.waitForChoice())
}

func TestDirectoryMenuEndsOnEscAndCtrlC(t *testing.T) {
	t.Parallel()
	for key, wanted := range map[string]Key{"Escape": Esc, "C-c": Interrupt} {
		m := openMenu(t, recentMenu(model.NoTicket), "other-three of no-ticket")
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
	for _, output := range []string{"", "query only\n", "query\nctrl-x\n", "query\n\nrow\n", "query\n\n1\nrow\n", "query\n\nenter\n", "query\n\nenter\nrow\n", "query\n\nctrl-x\n1\nrow\n", "query\n\nenter\n1\nrow\nmore\n", "query\nenter\nrow\nmore\n"} {
		_, err := runner.parseOutput(output, testKeys, names)
		require.ErrorIs(t, err, errBadOutput, "%q", output)
	}
}

func TestArgumentsRejectABadMenu(t *testing.T) {
	t.Parallel()
	runner, err := New(testConfig("/bin/mm"))
	require.NoError(t, err)
	_, _, err = runner.arguments(testPrompt, testHint, nil, testKeys, Menu{Kind: TicketList, Mode: listMode})
	require.ErrorIs(t, err, model.ErrMissingInput)
	_, _, err = runner.arguments(testPrompt, testHint, nil, testKeys, Menu{Mode: listMode})
	require.ErrorIs(t, err, errBadMenu)
	for _, kind := range []MenuKind{MainList, TicketList, DirectoryMenu} {
		_, _, err = runner.arguments(testPrompt, testHint, nil, testKeys, Menu{Kind: kind, TicketID: testTicket})
		require.ErrorIs(t, err, model.ErrMissingInput, "kind %d", kind)
	}
}

func TestArgumentsRejectABadKey(t *testing.T) {
	t.Parallel()
	runner, err := New(testConfig("/bin/mm"))
	require.NoError(t, err)
	_, _, err = runner.arguments(testPrompt, testHint, nil, []KeyHint{{Key: Enter, Words: "choose"}, {Key: Key(0), Words: "nothing"}}, mainList)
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
		func(c *Commands) { c.Check = nil },
	} {
		missing := good
		drop(&missing.Commands)
		_, err = New(missing)
		require.ErrorIs(t, err, model.ErrMissingInput)
	}

	for _, interval := range []time.Duration{0, -time.Second} {
		missingCheck := good
		missingCheck.CheckInterval = interval
		_, err = New(missingCheck)
		require.ErrorIs(t, err, model.ErrMissingInput)
		missingFullReload := good
		missingFullReload.FullReloadInterval = interval
		_, err = New(missingFullReload)
		require.ErrorIs(t, err, model.ErrMissingInput)
	}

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

func testRow(name string) string {
	return "id-" + name + testSeparator + name + " row"
}

// setRows makes the rows helper print the rows from now on. Then the
// check helper reports a change. The rename makes the file appear whole.
func (m menu) setRows(rows ...string) {
	m.t.Helper()
	m.setRowsUnseen(rows...)
	require.NoError(m.t, os.WriteFile(filepath.Join(m.recordDir, pendingFileName), nil, 0o600))
}

// setRowsUnseen makes the rows helper print the rows from now on. The
// check helper does not report the change.
func (m menu) setRowsUnseen(rows ...string) {
	m.t.Helper()
	path := filepath.Join(m.recordDir, rowsFileName)
	require.NoError(m.t, os.WriteFile(path+".new", []byte(strings.Join(rows, "\n")+"\n"), 0o600))
	require.NoError(m.t, os.Rename(path+".new", path))
}

func (m menu) runs(name string) int {
	m.t.Helper()
	content, err := os.ReadFile(filepath.Join(m.recordDir, name))
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	require.NoError(m.t, err)
	return strings.Count(string(content), "\n")
}

func (m menu) waitForChecks(count int) {
	m.t.Helper()
	wanted := m.runs(checkRunsFileName) + count
	m.waitFor(fmt.Sprintf("%d runs of the check", wanted), func(string) bool {
		return m.runs(checkRunsFileName) >= wanted
	})
}

func (m menu) waitForOrder(names ...string) {
	m.t.Helper()
	m.waitFor(fmt.Sprintf("the rows in the order %q", names), func(screen string) bool {
		last := -1
		for _, name := range names {
			index := strings.Index(screen, name+" row")
			if index <= last {
				return false
			}
			last = index
		}
		return true
	})
}

func TestListsShowNewRowsWithoutAKeyPress(t *testing.T) {
	t.Parallel()
	for _, shown := range []Menu{mainList, ticketList} {
		m := openMenu(t, shown, " row")
		m.setRows(testRow("delta"))
		m.waitForScreen("delta row")
		m.pressKey("Enter")
		require.Equal(t, "id-delta", m.waitForChoice().RowID)
	}
}

func TestTypedTextSurvivesARefresh(t *testing.T) {
	t.Parallel()
	m := openMenu(t, mainList, "beta row")
	m.typeText("eta")
	m.waitForScreen("1/2")
	m.setRows(testRow("alpha"), testRow("beta"), testRow("zeta"))
	m.waitForScreen("zeta row")
	require.Contains(t, m.screen(), "2/3")
	m.pressKey("Enter")

	require.Equal(t, Choice{Key: Enter, Query: "eta", RowID: "id-beta", Position: 1}, m.waitForChoice())
}

func TestCursorWithoutAMoveStaysAtTheTop(t *testing.T) {
	t.Parallel()
	m := openMenu(t, mainList, "beta row")
	m.waitForScreen(previewPrefix + "id-alpha")
	m.setRows(testRow("beta"), testRow("alpha"))
	m.waitForOrder("beta", "alpha")
	m.waitForScreen(previewPrefix + "id-beta")
	m.pressKey("Enter")

	require.Equal(t, "id-beta", m.waitForChoice().RowID)
}

func TestCursorFollowsItsRowAfterAMove(t *testing.T) {
	t.Parallel()
	m := openMenu(t, mainList, "beta row")
	m.setRows(testRow("alpha"), testRow("beta"), testRow("gamma"))
	m.waitForScreen("gamma row")
	m.pressKey("Down")
	m.waitForScreen(previewPrefix + "id-beta")
	m.setRows(testRow("beta"), testRow("gamma"), testRow("alpha"))
	m.waitForOrder("beta", "gamma", "alpha")
	m.pressKey("C-n")
	m.waitForScreen(previewPrefix + "id-gamma")
	m.setRows(testRow("alpha"), testRow("beta"), testRow("gamma"))
	m.waitForOrder("alpha", "beta", "gamma")
	m.setRows(testRow("gamma"), testRow("alpha"), testRow("beta"))
	m.waitForOrder("gamma", "alpha", "beta")
	m.pressKey("Enter")

	require.Equal(t, "id-gamma", m.waitForChoice().RowID)
}

func TestDirectoryMenuDoesNotRefresh(t *testing.T) {
	t.Parallel()
	runner, err := New(testConfig("/bin/mm"))
	require.NoError(t, err)
	args, _, err := runner.arguments(testPrompt, testHint, nil, directoryKeys, recentMenu(model.NoTicket))
	require.NoError(t, err)
	for _, argument := range args {
		require.NotContains(t, argument, "every(")
	}
}

func TestQuietCheckRunsTheRowsCommandNoMore(t *testing.T) {
	t.Parallel()
	m := openMenu(t, mainList, "beta row")
	m.waitForChecks(1)
	rowsRuns := m.runs(rowsRunsFileName)
	m.waitForChecks(2)
	require.Equal(t, rowsRuns, m.runs(rowsRunsFileName))

	m.setRows(testRow("delta"))
	m.waitForScreen("delta row")
	rowsRuns = m.runs(rowsRunsFileName)
	m.waitForChecks(2)
	require.Equal(t, rowsRuns, m.runs(rowsRunsFileName), "the rows command ran once for the change")
}

func TestFullReloadShowsRowsThatTheCheckMissed(t *testing.T) {
	t.Parallel()
	interval := 500 * time.Millisecond
	m := openMenuWithFullReload(t, mainList, "beta row", interval)
	start := time.Now()
	m.setRowsUnseen(testRow("delta"))
	m.waitForScreen("delta row")
	require.Less(t, time.Since(start), 2*interval)
}
