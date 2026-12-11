package cli

import (
	"errors"
	"fmt"
)

// dataDirectoryVariable names the directory that holds the files of the
// model and the bridge directories.
//
// TODO(design): the settings name no variable for this directory. The storage layout puts it at "~/.local/share/minime". Only "MINIME_*" variables may be read.
const dataDirectoryVariable = "MINIME_DATA_DIR"

var errUnsetVariable = errors.New("required environment variable is unset")

func requiredVariable(lookup func(string) (string, bool), name string) (string, error) {
	value, isSet := lookup(name)
	if !isSet || value == "" {
		return "", fmt.Errorf("%w: %s", errUnsetVariable, name)
	}
	return value, nil
}
