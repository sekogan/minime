package fzf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/sekogan/minime/internal/model"
)

const (
	runMarker      = "minime-fzf-run"
	previewMarker  = "minime-fzf-preview"
	dirsMarker     = "minime-fzf-directories"
	recentHeader   = "TEST-RECENT-HEADER"
	allHeader      = "TEST-ALL-HEADER"
	recentMode     = "test-recent"
	allMode        = "test-all"
	slowMode       = "test-slow"
	testSeparator  = "\t"
	testHeader     = "TEST-HEADER"
	infoHeader     = "TEST-INFO-HEADER"
	headerTail     = "TEST-HEADER-TAIL"
	alertHeader    = "IT'S AN ALERT {q} $(id) 100%:"
	headerID       = "id-header"
	borderCorner   = "╭"
	borderLine     = "─"
	borderVertical = "│"
	widthMark      = "width="
	longRowEnd     = "TEST-ROW-END"
	heightMark     = "height="
	menuHeight     = 30
	// frameWidth is the width of both sides of the frame of an alert menu.
	frameWidth    = 4
	testPrompt    = "TEST-PROMPT-{q} > "
	previewPrefix = "PREVIEW-OF-"
	// previewTimeMark stands before the time of a run of the preview helper.
	previewTimeMark = "PREVIEW-TIME-"
	resultFileName  = "result.json"
	commandTimeout  = 10 * time.Second
	waitTimeout     = 15 * time.Second
	waitInterval    = 20 * time.Millisecond
	testTicket      = model.TicketID("PROJ-7")
	menuWidth       = 160
	enterWords      = "TEST-ENTER-WORDS"
	escWords        = "TEST-ESC-WORDS"
	tabWords        = "TEST-TAB-WORDS"
	ctrlXWords      = "TEST-CTRL-X-WORDS"
	altEnterWords   = "TEST-ALT-ENTER-WORDS"
	altPWords       = "TEST-ALT-P"
	testHint        = "TEST-HINT, + for more"
	// rowsFileName names a file in the record directory. The run helper gives
	// its rows to the list and removes it.
	rowsFileName = "rows"
	// headerFileName names a file there. The run helper shows its lines as the
	// header and removes it.
	headerFileName = "new-header"
	// refreshFileName names a file there. The run helper refreshes the
	// preview and removes it.
	refreshFileName = "refresh"
	// currentFileName names the file there with the current row.
	currentFileName = "current"
	// updateEndFileName names a file there. The update function of the run
	// helper writes it at its end, updateEndDelay after its context ended.
	updateEndFileName = "update-end"
	updateEndDelay    = 200 * time.Millisecond
	// lockFileName names a file there. The run helper and the programs that it
	// starts hold a lock on it until they end.
	lockFileName = "lock"
	// loadsFileName names a file there that gets one line for each load.
	loadsFileName = "loads"
	// slowFileName names a file there. A load that finds it removes it and
	// takes slowLoadDelay longer.
	slowFileName  = "slow"
	slowLoadDelay = 500 * time.Millisecond
	// quietPeriod is longer than a load.
	quietPeriod = 300 * time.Millisecond
	// apiKeyVariable makes fzf ask for a key on its socket.
	apiKeyVariable = "FZF_API_KEY"
)

// The lists of the tests. The run helper shows headerList with a header and
// with Ctrl-X and Alt-P.
var (
	testList   = Menu{Kind: ListMenu}
	headerList = Menu{Kind: ListMenu, TicketID: testTicket}
	testAlert  = Menu{Kind: AlertMenu}
	testNotice = Menu{Kind: NoticeMenu}
)

// testKeys are the keys of testList. Every other test menu has more. Ctrl-C
// has no hint.
var testKeys = []KeyHint{{Key: Enter, Words: enterWords}, {Key: Esc, Words: escWords}, {Key: Interrupt}}

// TestMain runs the test binary as a helper when its first argument is
// one of the markers. The helpers run fzf and print directories and previews.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case runMarker:
			os.Exit(runHelper(os.Args[2:]))
		case previewMarker:
			os.Exit(printPreview(os.Args[2:]))
		case dirsMarker:
			os.Exit(printDirectories(os.Args[2:]))
		}
	}
	os.Exit(m.Run())
}

