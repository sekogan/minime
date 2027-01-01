package picker

import (
	"context"
	"slices"
	"strings"
	"time"
)

const (
	// checkInterval is the time between two checks of an open list.
	checkInterval = 500 * time.Millisecond
	// ageInterval is the time between two builds of the rows without a
	// change of the model. They find a new age and a new pane title.
	ageInterval = 10 * time.Second
	// comparedWidth and comparedHeight are the size of a compared preview. No
	// real one is larger. So the compared text holds all that the user sees.
	comparedWidth  = 1000
	comparedHeight = 1000
)

func (p *Picker) choose(ctx context.Context, prompt, hint string, header []string, keys []KeyHint, menu Menu, now func() time.Time, after func(time.Duration) <-chan time.Time) (Choice, error) {
	if menu.Kind == DirectoryMenu {
		return p.chooser.Run(ctx, prompt, hint, header, keys, menu, nil)
	}
	u := &updater{picker: p, menu: menu, header: header}
	return p.chooser.Run(ctx, prompt, hint, header, keys, menu, func(ctx context.Context, open OpenList) {
		u.run(ctx, open, now, after)
	})
}

// updater keeps an open list up to date.
type updater struct {
	picker *Picker
	menu   Menu
	// header holds the header lines that the list opened with. The lines of the
	// system status stand below them.
	header []string

	// rows are the rows that the list shows. version is the version of the
	// store before their build. ageTime is the time for which they show the
	// ages. So a change of the model that the list does not show leaves the
	// rows equal.
	rows    string
	version int64
	ageTime time.Time
	// systemStatusLines are the lines of the system status that the list shows.
	systemStatusLines []string
	// areSystemStatusLinesOld tells that the last update of these lines failed.
	areSystemStatusLinesOld bool

	// preview is the text of the last compared preview. It belongs to
	// previewRow.
	preview    string
	previewRow RowID
}

func (u *updater) run(ctx context.Context, open OpenList, now func() time.Time, after func(time.Duration) <-chan time.Time) {
	for {
		if !u.updateRows(ctx, open, now()) {
			u.updatePreview(ctx, open)
		}
		select {
		case <-ctx.Done():
			return
		case <-after(checkInterval):
		}
	}
}

// updateRows reports whether the list got new rows. After a failed refresh
// the rows show the stored model. After another failure the list keeps its rows
// and the next call tries again.
func (u *updater) updateRows(ctx context.Context, open OpenList, now time.Time) bool {
	version, versionErr := u.picker.store.Version(ctx)
	pending, pendingErr := u.picker.refresher.PendingInstances(ctx)
	isSameModel := versionErr == nil && pendingErr == nil && version == u.version && len(pending) == 0
	ageTime := u.ageTime
	if now.Sub(ageTime) >= ageInterval {
		ageTime = now
	}
	if isSameModel && ageTime.Equal(u.ageTime) {
		if u.areSystemStatusLinesOld {
			u.updateSystemStatusLines(ctx, open, now)
		}
		return false
	}
	_ = u.picker.refresher.Refresh(ctx, now)
	rows, err := u.picker.list.menuRows(ctx, u.menu, ageTime)
	if err != nil {
		return false
	}
	isNew := rows != u.rows
	if isNew && open.SetRows(ctx, rows) != nil {
		return false
	}
	u.rows, u.version, u.ageTime = rows, version, ageTime
	u.updateSystemStatusLines(ctx, open, now)
	return isNew
}

// updateSystemStatusLines changes the header only in the sessions view. After a
// failure the list keeps its lines and the next call tries again.
func (u *updater) updateSystemStatusLines(ctx context.Context, open OpenList, now time.Time) {
	if u.menu.Kind != MainList || u.menu.Mode != SessionsView {
		return
	}
	lines, err := u.picker.systemStatusLines(ctx, now)
	if err == nil && !slices.Equal(lines, u.systemStatusLines) {
		err = open.SetHeader(ctx, slices.Concat(u.header, lines))
	}
	u.areSystemStatusLinesOld = err != nil
	if err == nil {
		u.systemStatusLines = lines
	}
}

// updatePreview refreshes the preview if it differs from the last one of the
// same row. It also does so once after a move of the cursor, because it does
// not know what the menu showed then.
func (u *updater) updatePreview(ctx context.Context, open OpenList) {
	row, err := open.CurrentRow(ctx)
	if err != nil {
		return
	}
	if row == "" {
		u.previewRow = ""
		return
	}
	var preview strings.Builder
	err = u.picker.list.WritePreview(ctx, &preview, row, comparedWidth, comparedHeight, u.menu.ShownRemoved.Sessions, u.ageTime)
	if err != nil || row == u.previewRow && preview.String() == u.preview {
		return
	}
	if open.RefreshPreview(ctx) == nil {
		u.previewRow, u.preview = row, preview.String()
	}
}
