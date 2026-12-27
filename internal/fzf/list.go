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
	"path/filepath"
	"strings"
	"time"
)

const (
	listDirPattern = "mm-fzf-*"
	socketName     = "fzf.sock"
	rowsName       = "rows"
	headerName     = "header"
	newFileSuffix  = ".new"
	filePerm       = 0o600
	// maxSocketPathLength is the limit of Linux.
	maxSocketPathLength = 107
	// noAPIKey turns off a key of the user. fzf would ask for it.
	noAPIKey      = "FZF_API_KEY="
	actionURL     = "http://fzf/"
	stateURL      = actionURL + "?limit=0"
	requestPeriod = 5 * time.Millisecond
)

var errRefused = errors.New("fzf refused a request")

// List is an open list. It ends when its menu closes. Every method waits
// until fzf answers or the context ends.
type List struct {
	// dir holds the rows, the header and the socket of fzf. Only the user can open it.
	dir            string
	fieldSeparator string
	client         *http.Client
	// firstRows is the standard input of fzf. It is nil after the first
	// SetRows. fzf counts as loading until it closes. So a key that waits for
	// the rows also waits for the first ones.
	firstRows io.WriteCloser
}

// state is a part of the state that fzf reports in JSON.
type state struct {
	// Reading is true until fzf has loaded all rows.
	Reading bool `json:"reading"`
	// Current is nil if no row matches the typed text.
	Current *struct {
		Text string `json:"text"`
	} `json:"current"`
}

func newList(fieldSeparator string) (*List, error) {
	dir, err := os.MkdirTemp("", listDirPattern)
	if err != nil {
		return nil, err
	}
	l := &List{dir: dir, fieldSeparator: fieldSeparator}
	if len(l.socketPath()) > maxSocketPathLength {
		return nil, errors.Join(fmt.Errorf("%w: %q", errLongSocketPath, l.socketPath()), l.close())
	}
	l.client = &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", l.socketPath())
		},
	}}
	return l, nil
}

func (l *List) socketPath() string {
	return filepath.Join(l.dir, socketName)
}

func (l *List) close() error {
	return os.RemoveAll(l.dir)
}

// SetRows shows the rows in place of the old ones. The text is the header
// line and then one line for each row. fzf cuts a row that is wider than
// the list. The preview shows again too.
func (l *List) SetRows(ctx context.Context, rows string) error {
	if l.firstRows != nil {
		_, err := io.WriteString(l.firstRows, rows)
		err = errors.Join(err, l.firstRows.Close())
		l.firstRows = nil
		return err
	}
	return l.actOnText(ctx, "reload-sync", rowsName, rows)
}

// SetHeader shows the lines in place of the header lines of Run. No line
// removes the header. It must come after the first SetRows. The cursor and the
// preview stay.
func (l *List) SetHeader(ctx context.Context, lines []string) error {
	text := ""
	if len(lines) > 0 {
		text = headerText(lines)
	}
	return l.actOnText(ctx, "transform-header", headerName, text)
}

// actOnText runs an action of fzf that takes a text from a command. The text
// goes through the file with this name in the directory of the list. fzf and
// the shell replace nothing in the text. A running command never reads a half
// text.
func (l *List) actOnText(ctx context.Context, action, name, text string) error {
	err := l.waitForLoad(ctx)
	if err != nil {
		return err
	}
	path := filepath.Join(l.dir, name)
	newPath := path + newFileSuffix
	err = os.WriteFile(newPath, []byte(text), filePerm)
	if err != nil {
		return err
	}
	err = os.Rename(newPath, path)
	if err != nil {
		return err
	}
	return l.act(ctx, action+":cat "+shellLine([]string{path}))
}

// CurrentRow returns the ID of the row under the cursor. It is empty if no
// row matches the typed text.
func (l *List) CurrentRow(ctx context.Context) (string, error) {
	current, err := l.state(ctx)
	if err != nil || current.Current == nil {
		return "", err
	}
	rowID, _, _ := strings.Cut(current.Current.Text, l.fieldSeparator)
	return rowID, nil
}

// RefreshPreview runs the preview command for the current row again.
func (l *List) RefreshPreview(ctx context.Context) error {
	return l.act(ctx, "refresh-preview")
}

// waitForLoad waits until fzf has loaded the last rows. fzf may drop an
// action that arrives before that.
func (l *List) waitForLoad(ctx context.Context) error {
	for {
		current, err := l.state(ctx)
		if err != nil || !current.Reading {
			return err
		}
		err = wait(ctx)
		if err != nil {
			return err
		}
	}
}

func (l *List) act(ctx context.Context, action string) error {
	_, err := l.request(ctx, http.MethodPost, actionURL, action)
	return err
}

func (l *List) state(ctx context.Context) (state, error) {
	answer, err := l.request(ctx, http.MethodGet, stateURL, "")
	if err != nil {
		return state{}, err
	}
	var current state
	err = json.Unmarshal(answer, &current)
	if err != nil {
		return state{}, fmt.Errorf("%w: state: %w", errBadOutput, err)
	}
	return current, nil
}

// request repeats a failed request, because fzf opens its socket some time
// after its start.
func (l *List) request(ctx context.Context, method, url, body string) ([]byte, error) {
	for {
		answer, err := l.tryRequest(ctx, method, url, body)
		if err == nil {
			return answer, nil
		}
		waitErr := wait(ctx)
		if waitErr != nil {
			return nil, errors.Join(err, waitErr)
		}
	}
}

func (l *List) tryRequest(ctx context.Context, method, url, body string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, method, url, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	response, err := l.client.Do(request)
	if err != nil {
		return nil, err
	}
	answer, err := io.ReadAll(response.Body)
	err = errors.Join(err, response.Body.Close())
	if err == nil && response.StatusCode != http.StatusOK {
		err = fmt.Errorf("%w: %s", errRefused, response.Status)
	}
	return answer, err
}

func wait(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(requestPeriod):
		return nil
	}
}