func testConfig(programPath string) Config {
	return Config{
		Commands: Commands{
			Preview:     []string{programPath, previewMarker},
			Directories: []string{programPath, dirsMarker},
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
var directoryKeys = append([]KeyHint{{Key: Tab, Words: tabWords}, {Key: AltEnter, Words: altEnterWords}}, testKeys...)

var headerListKeys = append([]KeyHint{{Key: CtrlX, Words: ctrlXWords}, {Key: AltP, Words: altPWords}, {Key: AltN}, {Key: AltT}, {Key: AltEnter, Words: altEnterWords}}, testKeys...)

// runHelper takes the record directory and the initial menu. The order is
// the one in openMenu. The rename makes the result file appear whole.
func runHelper(args []string) int {
	if len(args) != 7 {
		return 2
	}
	kind, err := strconv.Atoi(args[1])
	if err != nil {
		return 2
	}
	position, err := strconv.Atoi(args[5])
	if err != nil {
		return 2
	}
	recordDir := args[0]
	if lockUntilExit(filepath.Join(recordDir, lockFileName)) != nil {
		return 1
	}
	menu := Menu{Kind: MenuKind(kind), Mode: Mode(args[2]), TicketID: model.TicketID(args[3]), Query: args[4], Position: position, RowID: args[6]}
	programPath, err := os.Executable()
	if err != nil {
		return 1
	}
	var result runResult
	runner, err := New(testConfig(programPath))
	if err == nil {
		var header []string
		keys := testKeys
		switch {
		case menu.Kind == DirectoryMenu:
			keys = directoryKeys
		case menu.Kind == AlertMenu || menu.Kind == NoticeMenu:
			header = []string{alertHeader}
		case menu.TicketID == testTicket:
			header = []string{infoHeader, headerTail, ""}
			keys = headerListKeys
		}
		result.Choice, err = runner.Run(context.Background(), testPrompt, testHint, header, keys, menu, func(ctx context.Context, list *List) {
			updateFromFiles(ctx, list, recordDir)
		})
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

// lockUntilExit locks the file until this process and all that it starts end.
// They inherit the open file.
func lockUntilExit(path string) error {
	fd, err := syscall.Open(path, syscall.O_CREAT|syscall.O_RDONLY, 0o600)
	if err != nil {
		return err
	}
	return syscall.Flock(fd, syscall.LOCK_SH)
}

// waitForUnlock waits until no process holds the lock of lockUntilExit.
func waitForUnlock(t *testing.T, path string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDONLY, 0o600)
	require.NoError(t, err)
	defer func() { require.NoError(t, file.Close()) }()
	require.NoError(t, syscall.Flock(int(file.Fd()), syscall.LOCK_EX))
}

// updateFromFiles updates the list from the files in the record directory
// until the context ends.
func updateFromFiles(ctx context.Context, list *List, dir string) {
	rowsPath := filepath.Join(dir, rowsFileName)
	headerPath := filepath.Join(dir, headerFileName)
	for ctx.Err() == nil {
		rows, err := os.ReadFile(rowsPath)
		if err == nil && os.Remove(rowsPath) == nil {
			_ = list.SetRows(ctx, string(rows))
		}
		header, err := os.ReadFile(headerPath)
		if err == nil && os.Remove(headerPath) == nil {
			var lines []string
			if json.Unmarshal(header, &lines) == nil {
				_ = list.SetHeader(ctx, lines)
			}
		}
		if os.Remove(filepath.Join(dir, refreshFileName)) == nil {
			_ = list.RefreshPreview(ctx)
		}
		rowID, err := list.CurrentRow(ctx)
		if err == nil {
			_ = os.WriteFile(filepath.Join(dir, currentFileName), []byte(rowID), 0o600)
		}
		time.Sleep(time.Millisecond)
	}
	time.Sleep(updateEndDelay)
	_ = os.WriteFile(filepath.Join(dir, updateEndFileName), nil, 0o600)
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
	fmt.Println(previewTimeMark + strconv.FormatInt(time.Now().UnixNano(), 10))
	return 0
}

type menu struct {
	t          *testing.T
	socketPath string
	recordDir  string
}

// openMenu runs Run in the pane of a private tmux server and waits until
// fzf shows the text. A list has the rows alpha and beta.
func openMenu(t *testing.T, shown Menu, shownText string) menu {
	t.Helper()
	return openMenuWithRows(t, shown, shownText, testRow("alpha"), testRow("beta"))
}

// openMenuWithRows is openMenu with these rows. Without rows a list stays
// empty. A directory menu ignores the rows.
func openMenuWithRows(t *testing.T, shown Menu, shownText string, rows ...string) menu {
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
		waitForUnlock(t, filepath.Join(m.recordDir, lockFileName))
	})
	socketRootDir, err := os.MkdirTemp("", "it's a ")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(socketRootDir) })
	if shown.Kind != DirectoryMenu && len(rows) > 0 {
		m.setRows(rows...)
	}
	m.tmux("-f", os.DevNull, "new-session", "-d", "-x", strconv.Itoa(menuWidth), "-y", strconv.Itoa(menuHeight),
		"env", "-u", "FZF_DEFAULT_OPTS", "-u", "FZF_DEFAULT_OPTS_FILE",
		apiKeyVariable+"=secret", "TMPDIR="+socketRootDir, "PATH="+m.countLoads()+string(os.PathListSeparator)+os.Getenv("PATH"),
		programPath, runMarker, m.recordDir, strconv.Itoa(int(shown.Kind)), string(shown.Mode), string(shown.TicketID), shown.Query,
		strconv.Itoa(shown.Position), shown.RowID)
	m.waitForScreen(shownText)
	return m
}

