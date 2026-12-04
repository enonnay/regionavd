package avd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"regionavd/internal/control"
	"regionavd/internal/region"
)

const instrumentation = "local.regionavd.probe/.GuestProbe"

type probeResult struct {
	Timezone string              `json:"timezone"`
	Locale   string              `json:"locale"`
	GPS      *control.GPSReading `json:"gps"`
	Error    string              `json:"error"`
}

func (d *Driver) Apply(ctx context.Context, plan region.Plan) (control.Observation, error) {
	if _, err := os.Stat(d.config.APK); err != nil {
		return control.Observation{}, fmt.Errorf("read guest probe APK (run bash guest/build.sh): %w", err)
	}
	if err := d.Start(ctx, plan.Timezone); err != nil {
		return control.Observation{Running: d.running()}, err
	}
	playStore, err := d.adb(ctx, "shell", "pm", "list", "packages", "-e", "--user", "0", "com.android.vending")
	if err != nil {
		return control.Observation{Running: d.running()}, err
	}
	if playStore != "package:com.android.vending" {
		return control.Observation{Running: d.running()}, fmt.Errorf("the guest must have Google Play Store enabled for user 0")
	}
	if err := d.configureAndReboot(ctx, plan); err != nil {
		return control.Observation{Running: d.running()}, err
	}
	if _, err := d.adb(ctx, "install", "-r", "-g", d.config.APK); err != nil {
		return control.Observation{Running: d.running()}, err
	}
	// The GPS listener makes the emulator's injected fix observable even with no map app open.
	result, err := d.injectAndRead(ctx, plan.GPS)
	observed := d.readSettings(ctx)
	applyProbe(&observed, result, err)
	return observed, err
}

func (d *Driver) configureAndReboot(ctx context.Context, plan region.Plan) error {
	if err := d.writeAndReboot(ctx, plan); err != nil {
		return err
	}
	stored := d.readSettings(ctx)
	if len(stored.ReadErrors) == 0 &&
		(stored.TimezoneProperty != plan.Timezone || stored.LocaleSetting != plan.Locale) {
		// Provisioning on a new data partition can replace settings during the first boot.
		return d.writeAndReboot(ctx, plan)
	}
	return nil
}

func (d *Driver) writeAndReboot(ctx context.Context, plan region.Plan) error {
	bootID, err := d.adb(ctx, "shell", "cat", "/proc/sys/kernel/random/boot_id")
	if err != nil {
		return err
	}
	if err := d.setting(ctx, "settings", "put", "global", "auto_time_zone", "0"); err != nil {
		return err
	}
	err = d.setting(ctx, "setprop", "persist.sys.timezone", plan.Timezone)
	if err != nil {
		if !strings.Contains(err.Error(), "Failed to set property 'persist.sys.timezone'") {
			return err
		}
		// Play Store user builds may reserve the property write for the system service.
		if serviceErr := d.setting(ctx, "cmd", "alarm", "set-timezone", plan.Timezone); serviceErr != nil {
			return errors.Join(err, serviceErr)
		}
	}
	for _, operation := range [][]string{
		{"settings", "--user", "0", "put", "system", "system_locales", plan.Locale},
		{"cmd", "location", "set-location-enabled", "true", "--user", "0"},
	} {
		if err := d.setting(ctx, operation...); err != nil {
			return err
		}
	}
	// Android 35 SettingsState can defer persisting a mutation for up to two seconds.
	timer := time.NewTimer(2100 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		return ctx.Err()
	}
	if _, err := d.adb(ctx, "reboot"); err != nil {
		return err
	}
	return d.waitBoot(ctx, bootID)
}

func (d *Driver) setting(ctx context.Context, operation ...string) error {
	out, err := d.adb(ctx, append([]string{"shell"}, operation...)...)
	if err != nil {
		return err
	}
	if out != "" {
		return fmt.Errorf("guest %s: %s", strings.Join(operation, " "), out)
	}
	return nil
}

