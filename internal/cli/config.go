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
// read them. The prompts and the paths of the user are private.
const (
	configDirPerm  os.FileMode = 0o700
	configFilePerm os.FileMode = 0o600
)

// exampleConfig is the config file that "mm config init" writes. "mm" works
// with it after the user chose a start command.
//
//go:embed config.example.yaml
var exampleConfig []byte

func runConfigInit(_ context.Context, args []string) error {
	if len(args) > 0 {
		return fmt.Errorf("%w %q", errUnexpectedArguments, args)
	}
	return initConfig(os.LookupEnv, os.Stdout)
}

// initConfig writes exampleConfig to the path of the config file and
// prints the path. An existing file is an error and stays as it is.
func initConfig(lookupEnv func(string) (string, bool), stdout io.Writer) error {
	path, err := readConfigPath(lookupEnv)
	if err != nil {
		return err
	}
	err = os.MkdirAll(filepath.Dir(path), configDirPerm)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, configFilePerm)
	if err != nil {
		return fmt.Errorf("create the config file: %w", err)
	}
	_, err = file.Write(exampleConfig)
	err = errors.Join(err, file.Close())
	if err != nil {
		return errors.Join(fmt.Errorf("write the config file %s: %w", path, err), os.Remove(path))
	}
	_, err = fmt.Fprintf(stdout, "Wrote %s.\n", path)
	return err
}