// countLoads returns the directory of a "cat" that also handles the files of
// the loads.
func (m menu) countLoads() string {
	m.t.Helper()
	catPath, err := exec.LookPath("cat")
	require.NoError(m.t, err)
	dir := m.t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\necho load >>%[1]s/%[2]s\nrm %[1]s/%[3]s 2>/dev/null && sleep %[4]v\nexec %[5]s \"$@\"\n",
		m.recordDir, loadsFileName, slowFileName, slowLoadDelay.Seconds(), catPath)
	writeProgram(m.t, filepath.Join(dir, "cat"), script)
	return dir
}

// writeProgram writes an executable file. No other test starts a process
// meanwhile. Such a process would hold the file open for a moment, and Linux
// does not run a file that is open for writing.
func writeProgram(t *testing.T, path, content string) {
	t.Helper()
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	require.NoError(t, os.WriteFile(path, []byte(content), 0o700))
}

func (m menu) tmux(args ...string) string {
	m.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	output, err := exec.CommandContext(ctx, "tmux", append([]string{"-S", m.socketPath}, args...)...).CombinedOutput()
	require.NoError(m.t, err, "tmux %q: %s", args, output)
	return string(output)
}

// screenWithColors returns the screen with its escape sequences.
func (m menu) screenWithColors() string {
	m.t.Helper()
	return m.tmux("capture-pane", "-p", "-e")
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
	m := openMenu(t, testList, "beta row")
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
	m := openMenu(t, testList, "beta row")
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
	m := openMenu(t, testList, "beta row")
	m.setRows("id-long" + testSeparator + strings.Repeat("0123456789", menuWidth/10) + longRowEnd)
	m.waitForScreen(previewPrefix + "id-long")
	loads := m.loads()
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
	require.Equal(t, loads, m.loads(), "the resize loads no rows")

	m.typeText(longRowEnd)
	m.waitForScreen("1/1")
	require.NotContains(t, strings.ReplaceAll(m.screen(), testPrompt+longRowEnd, ""), longRowEnd, "a match beyond the end does not move the row")
	require.Positive(t, rowLength(m.screen()))
}

func TestEnterReturnsTheTypedTextAndTheRowID(t *testing.T) {
	t.Parallel()
	m := openMenu(t, testList, "beta row")
	m.typeText("beta")
	m.waitForScreen(previewPrefix + "id-beta")
	m.pressKey("Enter")

	require.Equal(t, Choice{Key: Enter, Query: "beta", RowID: "id-beta", Position: 1}, m.waitForChoice())
}

func TestEnterWithoutAMatchingRowReturnsAnEmptyRowID(t *testing.T) {
	t.Parallel()
	m := openMenu(t, testList, "beta row")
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
		{menu: testList, name: "Enter", key: Enter},
		{menu: headerList, name: "Enter", key: Enter},
		{menu: headerList, name: "C-x", key: CtrlX},
		{menu: headerList, name: "M-Enter", key: AltEnter},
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
	for shownText, shown := range map[string]Menu{"beta row": headerList, "of ": recentMenu(model.NoTicket)} {
		m := openMenu(t, shown, shownText)
		require.Contains(t, footerLine(m.screen()), "Alt-Enter "+altEnterWords)
		m.pasteAndPress("nothing", "M-Enter")

		choice := m.waitForChoice()
		require.Equal(t, AltEnter, choice.Key)
		require.Equal(t, "nothing", choice.Query)
	}
}

