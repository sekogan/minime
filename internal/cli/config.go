package cli

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// The modes of the config file and of its directory. Only the user can
// read them. The file names the account of the user and the path of the
// token.
const (
	configDirectoryMode os.FileMode = 0o700
	configFileMode      os.FileMode = 0o600
)

// exampleConfig is the config file that "mm config init" writes. Its
// "jira" keys are commented out. So "mm" fails until the user fills
// them in.
//
//go:embed config.example.yaml
var exampleConfig []byte

func runConfigInit(_ context.Context, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("%w %q", errUnexpectedArguments, args)
	}
	return initConfig(os.LookupEnv, os.Stdout)
}

// initConfig writes exampleConfig to the path of the config file. It
// creates the directory of the file if needed. An existing file is an
// error that names the path. The file stays as it is then. On success
// initConfig prints the path.
func initConfig(lookup func(string) (string, bool), stdout io.Writer) error {
	path, err := readConfigPath(lookup)
	if err != nil {
		return err
	}
	err = os.MkdirAll(filepath.Dir(path), configDirectoryMode)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, configFileMode)
	if err != nil {
		return fmt.Errorf("create the config file: %w", err)
	}
	_, err = file.Write(exampleConfig)
	err = errors.Join(err, file.Close())
	if err != nil {
		return errors.Join(fmt.Errorf("write the config file %s: %w", path, err), os.Remove(path))
	}
	_, err = fmt.Fprintf(stdout, "Wrote %s. Fill in the jira keys.\n", path)
	return err
}
