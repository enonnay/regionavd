package avd

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
)

var hardwareKeyboard = regexp.MustCompile(`(?m)^[\t ]*hw\.keyboard[\t ]*=[^\r\n]*`)

func enableHardwareKeyboard(path string) error {
	const enabled = "hw.keyboard=yes"
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read AVD keyboard configuration: %w", err)
	}

	updated := hardwareKeyboard.ReplaceAllLiteral(raw, []byte(enabled))
	if bytes.Equal(raw, updated) {
		if hardwareKeyboard.Match(raw) {
			return nil
		}
		eol := "\n"
		if bytes.Contains(raw, []byte("\r\n")) {
			eol = "\r\n"
		}
		if len(raw) > 0 && !bytes.HasSuffix(raw, []byte("\n")) {
			updated = append(updated, eol...)
		}
		updated = append(updated, enabled+eol...)
	}

	temp, err := os.CreateTemp(filepath.Dir(path), ".config-*.ini")
	if err != nil {
		return fmt.Errorf("stage AVD keyboard configuration: %w", err)
	}
	defer os.Remove(temp.Name())
	if _, err := temp.Write(updated); err != nil {
		_ = temp.Close()
		return fmt.Errorf("write AVD keyboard configuration: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close AVD keyboard configuration: %w", err)
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		return fmt.Errorf("save AVD keyboard configuration: %w", err)
	}
	return nil
}