func TestRowsKeepTheirOrderWhileTheUserTypes(t *testing.T) {
	t.Parallel()
	m := openMenu(t, testList, "beta row")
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
			m := openMenu(t, testList, "beta row")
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
	m := openMenu(t, testList, "beta row")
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
	m := openMenu(t, testList, "beta row")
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
	for _, shown := range []Menu{testList, recentMenu(model.NoTicket)} {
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

func TestHeaderLinesStandAboveTheColumnNames(t *testing.T) {
	t.Parallel()
	m := openMenu(t, headerList, "beta row")
	lines := screenLines(m.screen())
	require.Contains(t, lines[1], infoHeader, "the header follows the prompt: %q", lines)
	require.Contains(t, lines[2], headerTail, "%q", lines)
	require.Empty(t, strings.TrimSpace(strings.Split(lines[3], borderVertical)[0]), "the empty last line is blank: %q", lines)
	require.Contains(t, lines[4], testHeader, "the column names follow the header: %q", lines)
	m.pressKey("Up")
	m.pressKey("Enter")

	require.Equal(t, "id-alpha", m.waitForChoice().RowID)
}

func TestOpenListChangesItsHeader(t *testing.T) {
	t.Parallel()
	const first, second = "FIRST-NEW-LINE", "SECOND-NEW-LINE"
	for _, shown := range []Menu{testList, headerList} {
		m := openMenu(t, shown, "beta row")
		m.pressKey("Down")
		m.waitForScreen(previewPrefix + "id-beta")
		m.setHeader(first, second)
		m.waitForScreen(second)
		lines := screenLines(m.screen())
		require.Contains(t, lines[1], first, "%q", lines)
		require.Contains(t, lines[2], second, "%q", lines)
		require.Contains(t, lines[3], testHeader, "the column names follow the header: %q", lines)
		require.NotContains(t, m.screen(), infoHeader)

		m.setRows(testRow("alpha"), testRow("beta"), testRow("gamma"))
		m.waitForScreen("gamma row")
		require.Contains(t, m.screen(), second, "new rows keep the header")
		m.setHeader()
		m.waitFor("no header", func(screen string) bool { return !strings.Contains(screen, first) })
		lines = screenLines(m.screen())
		require.Contains(t, lines[1], testHeader, "%q", lines)
		m.pressKey("Enter")
		require.Equal(t, "id-beta", m.waitForChoice().RowID, "the cursor stays")
	}
}

func TestHeaderTextIsNoCommand(t *testing.T) {
	t.Parallel()
	m := openMenu(t, testList, "beta row")
	marker := filepath.Join(m.recordDir, "marker")
	for _, text := range []string{
		"a)+abort+execute(touch " + marker + ")",
		"'; touch " + marker + "; '",
		"$(touch " + marker + ") {q} {} {1}",
		`back\slash \n "quoted"`,
	} {
		m.setHeader(text)
		m.waitForScreen(text[:min(len(text), 30)])
	}
	require.NoFileExists(t, marker)
	m.pressKey("Enter")
	require.Equal(t, "id-alpha", m.waitForChoice().RowID)
}

func recentMenu(ticketID model.TicketID) Menu {
	return Menu{Kind: DirectoryMenu, TicketID: ticketID, Mode: recentMode}
}

// awkwardTickets are IDs with characters that fzf, the shell or a path
// treats in a special way.
var awkwardTickets = []model.TicketID{"group/project#5", "a{q}b", "{}", "{1}", `\{q}`, "{{q}'{+f}", "a'b\"$(c)`d`", "https://example.com/browse/PROJ-1?a=b&c=d", "-h", "a, b)+abort"}

func TestDirectoryMenuPassesAnyTicketToItsCommandAsItIs(t *testing.T) {
	t.Parallel()
	for _, ticketID := range awkwardTickets {
		m := openMenu(t, recentMenu(ticketID), "of "+string(ticketID))
		m.typeText("of")
		m.waitForScreen("> of")
		m.pressKey("Enter")
		require.NotEmpty(t, m.waitForChoice().RowID, "%q", ticketID)
	}
}

func TestListPassesAnyRowIDToThePreviewAsItIs(t *testing.T) {
	t.Parallel()
	for _, ticketID := range awkwardTickets {
		m := openMenu(t, testList, "beta row")
		m.setRows(testRow(string(ticketID)))
		m.waitForScreen(previewPrefix + "id-" + string(ticketID))
		m.pressKey("Enter")
		require.Equal(t, "id-"+string(ticketID), m.waitForChoice().RowID)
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
	m := openMenu(t, testList, testHint)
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
	m := openMenu(t, testList, "beta row")
	m.pressKey("Tab")
	m.typeText("beta")
	m.waitForScreen(previewPrefix + "id-beta")
	m.pressKey("Enter")

	require.Equal(t, Choice{Key: Enter, Query: "beta", RowID: "id-beta", Position: 1}, m.waitForChoice())
}

func TestCtrlXEndsAListWithTheTypedTextAndTheChosenRow(t *testing.T) {
	t.Parallel()
	m := openMenu(t, headerList, "beta row")
	require.Contains(t, footerLine(m.screen()), "Ctrl-X "+ctrlXWords)
	m.typeText("bet")
	m.waitForScreen("1/2")
	m.pressKey("C-x")

	require.Equal(t, Choice{Key: CtrlX, Query: "bet", RowID: "id-beta", Position: 1}, m.waitForChoice())
}

func TestAltPEndsAListWithTheTypedTextAndTheChosenRow(t *testing.T) {
	t.Parallel()
	m := openMenu(t, headerList, "beta row")
	require.Contains(t, footerLine(m.screen()), "Alt-P "+altPWords)
	m.typeText("row")
	m.waitForScreen("2/2")
	m.pressKey("Down")
	m.waitForScreen(previewPrefix + "id-beta")
	m.pressKey("M-p")

	require.Equal(t, Choice{Key: AltP, Query: "row", RowID: "id-beta", Position: 2}, m.waitForChoice())
}

func TestKeyWithoutWordsEndsAListAndHasNoHint(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		key   Key
		shown string
	}{
		"M-n": {key: AltN, shown: "Alt-N"},
		"M-t": {key: AltT, shown: "Alt-T"},
	} {
		m := openMenu(t, headerList, "beta row")
		require.NotContains(t, footerLine(m.screen()), test.shown)
		m.typeText("row")
		m.waitForScreen("2/2")
		m.pressKey("Down")
		m.waitForScreen(previewPrefix + "id-beta")
		m.pressKey(name)

		require.Equal(t, Choice{Key: test.key, Query: "row", RowID: "id-beta", Position: 2}, m.waitForChoice())
	}
}

func TestCtrlXReturnsThePositionAmongTheMatchingRows(t *testing.T) {
	t.Parallel()
	m := openMenu(t, headerList, "beta row")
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
	m := openMenu(t, headerList, "beta row")
	m.typeText("nothing")
	m.waitForScreen("0/2")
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
		shown := testList
		shown.Query, shown.Position = test.query, test.position
		m := openMenu(t, shown, previewPrefix+test.rowID)
		m.pressKey("Enter")
		require.Equal(t, Choice{Key: Enter, Query: test.query, RowID: test.rowID, Position: test.shown}, m.waitForChoice(), "%+v", test)
	}
}

func TestListOpensWithTheCursorOnTheRow(t *testing.T) {
	t.Parallel()
	const otherID = "id-it's {q} 50%"
	rows := []string{testRow("alpha"), testRow("beta"), testRow("gamma"), otherID + testSeparator + "other"}
	for _, test := range []struct {
		query    string
		position int
		rowID    string
		want     Choice
	}{
		{position: 1, rowID: "id-gamma", want: Choice{RowID: "id-gamma", Position: 3}},
		{position: 3, rowID: "id-alpha", want: Choice{RowID: "id-alpha", Position: 1}},
		{position: 2, rowID: otherID, want: Choice{RowID: otherID, Position: 4}},
		{query: "!beta", position: 3, rowID: "id-gamma", want: Choice{RowID: "id-gamma", Position: 2}},
		{query: "!beta", position: 2, rowID: "id-beta", want: Choice{RowID: "id-gamma", Position: 2}},
		{query: "!beta", position: 1, rowID: "id-beta", want: Choice{RowID: "id-alpha", Position: 1}},
		{query: "!alpha", position: 0, rowID: "id-alpha", want: Choice{RowID: "id-beta", Position: 1}},
		{position: 2, rowID: "id-gam", want: Choice{RowID: "id-beta", Position: 2}},
	} {
		shown := Menu{Kind: ListMenu, Query: test.query, Position: test.position, RowID: test.rowID}
		m := openMenuWithRows(t, shown, previewPrefix+test.want.RowID, rows...)
		m.pressKey("Enter")
		test.want.Key, test.want.Query = Enter, test.query
		require.Equal(t, test.want, m.waitForChoice(), "%+v", test)
	}
}

func TestCursorAtAStartRowFollowsTheRow(t *testing.T) {
	t.Parallel()
	shown := testList
	shown.Position, shown.RowID = 1, "id-alpha"
	m := openMenu(t, shown, previewPrefix+"id-alpha")
	m.setRows(testRow("beta"), testRow("gamma"), testRow("alpha"))
	m.waitForOrder("beta", "gamma", "alpha")
	m.pressKey("Enter")

	require.Equal(t, Choice{Key: Enter, RowID: "id-alpha", Position: 3}, m.waitForChoice())
}

func TestCursorAtAStartPositionFollowsItsRowAndCanMove(t *testing.T) {
	t.Parallel()
	shown := testList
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

// openLoadingMenu opens a list at its second row. The list has no rows yet.
func openLoadingMenu(t *testing.T) menu {
	t.Helper()
	shown := headerList
	shown.Position = 2
	return openMenuWithRows(t, shown, infoHeader)
}

// setFirstRows gives the list its rows some time after a key press. The rows
// are alpha, beta and gamma.
func (m menu) setFirstRows() {
	m.t.Helper()
	time.Sleep(quietPeriod)
	require.NoFileExists(m.t, filepath.Join(m.recordDir, resultFileName), "the key waits for the rows")
	m.setRows(testRow("alpha"), testRow("beta"), testRow("gamma"))
}

func TestKeyDuringTheLoadTakesTheRowAtTheStartPosition(t *testing.T) {
	t.Parallel()
	for name, key := range map[string]Key{"Enter": Enter, "C-x": CtrlX, "M-Enter": AltEnter, "M-p": AltP, "M-n": AltN, "M-t": AltT} {
		m := openLoadingMenu(t)
		m.pressKey(name)
		m.setFirstRows()

		require.Equal(t, Choice{Key: key, RowID: "id-beta", Position: 2}, m.waitForChoice())
	}
}

func TestTextTypedDuringTheLoadCancelsTheStartPosition(t *testing.T) {
	t.Parallel()
	m := openLoadingMenu(t)
	m.pasteAndPress("row", "Enter")
	m.setFirstRows()

	require.Equal(t, Choice{Key: Enter, Query: "row", RowID: "id-alpha", Position: 1}, m.waitForChoice())
}

func TestEscDuringTheLoadEndsTheWaitAndThenTheMenu(t *testing.T) {
	t.Parallel()
	m := openLoadingMenu(t)
	m.pressKey("Enter")
	m.pressKey("Escape")
	m.setFirstRows()
	m.waitForScreen(previewPrefix + "id-beta")
	m.pressKey("Escape")

	require.Equal(t, Esc, m.waitForChoice().Key)
}

func TestListWithoutRowsEndsOnEsc(t *testing.T) {
	t.Parallel()
	m := openLoadingMenu(t)
	m.pressKey("Escape")

	require.Equal(t, Choice{Key: Esc}, m.waitForChoice())
}

func TestKeyRightAfterAPasteWaitsForALoadOfTheOpenList(t *testing.T) {
	t.Parallel()
	for name, key := range map[string]Key{"Enter": Enter, "C-x": CtrlX, "M-Enter": AltEnter, "M-p": AltP, "M-n": AltN, "M-t": AltT} {
		m := openMenu(t, headerList, "beta row")
		m.setRowsSlowly(testRow("beta"), testRow("gamma"), testRow("beta-new"))
		m.pasteAndPress("new", name)

		require.Equal(t, Choice{Key: key, Query: "new", RowID: "id-beta-new", Position: 1}, m.waitForChoice())
	}
}

func TestStartPositionWorksWithSpecialCharactersInTheQuery(t *testing.T) {
	t.Parallel()
	for _, query := range []string{"row | it's", "row | {q}", "row | a)+abort", `row | \n\`, "row | $HOME", "!nothing"} {
		shown := testList
		shown.Query, shown.Position = query, 2
		m := openMenu(t, shown, previewPrefix+"id-beta")
		m.pressKey("Enter")

		require.Equal(t, Choice{Key: Enter, Query: query, RowID: "id-beta", Position: 2}, m.waitForChoice())
	}
}

func TestCtrlXAltPAltNAndAltTDoNotEndAMenuWithoutThem(t *testing.T) {
	t.Parallel()
	m := openMenu(t, testList, "beta row")
	m.pressKey("C-x")
	m.pressKey("M-p")
	m.pressKey("M-n")
	m.pressKey("M-t")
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

// barWidth returns the number of cells that the bar of an alert menu fills.
func (m menu) barWidth() int {
	m.t.Helper()
	bar := regexp.MustCompile(`\x1b\[48;5;160m([^\x1b]*)\x1b`).FindStringSubmatch(m.screenWithColors())
	if bar == nil {
		return 0
	}
	require.Contains(m.t, bar[1], alertHeader)
	return len(bar[1])
}

func TestAlertMenuShowsItsHeaderAsABarOfTheFullWidth(t *testing.T) {
	t.Parallel()
	m := openMenu(t, testAlert, alertHeader)
	require.Equal(t, menuWidth-frameWidth-alertBarMargin, m.barWidth())
	m.tmux("resize-window", "-x", strconv.Itoa(menuWidth/2))
	m.waitFor("a narrower bar", func(string) bool { return m.barWidth() == menuWidth/2-frameWidth-alertBarMargin })
	m.waitForScreen(previewPrefix + "id-alpha")
	screen := m.screen()
	require.Less(t, strings.Index(screen, alertHeader), strings.Index(screen, testHeader))
	require.Less(t, strings.Index(screen, "beta row"), strings.Index(screen, previewPrefix), "the preview is below the rows")
	require.True(t, strings.HasPrefix(m.screenWithColors(), "\x1b[38;5;160m"+borderCorner), "the frame is red")
	require.Contains(t, screen, "Esc "+escWords)
}

func TestAlertMenuIgnoresTextAndTheOtherKeysThatCloseFzf(t *testing.T) {
	t.Parallel()
	m := openMenu(t, testAlert, previewPrefix+"id-alpha")
	m.typeText("beta")
	for _, key := range []string{"C-d", "C-g", "C-q", "C-z", "Tab", "M-Enter"} {
		m.pressKey(key)
	}
	m.pressKey("Down")
	m.waitForScreen(previewPrefix + "id-beta")
	screen := m.screen()
	require.Contains(t, screen, "alpha row")
	require.Contains(t, screen, "beta row")
	require.Equal(t, 2, strings.Count(screen, "beta"), "only the row and its preview")
	m.pressKey("Enter")
	require.Equal(t, Choice{Key: Enter, RowID: "id-beta"}, m.waitForChoice())
}

func TestAlertMenuEndsOnEscAndCtrlC(t *testing.T) {
	t.Parallel()
	for name, key := range map[string]Key{"Escape": Esc, "C-c": Interrupt} {
		m := openMenu(t, testAlert, "beta row")
		m.pressKey(name)
		require.Equal(t, key, m.waitForChoice().Key)
	}
}

func TestNoticeShowsOnlyItsHeaderAndTheKeys(t *testing.T) {
	t.Parallel()
	m := openMenu(t, testNotice, "Esc "+escWords)
	m.waitForScreen(alertHeader)
	require.Zero(t, m.barWidth())
	screen := m.screen()
	for _, text := range []string{testPrompt, previewPrefix, borderCorner, "0/0"} {
		require.NotContains(t, screen, text)
	}
	m.typeText("beta")
	for _, key := range []string{"C-d", "C-g", "C-q", "C-z", "Tab", "M-Enter"} {
		m.pressKey(key)
	}
	m.pressKey("Enter")
	require.Equal(t, Choice{Key: Enter}, m.waitForChoice())
}

func TestNoticeEndsOnEscAndCtrlC(t *testing.T) {
	t.Parallel()
	for name, key := range map[string]Key{"Escape": Esc, "C-c": Interrupt} {
		m := openMenu(t, testNotice, alertHeader)
		m.pressKey(name)
		require.Equal(t, key, m.waitForChoice().Key)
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
	for wanted, menu := range map[error]Menu{
		errBadMenu:            {Mode: recentMode},
		model.ErrMissingInput: {Kind: DirectoryMenu, TicketID: testTicket},
	} {
		_, _, err = runner.arguments(testPrompt, testHint, nil, testKeys, menu)
		require.ErrorIs(t, err, wanted, "%+v", menu)
	}
}

func TestArgumentsRejectABadKey(t *testing.T) {
	t.Parallel()
	runner, err := New(testConfig("/bin/mm"))
	require.NoError(t, err)
	_, _, err = runner.arguments(testPrompt, testHint, nil, []KeyHint{{Key: Enter, Words: "choose"}, {Key: Key(0), Words: "nothing"}}, testList)
	require.ErrorIs(t, err, errUnknownKey)
}

func TestNewRejectsABadConfig(t *testing.T) {
	t.Parallel()
	good := testConfig("/bin/mm")
	_, err := New(good)
	require.NoError(t, err)

	for _, drop := range []func(*Commands){
		func(c *Commands) { c.Preview = nil },
		func(c *Commands) { c.Directories = nil },
	} {
		missing := good
		drop(&missing.Commands)
		_, err = New(missing)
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

// setRows makes the run helper give the rows to the list. The rename makes
// the file appear whole.
func (m menu) setRows(rows ...string) {
	m.t.Helper()
	path := filepath.Join(m.recordDir, rowsFileName)
	require.NoError(m.t, os.WriteFile(path+".new", []byte(headerID+testSeparator+testHeader+"\n"+strings.Join(rows, "\n")+"\n"), 0o600))
	require.NoError(m.t, os.Rename(path+".new", path))
}

// setHeader makes the run helper give the header lines to the list.
func (m menu) setHeader(lines ...string) {
	m.t.Helper()
	content, err := json.Marshal(lines)
	require.NoError(m.t, err)
	path := filepath.Join(m.recordDir, headerFileName)
	require.NoError(m.t, os.WriteFile(path+".new", content, 0o600))
	require.NoError(m.t, os.Rename(path+".new", path))
}

// setRowsSlowly is setRows with a slow load. It returns during the load.
func (m menu) setRowsSlowly(rows ...string) {
	m.t.Helper()
	m.createFile(slowFileName)
	m.setRows(rows...)
	m.waitFor("the slow load started", func(string) bool {
		_, err := os.Stat(filepath.Join(m.recordDir, slowFileName))
		return errors.Is(err, os.ErrNotExist)
	})
}

func (m menu) createFile(name string) {
	m.t.Helper()
	require.NoError(m.t, os.WriteFile(filepath.Join(m.recordDir, name), nil, 0o600))
}

func (m menu) loads() int {
	m.t.Helper()
	content, err := os.ReadFile(filepath.Join(m.recordDir, loadsFileName))
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	require.NoError(m.t, err)
	return strings.Count(string(content), "\n")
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
	for _, shown := range []Menu{testList, headerList} {
		m := openMenu(t, shown, " row")
		m.setRows(testRow("delta"))
		m.waitForScreen("delta row")
		m.pressKey("Enter")
		require.Equal(t, "id-delta", m.waitForChoice().RowID)
	}
}

func TestTypedTextSurvivesARefresh(t *testing.T) {
	t.Parallel()
	m := openMenu(t, testList, "beta row")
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
	m := openMenu(t, testList, "beta row")
	m.waitForScreen(previewPrefix + "id-alpha")
	m.setRows(testRow("beta"), testRow("alpha"))
	m.waitForOrder("beta", "alpha")
	m.waitForScreen(previewPrefix + "id-beta")
	m.pressKey("Enter")

	require.Equal(t, "id-beta", m.waitForChoice().RowID)
}

func TestCursorFollowsItsRowAfterAMove(t *testing.T) {
	t.Parallel()
	m := openMenu(t, testList, "beta row")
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

func TestListLoadsItsRowsOnceForEachSetRows(t *testing.T) {
	t.Parallel()
	m := openMenu(t, testList, "beta row")
	time.Sleep(quietPeriod)
	require.Zero(t, m.loads(), "the first rows need no load")

	for i, name := range []string{"delta", "epsilon"} {
		m.setRows(testRow(name))
		m.waitForScreen(name + " row")
		time.Sleep(quietPeriod)
		require.Equal(t, i+1, m.loads())
	}
}

func TestListShowsRowsThatArriveDuringALoad(t *testing.T) {
	t.Parallel()
	m := openMenu(t, testList, "beta row")
	m.pressKey("Down")
	m.waitForScreen(previewPrefix + "id-beta")
	m.setRowsSlowly(testRow("delta"))
	require.Contains(t, m.screen(), "beta row", "the old rows stay during the load")
	m.setRows(testRow("epsilon"))
	m.waitForScreen("epsilon row")
	require.Equal(t, 2, m.loads())
}

func TestCurrentRowIsTheRowUnderTheCursor(t *testing.T) {
	t.Parallel()
	m := openMenu(t, testList, "beta row")
	waitForCurrent := func(want string) {
		m.waitFor("the current row "+want, func(string) bool {
			rowID, err := os.ReadFile(filepath.Join(m.recordDir, currentFileName))
			return err == nil && string(rowID) == want
		})
	}
	waitForCurrent("id-alpha")
	m.pressKey("Down")
	waitForCurrent("id-beta")
	m.typeText("nothing matches")
	waitForCurrent("")
}

func TestRefreshPreviewRunsOnlyThePreviewAgain(t *testing.T) {
	t.Parallel()
	m := openMenu(t, testList, "beta row")
	m.waitForScreen(previewTimeMark)
	first := m.requireShownNumber(m.screen(), previewTimeMark)
	time.Sleep(quietPeriod)
	require.Equal(t, first, m.requireShownNumber(m.screen(), previewTimeMark), "without a request")
	m.createFile(refreshFileName)
	m.waitFor("a new preview", func(screen string) bool {
		shown, ok := shownNumber(screen, previewTimeMark)
		return ok && shown != first
	})
	require.Zero(t, m.loads())
}

func TestRunReturnsAfterItsUpdateFunction(t *testing.T) {
	t.Parallel()
	m := openMenu(t, testList, "beta row")
	m.pressKey("Escape")
	m.waitForChoice()
	require.FileExists(t, filepath.Join(m.recordDir, updateEndFileName))
}

func TestRequestBeforeFzfListensIsRepeated(t *testing.T) {
	t.Parallel()
	list, err := newList(testSeparator)
	require.NoError(t, err)
	t.Cleanup(func() { _ = list.close() })
	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	refreshed := make(chan error, 1)
	go func() { refreshed <- list.RefreshPreview(ctx) }()
	time.Sleep(2 * requestPeriod)

	listener, err := net.Listen("unix", list.socketPath())
	require.NoError(t, err)
	actions := make(chan string, 10)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		body, _ := io.ReadAll(request.Body)
		actions <- string(body)
		if len(actions) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
		}
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	require.NoError(t, <-refreshed)
	require.Len(t, actions, 2, "the refused request is repeated once")
}

func TestDirectoryOfAListIsPrivateAndGoesWithTheList(t *testing.T) {
	t.Parallel()
	list, err := newList(testSeparator)
	require.NoError(t, err)
	info, err := os.Stat(list.dir)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o700), info.Mode().Perm())
	require.NoError(t, list.close())
	require.NoDirExists(t, list.dir)
}

func TestListWithoutASocketIsAnErrorThatNamesTheCause(t *testing.T) {
	t.Parallel()
	programPath, err := os.Executable()
	require.NoError(t, err)
	rootDir := t.TempDir()
	longDir := filepath.Join(rootDir, strings.Repeat("d", maxSocketPathLength))
	require.NoError(t, os.Mkdir(longDir, 0o700))
	for tempDir, want := range map[string]string{
		longDir:                           "TMPDIR",
		filepath.Join(rootDir, "missing"): "no such file",
	} {
		ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
		defer cancel()
		recordDir := t.TempDir()
		command := exec.CommandContext(ctx, programPath, runMarker, recordDir, strconv.Itoa(int(testList.Kind)), string(testList.Mode), "", "", "0", "")
		command.Env = []string{"PATH=" + os.Getenv("PATH"), "TMPDIR=" + tempDir}
		require.NoError(t, command.Run())
		content, err := os.ReadFile(filepath.Join(recordDir, resultFileName))
		require.NoError(t, err)
		var result runResult
		require.NoError(t, json.Unmarshal(content, &result))
		require.Contains(t, result.Error, "updates of the list")
		require.Contains(t, result.Error, want)
	}
	entries, err := os.ReadDir(longDir)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestPreviewArgumentsStandBetweenTheCommandAndTheSizes(t *testing.T) {
	t.Parallel()
	runner, err := New(testConfig("/mm"))
	require.NoError(t, err)
	for _, kind := range []MenuKind{ListMenu, AlertMenu} {
		args, _, err := runner.arguments(testPrompt, testHint, nil, testKeys, Menu{Kind: kind, PreviewArguments: []string{"--more", "a b"}})
		require.NoError(t, err)
		want := "--preview=" + shellLine([]string{"/mm", previewMarker, "--more", "a b"}) + " " + previewWidthArgument
		require.True(t, slices.ContainsFunc(args, func(arg string) bool { return strings.HasPrefix(arg, want) }), "%q", args)
	}
}
