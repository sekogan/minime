package picker

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/sekogan/minime/internal/model"
)

// maximumProjectWidth is the most cells of the project column. A longer
// project name is cut.
const maximumProjectWidth = 8

// projectMaskWildcard stands for the project name in a project mask.
const projectMaskWildcard = "*"

var errBadProjectMask = errors.New(`a project mask must hold exactly one "*"`)

// ProjectMask finds the project name in the last element of a work
// directory. A mask is a prefix, a "*" and a suffix. An element matches
// if it starts with the prefix, ends with the suffix and has text
// between them. That text is the project name.
type ProjectMask struct {
	prefix string
	suffix string
}

// ParseProjectMasks returns the masks in the texts in their order. Each
// text holds exactly one "*". Every other character is a plain
// character. A text without exactly one "*" is an error.
func ParseProjectMasks(texts []string) ([]ProjectMask, error) {
	masks := make([]ProjectMask, 0, len(texts))
	for _, text := range texts {
		if strings.Count(text, projectMaskWildcard) != 1 {
			return nil, fmt.Errorf("%w: %q", errBadProjectMask, text)
		}
		prefix, suffix, _ := strings.Cut(text, projectMaskWildcard)
		masks = append(masks, ProjectMask{prefix: prefix, suffix: suffix})
	}
	return masks, nil
}

// match returns the project name in the element and reports whether
// the element matches the mask.
func (mask ProjectMask) match(element string) (string, bool) {
	rest, hasPrefix := strings.CutPrefix(element, mask.prefix)
	name, hasSuffix := strings.CutSuffix(rest, mask.suffix)
	if !hasPrefix || !hasSuffix || name == "" {
		return "", false
	}
	return name, true
}

// projectName returns the project name of a work directory. The first
// mask that matches the last element of the path gives the name. If no
// mask matches, the name is the whole last element.
func projectName(workDir string, masks []ProjectMask) string {
	element := filepath.Base(workDir)
	for _, mask := range masks {
		name, isMatch := mask.match(element)
		if isMatch {
			return cleanLine(name)
		}
	}
	return cleanLine(element)
}

// projectNames returns the project name of each of the sessions. The
// masks of the list give the names.
func (l *List) projectNames(sessions []model.Session) map[model.SessionID]string {
	names := make(map[model.SessionID]string, len(sessions))
	for _, session := range sessions {
		names[session.ID] = projectName(session.WorkDir, l.masks)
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
