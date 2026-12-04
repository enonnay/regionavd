//go:build !windows

package avd

import (
	"os/exec"
	"path/filepath"
)

func withoutConsole(*exec.Cmd) {}

func configureEmulator(*exec.Cmd) {}

func avdManagerCommand(sdk string) (string, []string, error) {
	return filepath.Join(sdk, "cmdline-tools", "latest", "bin", "avdmanager"), nil, nil
}
