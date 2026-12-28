package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/apksim"
	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/device"
	apksimdriver "github.com/devicelab-dev/maestro-runner/pkg/driver/apksim"
	"github.com/devicelab-dev/maestro-runner/pkg/logger"
)

// apksimDriverName is the --driver value of the apksim driver.
const apksimDriverName = "apksim"

// reportedDriverName is resolveDriverName, unless the driver names itself:
// the apksim driver is chosen by device, not by --driver.
func reportedDriverName(cfg *RunConfig, platform string, driver core.Driver) string {
	if n, ok := core.Unwrap(driver).(interface{ DriverName() string }); ok {
		return n.DriverName()
	}
	return resolveDriverName(cfg, platform)
}

// resolveApksimDriver picks the driver for a device. apksim hosts no
// on-device server, so its two drivers work differently from the ones they
// are named after: devicelab (the default there) runs the DeviceLab agent
// inside the app's process, and uiautomator2 runs the UIAutomator2 driver
// over apksim's control socket. apksim is the former name of the second.
func resolveApksimDriver(requested, def string, isApksim bool) (string, error) {
	switch {
	case isApksim && (requested == "" || requested == "devicelab"):
		return "devicelab", nil
	case isApksim && (requested == "uiautomator2" || requested == apksimDriverName):
		return apksimDriverName, nil
	case isApksim:
		return "", fmt.Errorf("--driver %s cannot run on apksim\n"+
			"Hint: leave --driver unset (DeviceLab, inside the app), or pass --driver uiautomator2 (from outside the app)", requested)
	case requested == apksimDriverName:
		return "", fmt.Errorf("--driver apksim needs an apksim device (getprop %s is not 1)", apksim.PropKey)
	case requested == "":
		return def, nil
	}
	return requested, nil
}

// prepareApksimAgent sets the device up for the DeviceLab agent inside the
// app and installs the agent, pointed at the app under test.
func prepareApksimAgent(cfg *RunConfig, dev *device.AndroidDevice, instance string) error {
	dev.UseApksimAgent(instance)
	if cfg.NoDriverInstall {
		return nil
	}
	apksDir, err := getDriversDir("android")
	if err != nil {
		return fmt.Errorf("failed to locate drivers directory: %w", err)
	}
	printSetupStep("Installing the DeviceLab agent for apksim...")
	if err := dev.InstallApksimAgent(apksDir, cfg.AppID); err != nil {
		return err
	}
	printSetupSuccess("DeviceLab agent ready for " + cfg.AppID)
	if cfg.ApksimSpare {
		printSetupStep("Starting a spare apksim instance...")
		timeout := time.Duration(cfg.DriverStartTimeout) * time.Second
		if err := dev.StartApksimSpare(apksDir, cfg.AppID, timeout); err != nil {
			// The run works without it, only slower.
			logger.Warn("%v", err)
			fmt.Printf("  %s⚠%s Warning: no spare instance, continuing without: %v\n", color(colorYellow), color(colorReset), err)
			return nil
		}
		printSetupSuccess("Spare instance standing by")
	}
	return nil
}

func apksimOwnerFile(instance string) string {
	return filepath.Join(apksim.RunDir(), instance+".maestro-runner.lock")
}

// errInstanceLocked means another process holds the instance lock.
var errInstanceLocked = errors.New("apksim instance locked by another process")

// claimApksimInstance locks an instance for this run, failing when another
// maestro-runner drives it: two runners on one instance would interleave taps
// and dumps. The returned func releases the lock.
func claimApksimInstance(serial, instance string) (func(), error) {
	path := apksimOwnerFile(instance)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("apksim: %w", err)
	}
	release, err := lockInstance(path)
	if errors.Is(err, errInstanceLocked) {
		return nil, fmt.Errorf("device %s (apksim instance %s) is already in use\n"+
			"Another maestro-runner instance is using it.\n"+
			"Lock: %s\n"+
			"Hint: Wait for it to finish or use a different device", serial, instance, path)
	}
	return release, err
}

// stopApksimApp stops the app running on the instance, if any, before an install:
// apksim replaces the APK under a running app badly. appID "" stops
// whatever runs.
func stopApksimApp(sock *apksim.Client, appID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := sock.ForceStop(ctx, appID); err != nil {
		logger.Warn("apksim: stopping the app before install: %v", err)
	}
}

// createApksimDriver creates the apksim driver: the uiautomator2 Driver
// over the instance's control socket. No server is installed or started and
// no port is forwarded.
func createApksimDriver(cfg *RunConfig, dev *device.AndroidDevice, sock *apksim.Client, info device.DeviceInfo) (core.Driver, func(), error) {
	logger.Info("apksim: instance %s, control socket %s", sock.Instance(), sock.SocketPath)

	var screenW, screenH int
	if out, err := dev.Shell("wm size"); err == nil {
		screenW, screenH = core.ParseWmSize(out)
	}
	if screenW == 0 || screenH == 0 {
		return nil, nil, fmt.Errorf("apksim: could not read the display size of %s", dev.Serial())
	}

	appVersion, appBuild := "", ""
	if cfg.AppID != "" {
		appVersion, appBuild = dev.GetAppVersionAndBuild(cfg.AppID)
	}

	platformInfo := &core.PlatformInfo{
		Platform:     "android",
		DeviceID:     info.Serial,
		DeviceName:   fmt.Sprintf("apksim %s", sock.Instance()),
		OSVersion:    info.SDK,
		IsSimulator:  true,
		ScreenWidth:  screenW,
		ScreenHeight: screenH,
		AppID:        cfg.AppID,
		AppVersion:   appVersion,
		AppBuild:     appBuild,
	}
	driver := apksimdriver.New(sock, dev, platformInfo)
	printSetupSuccess(fmt.Sprintf("apksim driver ready (experimental) (%s, %dx%d)", sock.Instance(), screenW, screenH))
	if cfg.Record {
		printSetupWarning("--record/--video: the apksim driver does not support screen recording — running without it")
	}
	return driver, driver.StopMockLocation, nil
}
