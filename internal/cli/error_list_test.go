package cli

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const oneErrorTitle = "THERE IS 1 ERROR:"

func TestPickerShowsABadRequestUntilEnterDismissesIt(t *testing.T) {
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
		other.waitFor(t, "the status line shows "+count, func() bool { return strings.Contains(other.terminal(t), "  "+count+"  ") })
	}
	f.appendBadLine(t, "not JSON")
	waitForCount("1 error")

	f.sendKeys(t, prefixKey, popupKey)
	f.waitForTexts(t, oneErrorTitle, damagedText, "Raw data", "not JSON")
	require.NotContains(t, f.terminal(t), createCommandText)
	f.appendBadLine(t, `{"event":"end"}`)
	waitForCount("2 errors")
	f.sendKeys(t, "Enter")
	f.waitForRows(t)
	other.waitFor(t, "the new error stays", func() bool { return strings.Contains(other.terminal(t), "  1 error  ") })
	f.sendKeys(t, "Escape")
	f.waitForClosedPopup(t)

	f.sendKeys(t, prefixKey, popupKey)
	f.waitForTexts(t, oneErrorTitle, "the data is not complete")
	require.NotContains(t, f.terminal(t), damagedText)
	f.sendKeys(t, "Escape")
	f.waitForRows(t)
	f.sendKeys(t, "Escape")
	f.waitForClosedPopup(t)

	f.sendKeys(t, prefixKey, popupKey)
	f.waitForTexts(t, oneErrorTitle)
	f.sendKeys(t, "-l", "text")
	f.sendKeys(t, "Enter")
	pressed := time.Now()
	f.waitForRows(t)
	other.waitFor(t, "the red count goes away", func() bool { return !strings.Contains(other.terminal(t), "1 error") })
	require.Less(t, time.Since(pressed), checkedChangeDelay)
}
