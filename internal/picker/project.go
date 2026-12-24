package picker

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/sekogan/minime/internal/model"
)

// maxProjectWidth is the most cells of the project column. A longer
// project name is cut.
const maxProjectWidth = 8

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

// ParseProjectMasks returns the masks in the order of the texts. Each text
// must hold exactly one "*". Every other character is plain.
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

func (mask ProjectMask) match(element string) (string, bool) {
	rest, hasPrefix := strings.CutPrefix(element, mask.prefix)
	name, hasSuffix := strings.CutSuffix(rest, mask.suffix)
	if !hasPrefix || !hasSuffix || name == "" {
		return "", false
	}
	return name, true
}

// projectName returns the last element of the path if no mask matches it.
func projectName(workDir string, masks []ProjectMask) string {
	element := filepath.Base(workDir)
	for _, mask := range masks {
		name, ok := mask.match(element)
		if ok {
			return cleanLine(name)
		}
	}
	return cleanLine(element)
}

func (l *List) projectNames(sessions []model.Session) map[model.SessionID]string {
	names := make(map[model.SessionID]string, len(sessions))
	for _, session := range sessions {
		names[session.ID] = projectName(session.WorkDir, l.masks)
	}
	return names
}

func projectColumn(names map[model.SessionID]string) column {
	width := utf8.RuneCountInString(projectHeader)
	for _, name := range names {
		width = max(width, utf8.RuneCountInString(name))
	}
	return column{name: projectHeader, width: min(width, maxProjectWidth), text: func(cells rowCells) string { return cells.project }}
}
