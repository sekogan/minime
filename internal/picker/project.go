package picker

import (
	"path/filepath"
	"unicode/utf8"

	"github.com/sekogan/minime/internal/model"
)

// maximumProjectWidth is the most cells of the project column. A longer
// project name is cut.
const maximumProjectWidth = 8

// projectName returns the project name of a work directory. It is the
// last element of the path.
func projectName(workDir string) string {
	return cleanLine(filepath.Base(workDir))
}

// projectNames returns the project name of each of the sessions.
func (l *List) projectNames(sessions []model.Session) map[model.SessionID]string {
	names := make(map[model.SessionID]string, len(sessions))
	for _, session := range sessions {
		names[session.ID] = projectName(session.WorkDir)
	}
	return names
}

// projectColumn returns the column of the project names. It is as wide
// as the longest of the names. It is never narrower than its header and
// never wider than maximumProjectWidth.
func projectColumn(names map[model.SessionID]string) column {
	width := utf8.RuneCountInString(projectHeader)
	for _, name := range names {
		width = max(width, utf8.RuneCountInString(name))
	}
	return column{name: projectHeader, width: min(width, maximumProjectWidth), text: func(cells rowCells) string { return cells.project }}
}
