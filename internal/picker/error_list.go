package picker

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/sekogan/minime/internal/model"
)

const (
	errorSessionWidth = 18
	timesWidth        = 5
	timesHeader       = "TIMES"
	sessionHeader     = "SESSION"
	errorTextHeader   = "ERROR"
	timesColor        = "\x1b[1m"
	// windowNamePrefix starts every name of Screen.WindowNames. A row leaves it
	// out.
	windowNamePrefix  = "mm-"
	previewLabelWidth = 9
)

// ErrorLog keeps the errors of the sessions that the user must see.
type ErrorLog interface {
	// List returns the errors that are recent at now, the newest first.
	List(ctx context.Context, now time.Time) ([]model.UserFacingError, error)
	// Dismiss removes the errors that an earlier List returned. An error that
	// happened again since then stays. Dismiss also brings the number of errors
	// in the status line up to date.
	Dismiss(ctx context.Context, listed []model.UserFacingError, now time.Time) error
}

var errorListKeys = []KeyHint{
	{Key: KeyEnter, Words: "dismiss all"},
	{Key: KeyEsc, Words: "later"},
	{Key: KeyCtrlC},
}

// showErrors shows the recent errors and dismisses them if the user presses
// Enter. Without errors it shows nothing. isClosed reports whether the user
// closed the picker.
func (p *Picker) showErrors(ctx context.Context, now func() time.Time) (isClosed bool, err error) {
	openedAt := now()
	listed, err := p.errorLog.List(ctx, openedAt)
	if err != nil {
		return false, fmt.Errorf("cannot show the errors of the sessions: %w", err)
	}
	if len(listed) == 0 {
		return false, nil
	}
	rows, err := p.list.errorRows(ctx, listed, openedAt)
	if err != nil {
		return false, fmt.Errorf("cannot show the errors of the sessions: %w", err)
	}
	choice, err := p.chooser.Run(ctx, "", "", []string{errorListTitle(len(listed))}, errorListKeys, Menu{Kind: ErrorList}, func(ctx context.Context, open OpenList) {
		_ = open.SetRows(ctx, rows)
	})
	if err != nil {
		return false, fmt.Errorf("cannot show the errors of the sessions: %w", err)
	}
	switch choice.Key {
	case KeyEnter:
		err = p.errorLog.Dismiss(ctx, listed, now())
		if err != nil {
			return false, fmt.Errorf("cannot dismiss the errors of the sessions: %w", err)
		}
		return false, nil
	case KeyEsc:
		return false, nil
	case KeyCtrlC:
		return true, nil
	}
	return false, fmt.Errorf("%w: key %d", errBadChoice, choice.Key)
}

func errorListTitle(count int) string {
	if count == 1 {
		return "THERE IS 1 ERROR:"
	}
	return fmt.Sprintf("THERE ARE %d ERRORS:", count)
}

// errorRows returns the rows of the error list in the format of OpenList. They
// are in the order of the errors. The ages are those at now.
func (l *List) errorRows(ctx context.Context, listed []model.UserFacingError, now time.Time) (string, error) {
	senders, err := l.errorSenders(ctx, listed)
	if err != nil {
		return "", err
	}
	header := joinColumns(alignRight(ageHeader, ageWidth), fit(sessionHeader, errorSessionWidth), timesHeader, errorTextHeader)
	var text strings.Builder
	err = writeRow(&text, row{text: paint(quietColor, header)})
	if err != nil {
		return "", err
	}
	for i, userFacingError := range listed {
		times := ""
		if userFacingError.Count > 1 {
			times = fmt.Sprintf("%dx", userFacingError.Count)
		}
		err = writeRow(&text, row{
			id: errorRowID(errorPreview(userFacingError, senders[i], now)),
			text: joinColumns(
				paint(quietColor, alignRight(age(userFacingError.LastAt, now), ageWidth)),
				fit(senders[i].name, errorSessionWidth),
				paint(timesColor, alignRight(times, timesWidth)),
				cleanLine(userFacingError.Text),
			),
		})
		if err != nil {
			return "", err
		}
	}
	return text.String(), nil
}

// errorSender tells where an error comes from. Both texts are clean.
type errorSender struct {
	// name is the name of the session. If the session is not known or is gone,
	// name is "window" and the short name of the window.
	name   string
	window string
}

// errorSenders returns the sender of each error. A window that is gone has the
// ID of its instance as its name.
func (l *List) errorSenders(ctx context.Context, listed []model.UserFacingError) ([]errorSender, error) {
	windowNames, err := l.screen.WindowNames(ctx)
	if err != nil {
		return nil, err
	}
	names, err := l.sessionNames(ctx, nil)
	if err != nil {
		return nil, err
	}
	senders := make([]errorSender, 0, len(listed))
	for _, userFacingError := range listed {
		windowName, ok := windowNames[userFacingError.InstanceID]
		sender := errorSender{window: cleanLine(windowName)}
		if !ok {
			windowName = string(userFacingError.InstanceID)
			sender.window = cleanLine(windowName) + ", closed"
		}
		sender.name = "window " + cleanLine(strings.TrimPrefix(windowName, windowNamePrefix))
		if userFacingError.SessionID != "" {
			session, err := l.store.SessionByID(ctx, userFacingError.SessionID)
			switch {
			case err == nil:
				sender.name = cleanNameOrID(sessionDisplayName(session, names.paneTitles), session.ID)
			case !errors.Is(err, model.ErrNotFound):
				return nil, err
			}
		}
		senders = append(senders, sender)
	}
	return senders, nil
}

// errorPreview returns the clean text of the preview of the error.
func errorPreview(userFacingError model.UserFacingError, sender errorSender, now time.Time) string {
	happened := "once"
	if userFacingError.Count > 1 {
		happened = fmt.Sprintf("%d times", userFacingError.Count)
	}
	lines := []string{
		cleanLine(userFacingError.Text),
		"",
		previewField("Session", sender.name),
		previewField("Window", sender.window),
		previewField("Happened", happened+", last "+age(userFacingError.LastAt, now)+" ago"),
	}
	if userFacingError.Cause != "" {
		indent := "\n" + strings.Repeat(" ", previewLabelWidth+len(columnGap))
		lines = append(lines, previewField("Cause", strings.ReplaceAll(cleanText(userFacingError.Cause), "\n", indent)))
	}
	rawData := cleanLine(userFacingError.RawData)
	if userFacingError.RawData == "" {
		rawData = "an empty line"
	}
	return strings.Join(append(lines, previewField("Raw data", rawData)), "\n")
}

func previewField(label, value string) string {
	return paint(quietColor, fit(label, previewLabelWidth)) + columnGap + value
}
