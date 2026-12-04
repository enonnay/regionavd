package avd

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

func withoutConsole(command *exec.Cmd) {
	// Suppress the tool's console. The emulator can still create its own GUI window.
	const createNoWindow = 0x08000000
	command.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
}

func configureEmulator(command *exec.Cmd) {
	// The launcher opens QEMU, whose bundled Qt and emulator DLLs live outside QEMU's directory.
	emulator := filepath.Dir(command.Path)
	paths := []string{emulator, filepath.Join(emulator, "lib64"),
		filepath.Join(emulator, "lib64", "qt", "lib"), os.Getenv("PATH")}
	command.Env = append(command.Env, "PATH="+strings.Join(paths, string(os.PathListSeparator)))
}

func avdManagerCommand(sdk string) (string, []string, error) {
	tools := filepath.Join(sdk, "cmdline-tools", "latest")
	jar := filepath.Join(tools, "lib", "avdmanager-classpath.jar")
	if _, err := os.Stat(jar); err != nil {
		return "", nil, fmt.Errorf("install Android SDK Command-Line Tools (latest): %w", err)
	}
	java, err := exec.LookPath("java.exe")
	if home := os.Getenv("JAVA_HOME"); home != "" {
		java = filepath.Join(home, "bin", "java.exe")
		_, err = os.Stat(java)
	}
	if err != nil {
		return "", nil, fmt.Errorf("set JAVA_HOME or add JDK 17 java.exe to PATH: %w", err)
	}
	// Match avdmanager.bat's Java entry point without passing paths through cmd.exe.
	return java, []string{"-Dcom.android.sdkmanager.toolsdir=" + tools,
		"-classpath", jar, "com.android.sdklib.tool.AvdManagerCli"}, nil
}
