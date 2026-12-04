package avd

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"regionavd/internal/control"
)

func TestEnableHardwareKeyboard(t *testing.T) {
	for _, tc := range []struct{ name, config, want string }{
		{"existing", "hw.keyboard=no\r\nhw.keyboard.lid=yes\r\n", "hw.keyboard=yes\r\nhw.keyboard.lid=yes\r\n"},
		{"missing", "tag.id=google_apis_playstore", "tag.id=google_apis_playstore\nhw.keyboard=yes\n"},
		{"already enabled", "hw.keyboard=yes\n", "hw.keyboard=yes\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.ini")
			if err := os.WriteFile(path, []byte(tc.config), 0600); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := enableHardwareKeyboard(path); err != nil {
					t.Fatal(err)
				}
				got, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != tc.want {
					t.Fatalf("config = %q, want %q", got, tc.want)
				}
			}
		})
	}
}

func TestCheckedAcceleration(t *testing.T) {
	for _, tc := range []struct {
		backend, stdout, want string
		err                   error
	}{
		{"KVM", "accel:\n0\nKVM (version 12) is installed and usable.\naccel", "", nil},
		{"HVF", "accel:\n0\nHypervisor.Framework OS X Version 14.6\naccel", "", nil},
		{"WHPX", "accel:\r\n0\r\nWHPX(10.0.26100) is installed and usable.\r\naccel", "", nil},
		{"WHPX", "accel:\r\n0\r\nAEHD is installed and usable.\r\naccel", "Windows Hypervisor Platform", nil},
		{"WHPX", "accel:\r\n13\r\nWHPX is not installed\r\naccel", "WHPX is not installed", nil},
		{"KVM", "accel:\n6\n/dev/kvm device: permission denied\naccel", "/dev/kvm", nil},
		{"HVF", "accel:\n0\nKVM", "Hypervisor.framework", nil},
		{"HVF", "", "binary missing", errors.New("binary missing")},
	} {
		result := checkedAcceleration(tc.backend, tc.stdout, tc.err)
		if tc.want == "" && result != nil {
			t.Errorf("expected %s, got %v", tc.backend, result)
		}
		if tc.want != "" && (!errors.Is(result, control.ErrAccelerator) || !strings.Contains(result.Error(), tc.want)) {
			t.Errorf("expected readable %s failure with %q, got %v", tc.backend, tc.want, result)
		}
	}
}
