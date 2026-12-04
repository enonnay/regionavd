package avd

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"regionavd/internal/control"
)

const packageBase = "system-images;android-35;google_apis_playstore;"

var safeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
var accelOK = regexp.MustCompile(`(?m)^accel:\s*\r?\n0\s*\r?$`)

type Config struct {
	SDK, WorkDir, Name, APK string
	Port                    int
	Headless                bool
}

type Driver struct {
	config  Config
	backend string
	abi     string
	process *emulatorProcess
}

type emulatorProcess struct {
	cmd      *exec.Cmd
	done     chan struct{}
	err      error
	timezone string
}

func New(config Config) (*Driver, error) {
	if !safeName.MatchString(config.Name) {
		return nil, fmt.Errorf("invalid AVD name %q", config.Name)
	}
	if config.Port < 5554 || config.Port > 5584 || config.Port%2 != 0 {
		return nil, fmt.Errorf("console port must be even and between 5554 and 5584")
	}
	if config.SDK == "" {
		return nil, fmt.Errorf("set ANDROID_HOME to the Android SDK directory")
	}
	workDir, err := filepath.Abs(config.WorkDir)
	if err != nil {
		return nil, err
	}
	config.WorkDir = workDir
	config.SDK, err = filepath.Abs(config.SDK)
	if err != nil {
		return nil, err
	}
	d := &Driver{config: config}
	switch runtime.GOOS {
	case "linux":
		d.backend = "KVM"
	case "darwin":
		d.backend = "HVF"
	case "windows":
		if runtime.GOARCH != "amd64" {
			return nil, fmt.Errorf("the Windows Play Store AVD requires Windows x86-64")
		}
		d.backend = "WHPX"
	default:
		return nil, fmt.Errorf("%w: supported hosts are Windows/WHPX, Linux/KVM and macOS/HVF (host: %s)", control.ErrAccelerator, runtime.GOOS)
	}
	switch runtime.GOARCH {
	case "amd64":
		d.abi = "x86_64"
	case "arm64":
		d.abi = "arm64-v8a"
	default:
		return nil, fmt.Errorf("unsupported host CPU architecture %s", runtime.GOARCH)
	}
	return d, nil
}

func (d *Driver) avdHome() string { return filepath.Join(d.config.WorkDir, "avd") }
func (d *Driver) emulator() string {
	return filepath.Join(d.config.SDK, "emulator", executableName("emulator"))
}
func executableName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}
func (d *Driver) emulatorLog() string {
	return filepath.Join(d.config.WorkDir, d.config.Name+".emulator.log")
}

func (d *Driver) command(path string, args ...string) *exec.Cmd {
	cmd := exec.Command(path, args...)
	d.environment(cmd)
	withoutConsole(cmd)
	return cmd
}

func (d *Driver) environment(cmd *exec.Cmd) {
	cmd.Env = append(os.Environ(), "ANDROID_AVD_HOME="+d.avdHome(), "ANDROID_HOME="+d.config.SDK)
}

func (d *Driver) run(ctx context.Context, input, path string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, path, args...)
	d.environment(cmd)
	withoutConsole(cmd)
	cmd.Stdin = strings.NewReader(input)
	cmd.WaitDelay = time.Second
	raw, err := cmd.CombinedOutput()
	output := strings.TrimSpace(string(raw))
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return output, fmt.Errorf("%s %s: %w (%s)", filepath.Base(path), strings.Join(args, " "), err, output)
	}
	return output, nil
}

func (d *Driver) adb(ctx context.Context, args ...string) (string, error) {
	path := filepath.Join(d.config.SDK, "platform-tools", executableName("adb"))
	return d.run(ctx, "", path, append([]string{"-s", "emulator-" + strconv.Itoa(d.config.Port)}, args...)...)
}

