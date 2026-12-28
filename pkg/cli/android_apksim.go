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

// resolveApksimDriver picks the driver for a device. On apksim the
// apksim driver is the default and the only Android driver that works: the
// on-device servers (uiautomator2, devicelab) cannot run there, so asking for
// one fails fast instead of timing out on a server start. requested is the
// --driver value ("" when unset), def the platform default.
func resolveApksimDriver(requested, def string, isApksim bool) (string, error) {
	switch {
	case isApksim && (requested == "" || requested == apksimDriverName):
		return apksimDriverName, nil
	case isApksim:
		return "", fmt.Errorf("--driver %s cannot run on apksim: it needs an on-device server apksim does not host\n"+
			"Hint: leave --driver unset (or pass --driver apksim) on apksim, or run the flow on an emulator", requested)
	case requested == apksimDriverName:
		return "", fmt.Errorf("--driver apksim needs an apksim device (getprop %s is not 1)", apksim.PropKey)
	case requested == "":
		return def, nil
	}
	return requested, nil
}

// apksimOwnerFile is the lock file that marks an apksim instance as
// driven by a maestro-runner process.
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