func (d *Driver) probe(ctx context.Context, args ...string) (probeResult, error) {
	command := append([]string{"shell", "am", "instrument", "--user", "0", "-w", "-r"}, args...)
	out, err := d.adb(ctx, append(command, instrumentation)...)
	if err != nil {
		return probeResult{}, err
	}
	var result probeResult
	for line := range strings.SplitSeq(out, "\n") {
		value, ok := strings.CutPrefix(strings.TrimSpace(line), "INSTRUMENTATION_RESULT: regionavd=")
		if !ok {
			continue
		}
		if err := json.Unmarshal([]byte(value), &result); err != nil {
			return probeResult{}, fmt.Errorf("decode guest probe: %w", err)
		}
		if result.GPS != nil && (!result.GPS.Valid() || result.GPS.TimeUnixMillis <= 0) {
			return probeResult{}, fmt.Errorf("guest probe returned an invalid GPS reading")
		}
		if result.Timezone == "" || result.Locale == "" {
			return probeResult{}, fmt.Errorf("guest probe returned incomplete configuration")
		}
		return result, nil
	}
	return probeResult{}, fmt.Errorf("guest probe returned no observation: %s", out)
}

func (d *Driver) injectAndRead(ctx context.Context, point region.Point) (probeResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 24*time.Second)
	defer cancel()
	type outcome struct {
		reading probeResult
		err     error
	}
	lat := strconv.FormatFloat(point.Latitude, 'f', 6, 64)
	lon := strconv.FormatFloat(point.Longitude, 'f', 6, 64)
	done := make(chan outcome, 1)
	go func() {
		reading, err := d.probe(ctx, "-e", "lat", lat, "-e", "lon", lon)
		done <- outcome{reading: reading, err: err}
	}()
	tick := time.NewTicker(750 * time.Millisecond)
	defer tick.Stop()
	for {
		if _, err := d.console(ctx, "geo", "fix", lon, lat); err != nil {
			cancel()
			<-done
			return probeResult{}, err
		}
		select {
		case result := <-done:
			return result.reading, result.err
		case <-ctx.Done():
			<-done
			return probeResult{}, fmt.Errorf("wait for GPS fix: %w", ctx.Err())
		case <-tick.C:
		}
	}
}

func (d *Driver) readSettings(ctx context.Context) control.Observation {
	observed := control.Observation{Running: d.running()}
	for _, setting := range []struct {
		args  []string
		value *string
	}{
		{[]string{"getprop", "persist.sys.timezone"}, &observed.TimezoneProperty},
		{[]string{"settings", "--user", "0", "get", "system", "system_locales"}, &observed.LocaleSetting},
	} {
		read, cancel := context.WithTimeout(ctx, 3*time.Second)
		out, err := d.adb(read, append([]string{"shell"}, setting.args...)...)
		cancel()
		if err != nil {
			observed.ReadErrors = append(observed.ReadErrors, err.Error())
		} else if out != "null" {
			*setting.value = out
		}
	}
	return observed
}

func applyProbe(observed *control.Observation, result probeResult, err error) {
	if err != nil {
		observed.ReadErrors = append(observed.ReadErrors, err.Error())
		return
	}
	observed.Timezone = result.Timezone
	observed.Locale = result.Locale
	observed.GPS = result.GPS
	if result.Error != "" {
		observed.ReadErrors = append(observed.ReadErrors, result.Error)
	}
}

func (d *Driver) Observe(ctx context.Context) control.Observation {
	if !d.running() {
		return control.Observation{}
	}
	check, cancel := context.WithTimeout(ctx, 3*time.Second)
	err := d.ownsConsole(check)
	cancel()
	if err != nil {
		return control.Observation{Running: true, ReadErrors: []string{err.Error()}}
	}
	observed := d.readSettings(ctx)
	probe, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	result, err := d.probe(probe)
	applyProbe(&observed, result, err)
	return observed
}
