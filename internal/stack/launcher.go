package stack

import (
	"bytes"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const LauncherFile = "ship"

//go:embed launcher.sh
var launcher []byte

func WriteLauncher(dir, executable string) error {
	path := filepath.Join(dir, LauncherFile)
	existing, err := optionalFile(path)
	if err != nil {
		return err
	}
	if existing != nil && !bytes.HasPrefix(existing, []byte("#!/bin/sh\n# Ship Stack project launcher.")) {
		return fmt.Errorf("%s is already a user-managed launcher", path)
	}
	executable, err = filepath.Abs(executable)
	if err != nil {
		return err
	}
	quoted := "'" + strings.ReplaceAll(executable, "'", "'\\''") + "'"
	data := bytes.Replace(launcher, []byte("__SHIP_STACK_BINARY__"), []byte(quoted), 1)
	if info, err := os.Stat(path); err == nil && bytes.Equal(existing, data) && info.Mode().Perm()&0o111 != 0 {
		return nil
	}
	return writeAtomic(dir, path, data, 0o755)
}
