package cli

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const oneErrorTitle = "THERE IS 1 ERROR:"

// openErrors opens the popup of the errors and waits for the texts.
func (f pickerFixture) openErrors(t *testing.T, texts ...string) {
	t.Helper()
	f.sendKeys(t, prefixKey, errorsPopupKey)
	f.waitForTexts(t, append(texts, popupBorderCorner)...)
}

func TestErrorPopupShowsABadRequestUntilEnterDismissesIt(t *testing.T) {
	t.Parallel()
	const damagedText = "Cannot read a request: the data is damaged"
	f := newPickerFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*popupWaitTimeout)
	defer cancel()
	runTmux(t, f.socketPath, "set-option", "-g", "status-interval", "0")
	other := f
	other.attachTerminal(t)
	waitForCount := func(count string) {
		t.Helper()
		require.NoError(t, f.server.RefreshStatus(ctx))
		other.waitForTexts(t, " "+count+" (C-b e) ")
	}
	f.appendBadLine(t, "not JSON")
	waitForCount("1 error")

	f.openErrors(t, oneErrorTitle, damagedText, "Raw data", "not JSON", "Enter dismiss all", "Esc close")
	f.appendBadLine(t, `{"event":"end"}`)
	waitForCount("2 errors")
	f.sendKeys(t, "Enter")
	f.waitForClosedPopup(t)
	require.NotContains(t, f.terminal(t), createCommandText, "no other menu opens")
	other.waitForTexts(t, " 1 error (C-b e) ")

	for _, key := range []string{"Escape", "C-c"} {
		f.openErrors(t, oneErrorTitle, "the data is not complete")
		require.NotContains(t, f.terminal(t), damagedText)
		f.sendKeys(t, key)
		f.waitForClosedPopup(t)
	}

	f.openErrors(t, oneErrorTitle)
	f.sendKeys(t, "-l", "text")
	f.sendKeys(t, "Enter")
	pressed := time.Now()
	f.waitForClosedPopup(t)
	other.waitFor(t, "the red count goes away", func() bool { return !strings.Contains(other.terminal(t), "1 error") })
	require.Less(t, time.Since(pressed), checkedChangeDelay)
}

func TestErrorPopupWithoutErrorsSaysSoUntilAKeyClosesIt(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	for _, key := range []string{"Enter", "Escape", "C-c"} {
		f.openErrors(t, "There are no errors", "Esc close")
		require.NotContains(t, f.terminal(t), "dismiss")
		f.sendKeys(t, key)
		f.waitForClosedPopup(t)
	}
}

func TestPickerOpensOnTheSessionsAlthoughThereAreErrors(t *testing.T) {
	t.Parallel()
	f := newPickerFixture(t)
	f.appendBadLine(t, "not JSON")
	f.openErrors(t, oneErrorTitle)
	f.sendKeys(t, "Escape")
	f.waitForClosedPopup(t)
	f.openPopup(t)
	require.NotContains(t, f.terminal(t), oneErrorTitle)
	f.sendKeys(t, "Enter")
	f.waitForClosedPopup(t)
	f.openErrors(t, oneErrorTitle)
}