func (d *Driver) console(ctx context.Context, args ...string) (string, error) {
	out, err := d.adb(ctx, append([]string{"emu"}, args...)...)
	if err != nil {
		return "", err
	}
	out = strings.ReplaceAll(out, "\r\n", "\n")
	lines := strings.Split(out, "\n")
	for _, line := range lines {
		if strings.HasPrefix(line, "KO") {
			return "", fmt.Errorf("emulator console %s: %s", strings.Join(args, " "), out)
		}
	}
	if !slices.Contains(lines, "OK") {
		return "", fmt.Errorf("emulator console %s returned no OK: %q", strings.Join(args, " "), out)
	}
	return strings.TrimSpace(strings.Join(lines[:len(lines)-1], "\n")), nil
}

func checkedAcceleration(backend, out string, err error) error {
	lower := strings.ToLower(out)
	detected := strings.Contains(lower, strings.ToLower(backend))
	if backend == "HVF" {
		detected = detected || strings.Contains(lower, "hypervisor.framework")
	}
	if err == nil && detected && accelOK.MatchString(out) {
		return nil
	}
	hint := "enable hardware virtualization and check the current user's access to /dev/kvm"
	switch backend {
	case "HVF":
		hint = "check Hypervisor.framework availability and use the image matching the Mac CPU"
	case "WHPX":
		hint = "enable Windows Hypervisor Platform (HypervisorPlatform) in Windows Features and restart Windows"
	}
	if err != nil {
		return fmt.Errorf("%w (%s): %s: %v", control.ErrAccelerator, backend, hint, err)
	}
	return fmt.Errorf("%w (%s): %s (emulator -accel-check: %q)", control.ErrAccelerator, backend, hint, out)
}

