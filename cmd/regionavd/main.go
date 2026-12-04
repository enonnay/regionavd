package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"regionavd/internal/avd"
	"regionavd/internal/control"
	"regionavd/internal/region"
)

const defaultAddress = "127.0.0.1:8840"

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:], logger); err != nil {
		logger.Error("regionavd failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, logger *slog.Logger) (runErr error) {
	const usage = "usage: regionavd {check|create|start|apply|state|reset} [flags]"
	if len(args) == 0 {
		return errors.New(usage)
	}
	if args[0] == "-h" || args[0] == "--help" {
		fmt.Println(usage)
		return nil
	}
	switch args[0] {
	case "apply", "state", "reset":
		return client(ctx, args[0], args[1:])
	case "check", "create", "start":
	default:
		return errors.New(usage)
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	var config avd.Config
	flags.StringVar(&config.SDK, "sdk", os.Getenv("ANDROID_HOME"), "Android SDK directory")
	flags.StringVar(&config.WorkDir, "work-dir", ".regionavd", "managed AVD directory")
	flags.StringVar(&config.Name, "name", "RegionAVD_API35", "managed AVD name")
	flags.IntVar(&config.Port, "console-port", 5554, "even Android emulator console port")
	var exitIP, address, snapshot, regionCatalog, logFile string
	if args[0] == "start" {
		flags.StringVar(&exitIP, "exit-ip", "", "current public proxy exit IP (required)")
		flags.StringVar(&address, "listen", defaultAddress, "loopback HTTP address")
		flags.StringVar(&snapshot, "snapshot", "", "save a named snapshot after startup verification")
		flags.StringVar(&regionCatalog, "cities", "", "replace the time zone and country CSV (accepts legacy city CSV)")
		flags.StringVar(&logFile, "log-file", "", "also append daemon logs to this file")
		flags.StringVar(&config.APK, "probe-apk", "build/guest-probe.apk", "built guest probe APK")
		flags.BoolVar(&config.Headless, "headless", false, "start without a desktop window")
	}
	if err := flags.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %v", flags.Args())
	}
	if args[0] == "start" && exitIP == "" {
		return errors.New("start requires -exit-ip")
	}
	if logFile != "" {
		if err := os.MkdirAll(filepath.Dir(logFile), 0700); err != nil {
			return err
		}
		file, err := os.OpenFile(logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		if err != nil {
			return err
		}
		defer func() {
			if runErr != nil {
				slog.New(slog.NewJSONHandler(file, nil)).Error("regionavd failed", "error", runErr)
			}
			_ = file.Close()
		}()
		// Keep accepting file writes after the desktop launcher closes its stderr pipe.
		logger = slog.New(slog.NewJSONHandler(io.MultiWriter(file, os.Stderr), nil))
	}
	driver, err := avd.New(config)
	if err != nil {
		return err
	}
	switch args[0] {
	case "check":
		if err := driver.CheckAcceleration(ctx); err != nil {
			return err
		}
		fmt.Println("Android Emulator hardware acceleration is available")
		return nil
	case "create":
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		if err := driver.Create(ctx); err != nil {
			return err
		}
		fmt.Printf("Created %s\n", config.Name)
		return nil
	}

	var catalog *region.Catalog
	if regionCatalog == "" {
		catalog, err = region.BuiltinCatalog()
	} else {
		file, openErr := os.Open(regionCatalog)
		if openErr != nil {
			return openErr
		}
		defer file.Close()
		catalog, err = region.ReadCatalog(file)
		if err != nil {
			return fmt.Errorf("read %s: %w", regionCatalog, err)
		}
	}
	if err != nil {
		return err
	}
	service := control.New(region.NewIPWhois(logger), catalog, driver)
	return serve(ctx, service, address, exitIP, snapshot, logger)
}

func checkAddress(address string) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil || host != "127.0.0.1" {
		return fmt.Errorf("address must be 127.0.0.1:<port>")
	}
	return nil
}

func serve(ctx context.Context, service *control.Service, address, ip, snapshot string, logger *slog.Logger) (err error) {
	if err := checkAddress(address); err != nil {
		return err
	}
	listener, err := net.Listen("tcp4", address)
	if err != nil {
		return err
	}
	defer listener.Close()
	defer func() {
		closeContext, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		err = errors.Join(err, service.Close(closeContext))
	}()
	boot, cancel := context.WithTimeout(ctx, control.OperationTimeout)
	state, err := service.Apply(boot, ip)
	cancel()
	if err != nil {
		if state.Desired != nil {
			logger.Error("startup verification failed", "state", state)
		}
		return fmt.Errorf("startup: %w", err)
	}
	if snapshot != "" {
		save, cancel := context.WithTimeout(ctx, 2*time.Minute)
		err := service.Snapshot(save, snapshot)
		cancel()
		if err != nil {
			return fmt.Errorf("save startup snapshot: %w", err)
		}
	}
	logger.Info("regionavd listening", "address", listener.Addr().String(), "state", state)
	server := &http.Server{
		Handler: control.Handler(service), ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout: 8 * time.Second, IdleTimeout: 30 * time.Second,
		WriteTimeout: control.OperationTimeout + 5*time.Second,
		BaseContext:  func(net.Listener) context.Context { return ctx },
	}
	stopped := make(chan error, 1)
	go func() { stopped <- server.Serve(listener) }()
	select {
	case err := <-stopped:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		err := server.Shutdown(shutdown)
		if err != nil {
			_ = server.Close()
		}
		return err
	}
}

func client(ctx context.Context, command string, args []string) error {
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	address := flags.String("address", defaultAddress, "loopback daemon address")
	var ip string
	if command == "apply" {
		flags.StringVar(&ip, "exit-ip", "", "current public proxy exit IP")
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || command == "apply" && ip == "" {
		return fmt.Errorf("invalid arguments for %s", command)
	}
	if err := checkAddress(*address); err != nil {
		return err
	}
	method := http.MethodGet
	var body io.Reader
	switch command {
	case "apply":
		payload, err := json.Marshal(map[string]string{"exit_ip": ip})
		if err != nil {
			return err
		}
		body = bytes.NewReader(payload)
		method = http.MethodPost
	case "reset":
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://"+*address+"/"+command, body)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	httpClient := &http.Client{Timeout: control.OperationTimeout + 10*time.Second}
	response, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if _, err := io.Copy(os.Stdout, response.Body); err != nil {
		return err
	}
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("daemon returned HTTP %d", response.StatusCode)
	}
	return nil
}