func (d *Driver) CheckAcceleration(ctx context.Context) error {
	if _, err := os.Stat(d.emulator()); err != nil {
		return fmt.Errorf("install Android Emulator in the configured Android SDK (%s): %w", d.config.SDK, err)
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	out, err := d.run(ctx, "", d.emulator(), "-accel-check")
	return checkedAcceleration(d.backend, out, err)
}

func (d *Driver) Create(ctx context.Context) error {
	if err := d.CheckAcceleration(ctx); err != nil {
		return err
	}
	if err := os.MkdirAll(d.avdHome(), 0700); err != nil {
		return err
	}
	tool, args, err := avdManagerCommand(d.config.SDK)
	if err != nil {
		return err
	}
	args = append(args, "create", "avd", "-n", d.config.Name, "-k", packageBase+d.abi, "-d", "pixel_7")
	_, err = d.run(ctx, "no\n", tool, args...)
	if err != nil {
		return err
	}
	if err := d.validateImage(); err != nil {
		return err
	}
	if d.backend == "WHPX" {
		return enableHardwareKeyboard(d.configPath())
	}
	return nil
}

func (d *Driver) configPath() string {
	return filepath.Join(d.avdHome(), d.config.Name+".avd", "config.ini")
}

func (d *Driver) validateImage() error {
	raw, err := os.ReadFile(d.configPath())
	if err != nil {
		return fmt.Errorf("read managed AVD config (run regionavd create first): %w", err)
	}
	values := make(map[string]string)
	for line := range strings.SplitSeq(string(raw), "\n") {
		if key, value, ok := strings.Cut(line, "="); ok {
			values[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	want := filepath.Join("system-images", "android-35", "google_apis_playstore", d.abi)
	if values["tag.id"] != "google_apis_playstore" || filepath.Clean(values["image.sysdir.1"]) != want {
		return fmt.Errorf("AVD %s requires %s from this SDK", d.config.Name, packageBase+d.abi)
	}
	return nil
}

func (d *Driver) running() bool {
	if d.process == nil {
		return false
	}
	select {
	case <-d.process.done:
		return false
	default:
		return true
	}
}

func (d *Driver) ownsConsole(ctx context.Context) error {
	name, err := d.console(ctx, "avd", "name")
	if err != nil {
		return err
	}
	if name != d.config.Name {
		return fmt.Errorf("console port %d belongs to %q, expected %q", d.config.Port, name, d.config.Name)
	}
	return nil
}

func (d *Driver) Start(ctx context.Context, timezone string) error {
	if d.running() && d.process.timezone == timezone {
		return d.waitBoot(ctx, "")
	}
	if err := d.CheckAcceleration(ctx); err != nil {
		return err
	}
	if err := d.validateImage(); err != nil {
		return err
	}
	if err := d.Stop(ctx); err != nil {
		return err
	}
	for _, port := range []int{d.config.Port, d.config.Port + 1} {
		listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			return fmt.Errorf("reserved AVD port %d is unavailable: %w", port, err)
		}
		_ = listener.Close()
	}
	if d.backend == "WHPX" && !d.config.Headless {
		if err := enableHardwareKeyboard(d.configPath()); err != nil {
			return err
		}
	}
	log, err := os.OpenFile(d.emulatorLog(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	defer log.Close()
	args := []string{"-avd", d.config.Name, "-port", strconv.Itoa(d.config.Port),
		"-accel", "on", "-timezone", timezone, "-no-snapshot-load", "-no-snapshot-save", "-no-boot-anim"}
	if d.config.Headless {
		args = append(args, "-no-window", "-gpu", "swiftshader", "-no-audio")
	}
	cmd := d.command(d.emulator(), args...)
	configureEmulator(cmd)
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("launch AVD: %w", err)
	}
	process := &emulatorProcess{cmd: cmd, done: make(chan struct{}), timezone: timezone}
	d.process = process
	go func() {
		process.err = cmd.Wait()
		close(process.done)
	}()
	return d.waitBoot(ctx, "")
}

func (d *Driver) waitBoot(ctx context.Context, previousBootID string) error {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		if !d.running() {
			var exit *exec.ExitError
			if d.backend == "WHPX" && errors.As(d.process.err, &exit) && uint32(exit.ExitCode()) == 0xc0000135 {
				return fmt.Errorf("Windows could not load an Android Emulator DLL (0xc0000135); reinstall Android Emulator using SDK Manager and see %s", d.emulatorLog())
			}
			return fmt.Errorf("AVD exited during boot (%v), see %s", d.process.err, d.emulatorLog())
		}
		poll, cancel := context.WithTimeout(ctx, 5*time.Second)
		booted, bootErr := d.adb(poll, "shell", "getprop", "sys.boot_completed")
		bootID, idErr := d.adb(poll, "shell", "cat", "/proc/sys/kernel/random/boot_id")
		unlocked, lockErr := d.adb(poll, "shell", "getprop", "sys.user.0.ce_available")
		consoleErr := d.ownsConsole(poll)
		cancel()
		if bootErr == nil && booted == "1" && idErr == nil && bootID != "" &&
			bootID != previousBootID && lockErr == nil && unlocked == "true" && consoleErr == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for Android boot and user 0 unlock: %w (see %s)", ctx.Err(), d.emulatorLog())
		case <-tick.C:
		}
	}
}

func (d *Driver) Snapshot(ctx context.Context, name string) error {
	if !safeName.MatchString(name) {
		return fmt.Errorf("invalid snapshot name %q", name)
	}
	if !d.running() {
		return fmt.Errorf("cannot snapshot a stopped AVD")
	}
	if err := d.ownsConsole(ctx); err != nil {
		return err
	}
	_, err := d.console(ctx, "avd", "snapshot", "save", name)
	return err
}

func (d *Driver) Stop(ctx context.Context) error {
	if !d.running() {
		d.process = nil
		return nil
	}
	request, cancel := context.WithTimeout(ctx, 4*time.Second)
	if d.ownsConsole(request) == nil {
		_, _ = d.console(request, "kill")
	}
	cancel()
	grace, stop := context.WithTimeout(ctx, 8*time.Second)
	defer stop()
	select {
	case <-d.process.done:
		d.process = nil
		return nil
	case <-grace.Done():
	}
	if err := d.process.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return fmt.Errorf("stop emulator process: %w", err)
	}
	select {
	case <-d.process.done:
		d.process = nil
		return nil
	case <-time.After(3 * time.Second):
		return fmt.Errorf("emulator process did not exit after termination")
	}
}
