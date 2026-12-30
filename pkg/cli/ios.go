package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	goios "github.com/danielpaulus/go-ios/ios"
	"github.com/devicelab-dev/maestro-runner/pkg/core"
	wdadriver "github.com/devicelab-dev/maestro-runner/pkg/driver/wda"
	"github.com/devicelab-dev/maestro-runner/pkg/flutter"
	"github.com/devicelab-dev/maestro-runner/pkg/iosinstall"
	"github.com/devicelab-dev/maestro-runner/pkg/logger"
)

// installTimeout is the max time we wait for an iOS app install to complete.
// Big apps on slow USB can legitimately take a while; 3 minutes is a generous
// upper bound that still catches infinite hangs.
const installTimeout = 3 * time.Minute

// simulatorInfo holds iOS simulator information.
type simulatorInfo struct {
	Name      string
	OSVersion string
	State     string
}

// iosDeviceInfo holds iOS device information (simulator or physical).
type iosDeviceInfo struct {
	Name        string
	OSVersion   string
	IsSimulator bool
}

// sessionEndTimeout bounds ending the session on a WDA the run did not start,
// so stopping a run (Ctrl-C included) cannot wait the client's full minute on
// a WDA that no longer answers. A variable so tests can shorten it.
var sessionEndTimeout = 5 * time.Second

// urlIsLocalPort reports whether rawURL is a WDA on this machine at port: a
// loopback host with that port.
func urlIsLocalPort(rawURL string, port uint16) bool {
	if rawURL == "" {
		return false
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	switch u.Hostname() {
	case "127.0.0.1", "localhost", "::1":
		return u.Port() == strconv.Itoa(int(port))
	}
	return false
}

// wdaURL is the URL of the running WebDriverAgent the run drives (--wda-url),
// or "" when the run builds and starts its own. Only --driver wda reads it.
func wdaURL(cfg *RunConfig) string {
	if iosDriverName(cfg.Driver) != "wda" {
		return ""
	}
	return strings.TrimSpace(cfg.WDAURL)
}

// reuseWDA reports whether the run keeps its WebDriverAgent running for the
// next run and reuses one an earlier run kept (--reuse-wda). Only --driver
// wda reads it, and --wda-url, which drives a WDA something else started,
// takes precedence.
func reuseWDA(cfg *RunConfig) bool {
	return cfg.ReuseWDA && iosDriverName(cfg.Driver) == "wda" && wdaURL(cfg) == ""
}

// wdaPortBusy reports whether the iOS device udid is in use by another run:
// its WDA port is bound, and not by a WDA an earlier --reuse-wda run kept
// that no run holds now, which this run reuses or stops.
func wdaPortBusy(udid string) bool {
	return isPortInUse(wdadriver.PortFromUDID(udid)) && !wdadriver.KeptIdle(udid)
}

// getIOSDeviceInfoFn is getIOSDeviceInfo, as a variable so tests can run
// CreateIOSDriver without a device.
var getIOSDeviceInfoFn = getIOSDeviceInfo

// CreateIOSDriver creates the iOS driver cfg.Driver names. Exported for
// library use.
func CreateIOSDriver(cfg *RunConfig) (core.Driver, func(), error) {
	// The default is devicelab, the prebuilt devicelab-ios-agent
	// (pkg/driver/devicelab_ios), on simulators and real iPhones.
	// --driver wda selects WebDriverAgent. --driver devicelab-legacy is the
	// previous runner built from source (pkg/driver/devicelab_ios_legacy),
	// simulator-only.
	switch iosDriverName(cfg.Driver) {
	case "devicelab-legacy":
		return createDevicelabLegacyIOSDriver(cfg)
	case "devicelab":
		return createDevicelabIOSDriver(cfg)
	}

	udid := getFirstDevice(cfg)

	// Auto-detection skips a device whose WDA port is bound, and an attached
	// WDA binds it, so attaching names its device.
	if udid == "" && wdaURL(cfg) != "" {
		return nil, nil, fmt.Errorf("--wda-url needs the device named with --device <UDID>")
	}

	if udid == "" {
		// Try to find booted simulator or connected physical device
		printSetupStep("Finding iOS device...")
		logger.Info("Auto-detecting iOS device (simulator or physical)...")
		var err error
		udid, err = findIOSDevice()
		if err != nil {
			logger.Error("No iOS device found")
			return nil, nil, fmt.Errorf("no device found\n" +
				"Hint: Specify a device with --device <UDID>, start a simulator, or connect a physical device")
		}
		logger.Info("Found iOS device: %s", udid)
		printSetupSuccess(fmt.Sprintf("Found device: %s", udid))
	} else {
		logger.Info("Using specified iOS device: %s", udid)
	}

	// --reuse-wda takes the device's run lock now, so two runs never drive
	// one kept WDA. Without it, a WDA an earlier --reuse-wda run kept, and
	// no run holds, is stopped: such a run starts and stops its own.
	port := wdadriver.PortFromUDID(udid)
	reuse := reuseWDA(cfg)
	var runner *wdadriver.Runner
	if reuse {
		runner = wdadriver.NewRunner(udid, cfg.TeamID, cfg.WDABundleID)
		if err := runner.KeepRunning(); err != nil {
			return nil, nil, fmt.Errorf("device %s is in use: %w", udid, err)
		}
	} else if wdaURL(cfg) == "" && wdadriver.KeptIdle(udid) {
		wdadriver.StopKept(udid)
	}
	started := false
	defer func() {
		if reuse && !started {
			runner.Release() // lets go of the lock; a reused WDA stays up
		}
	}()

	// Check if device port is already in use (another instance using this device).
	// A --wda-url on this device's own port binds it on purpose, and a WDA
	// kept for --reuse-wda is checked once it is known not to be reused.
	if !reuse && !urlIsLocalPort(wdaURL(cfg), port) && isPortInUse(port) {
		return nil, nil, fmt.Errorf("device %s is in use (port %d already bound)\n"+
			"Another maestro-runner instance may be using this device.\n"+
			"Hint: Wait for it to finish or use a different device with --device <UDID>", udid, port)
	}

	// 0. Detect device type (simulator vs physical)
	isSimulator := isIOSSimulator(udid)
	if isSimulator {
		logger.Info("Device %s is a simulator", udid)
	} else {
		logger.Info("Device %s is a physical device", udid)
	}

	// 1. Install app if specified
	if cfg.AppFile != "" && !cfg.NoAppInstall {
		printSetupStep(fmt.Sprintf("Installing app: %s", cfg.AppFile))
		logger.Info("Installing iOS app: %s to device %s (simulator=%v)", cfg.AppFile, udid, isSimulator)
		if err := installIOSApp(udid, cfg.AppFile, isSimulator); err != nil {
			logger.Error("iOS app installation failed: %v", err)
			return nil, nil, fmt.Errorf("install app failed: %w", err)
		}
		logger.Info("iOS app installed successfully")
		printSetupSuccess("App installed")
	}

	// 2-4. Drive the WDA already running at --wda-url, or install, build and
	// start our own (with --reuse-wda, the one an earlier run kept, if it
	// can be reused).
	var client *wdadriver.Client
	if rawURL := wdaURL(cfg); rawURL != "" {
		attached, err := wdadriver.NewClientURL(rawURL)
		if err != nil {
			return nil, nil, fmt.Errorf("--wda-url: %w", err)
		}
		printSetupStep(fmt.Sprintf("Connecting to the running WDA at %s...", rawURL))
		if err := wdadriver.WaitForRunning(attached, wdadriver.AttachTimeout); err != nil {
			return nil, nil, fmt.Errorf("--wda-url: %w", err)
		}
		printSetupSuccess("WDA connected")
		client = attached
	} else {
		// 2. Verify bundled WDA is present (no auto-download — releases ship WDA)
		if !cfg.NoDriverInstall {
			printSetupStep("Checking WDA installation...")
			if _, err := wdadriver.Setup(); err != nil {
				return nil, nil, fmt.Errorf("WDA setup failed: %w", err)
			}
			printSetupSuccess("WDA installed")
		}

		// 3. Create WDA runner
		printSetupStep("Building WDA...")
		logger.Info("Building WDA for device %s (team ID: %s)", udid, cfg.TeamID)
		if runner == nil {
			runner = wdadriver.NewRunner(udid, cfg.TeamID, cfg.WDABundleID)
		}
		ctx := context.Background()

		if err := runner.Build(ctx); err != nil {
			logger.Error("WDA build failed: %v", err)
			return nil, nil, fmt.Errorf("WDA build failed: %w", err)
		}
		logger.Info("WDA build completed successfully")
		printSetupSuccess("WDA built")

		reused := false
		if reuse {
			if err := runner.Reattach(ctx); err != nil {
				logger.Info("--reuse-wda: starting a new WDA: %v", err)
			} else {
				reused = true
				printSetupSuccess(fmt.Sprintf("Reusing the running WDA on port %d", runner.Port()))
			}
		}

		// 4. Start WDA
		if !reused {
			if reuse && isPortInUse(port) {
				return nil, nil, fmt.Errorf("device %s is in use (port %d already bound)\n"+
					"Hint: Wait for whatever uses the port to finish or use a different device with --device <UDID>", udid, port)
			}
			printSetupStep("Starting WDA...")
			logger.Info("Starting WDA on device %s (port: %d)", udid, runner.Port())
			if err := runner.Start(ctx); err != nil {
				logger.Error("WDA start failed: %v", err)
				runner.Cleanup()
				return nil, nil, fmt.Errorf("WDA start failed: %w", err)
			}
			logger.Info("WDA started successfully on port %d", runner.Port())
			printSetupSuccess("WDA started")
			printSetupSuccess(fmt.Sprintf("WDA port: %d", runner.Port()))
		}
		client = wdadriver.NewClient(runner.Port())
	}
	started = true

	// stopWDA stops the WDA this run started. An attached WDA belongs to
	// whatever started it, and one kept for --reuse-wda to the next run, so
	// for those only this run's session is ended and the WDA is left running.
	stopWDA := func() {
		if runner != nil && !reuse {
			runner.Cleanup()
			return
		}
		if runner != nil {
			defer runner.Release()
		}
		if err := client.DeleteSessionWithin(sessionEndTimeout); err != nil {
			logger.Debug("ending the session on the attached WDA: %v", err)
		}
	}

	// 6. Get device info
	deviceInfo, err := getIOSDeviceInfoFn(udid)
	if err != nil {
		stopWDA()
		return nil, nil, fmt.Errorf("get device info: %w", err)
	}

	// 7. Query the app's version and build number.
	//
	// simctl can only reach an installed simulator app, so on a physical device
	// the same two keys are read from the .app being tested instead — that is
	// the binary the run is about, and without it a real-device report carries
	// no version at all.
	appVersion, appBuild := "", ""
	if cfg.AppID != "" && isSimulator {
		appVersion, appBuild = getIOSAppVersionAndBuild(udid, cfg.AppID)
	}
	if appVersion == "" && appBuild == "" && cfg.AppFile != "" {
		appVersion, appBuild = readBundleVersionAndBuild(cfg.AppFile)
	}

	// 8. Get screen size (read again on first use if this read fails)
	var screenW, screenH int
	if w, h, err := client.WindowSize(); err == nil {
		screenW, screenH = w, h
	} else {
		logger.Warn("WDA did not report the screen size at startup (read again when needed): %v", err)
	}

	platformInfo := &core.PlatformInfo{
		Platform:     "ios",
		OSVersion:    deviceInfo.OSVersion,
		DeviceName:   deviceInfo.Name,
		DeviceID:     udid,
		IsSimulator:  deviceInfo.IsSimulator,
		ScreenWidth:  screenW,
		ScreenHeight: screenH,
		AppID:        cfg.AppID,
		AppVersion:   appVersion,
		AppBuild:     appBuild,
	}

	// 9. Create driver
	wdaDrv := wdadriver.NewDriver(client, platformInfo, udid)
	wdaDrv.SetAppFile(cfg.AppFile)
	client.SetLaunchEnv(cfg.LaunchEnv)
	client.SetExtraSettings(cfg.WDASettings)

	// Cleanup function
	cleanup := stopWDA

	var driver core.Driver = wdaDrv

	// 10. Wrap driver with Flutter VM Service fallback (simulator only)
	if !cfg.NoFlutterFallback && isSimulator {
		fw := flutter.WrapIOS(wdaDrv, nil, udid, cfg.AppID)
		driver = fw
		origCleanup := cleanup
		cleanup = func() {
			if fd, ok := fw.(*flutter.FlutterDriver); ok {
				fd.Close()
			}
			origCleanup()
		}
	}

	return driver, cleanup, nil
}

// findIOSDevice finds an available iOS device (booted simulator or connected physical device).
// Prefers simulators over physical devices.
func findIOSDevice() (string, error) {
	// First, try to find a booted simulator
	udid, err := findBootedSimulator()
	if err == nil && udid != "" {
		return udid, nil
	}

	// No simulator found, try to find a connected physical device
	udid, err = findConnectedDevice()
	if err == nil && udid != "" {
		return udid, nil
	}

	return "", fmt.Errorf("no iOS device found (no booted simulator or connected physical device)")
}

// iosTargetsSimulator reports whether an iOS WDA run will target a simulator
// rather than a real device, so --team-id (code signing) and --app-file aren't
// required. --auto-start-emulator and --start-simulator both imply simulators
// (you can't auto-create a real device), and crucially this is evaluated before
// any simulator is booted — so it must not depend on hasBootedSimulator() in
// those cases, which is the bug behind --auto-start-emulator erroring for
// simulators (#111). Otherwise fall back to the named device, or a
// currently-booted simulator.
func iosTargetsSimulator(cfg *RunConfig) bool {
	switch {
	case cfg.AutoStartEmulator, cfg.StartSimulator != "":
		return true
	case len(cfg.Devices) > 0:
		return isIOSSimulator(cfg.Devices[0])
	default:
		return hasBootedSimulator()
	}
}

// hasBootedSimulator returns true if any iOS simulator is currently booted.
func hasBootedSimulator() bool {
	_, err := findBootedSimulator()
	return err == nil
}

// findBootedSimulator finds the UDID of a booted iOS simulator.
func findBootedSimulator() (string, error) {
	out, err := runCommand("xcrun", "simctl", "list", "devices", "booted", "-j")
	if err != nil {
		return "", err
	}

	// Parse JSON to find booted device
	var data map[string]interface{}
	if err := json.Unmarshal([]byte(out), &data); err != nil {
		return "", err
	}

	devices, ok := data["devices"].(map[string]interface{})
	if !ok {
		return "", fmt.Errorf("no devices in simctl output")
	}

	for runtime, deviceList := range devices {
		// Only consider iOS simulators — skip tvOS, watchOS, visionOS
		if !strings.Contains(runtime, "iOS-") {
			continue
		}
		if list, ok := deviceList.([]interface{}); ok {
			for _, device := range list {
				if deviceMap, ok := device.(map[string]interface{}); ok {
					if udid, ok := deviceMap["udid"].(string); ok && udid != "" {
						// Skip simulators whose WDA port is already in use
						if wdaPortBusy(udid) {
							logger.Info("Skipping booted simulator %s: port %d in use", udid, wdadriver.PortFromUDID(udid))
							continue
						}
						return udid, nil
					}
				}
			}
		}
	}

	return "", fmt.Errorf("no available booted iOS simulator found")
}

// findConnectedDevice finds a connected physical iOS device using go-ios.
func findConnectedDevice() (string, error) {
	list, err := goios.ListDevices()
	if err != nil {
		return "", fmt.Errorf("failed to list devices: %w", err)
	}

	for _, d := range list.DeviceList {
		serial := d.Properties.SerialNumber
		if serial != "" {
			return serial, nil
		}
	}

	return "", fmt.Errorf("no connected physical device found")
}

// isIOSSimulator checks if the given UDID is a simulator.
func isIOSSimulator(udid string) bool {
	cmd := exec.Command("xcrun", "simctl", "list", "devices", "-j")
	output, err := cmd.Output()
	if err != nil {
		return false
	}

	var data map[string]interface{}
	if err := json.Unmarshal(output, &data); err != nil {
		return false
	}

	devices, ok := data["devices"].(map[string]interface{})
	if !ok {
		return false
	}

	for _, deviceList := range devices {
		if list, ok := deviceList.([]interface{}); ok {
			for _, device := range list {
				if deviceMap, ok := device.(map[string]interface{}); ok {
					if deviceUDID, ok := deviceMap["udid"].(string); ok && deviceUDID == udid {
						return true
					}
				}
			}
		}
	}

	return false
}

// getPhysicalDeviceInfo gets information about a physical iOS device using go-ios.
func getPhysicalDeviceInfo(udid string) (*iosDeviceInfo, error) {
	entry, err := goios.GetDevice(udid)
	if err != nil {
		return nil, fmt.Errorf("device %s not found: %w (is the device connected and trusted?)", udid, err)
	}

	values, err := goios.GetValues(entry)
	if err != nil {
		return nil, fmt.Errorf("failed to get device info: %w", err)
	}

	name := values.Value.DeviceName
	if name == "" {
		name = values.Value.ProductType
	}
	if name == "" {
		name = "iOS Device"
	}

	return &iosDeviceInfo{
		Name:        name,
		OSVersion:   values.Value.ProductVersion,
		IsSimulator: false,
	}, nil
}

// getIOSDeviceInfo gets information about an iOS device (simulator or physical).
func getIOSDeviceInfo(udid string) (*iosDeviceInfo, error) {
	if isIOSSimulator(udid) {
		simInfo, err := getSimulatorInfo(udid)
		if err != nil {
			return nil, err
		}
		return &iosDeviceInfo{
			Name:        simInfo.Name,
			OSVersion:   simInfo.OSVersion,
			IsSimulator: true,
		}, nil
	}

	return getPhysicalDeviceInfo(udid)
}

// installOnDevice installs on a physical device; a variable so tests can
// replace it.
var installOnDevice = iosinstall.Install

// installIOSApp installs an app on an iOS device (simulator or physical).
//
// A physical device goes through iosinstall: `xcrun devicectl device install
// app` (Apple's CoreDevice installer, iOS 17+ friendly), falling back to the
// go-ios zip conduit when devicectl is missing or fails.
// MAESTRO_RUNNER_IOS_INSTALLER=zipconduit skips devicectl and =devicectl
// returns devicectl's error instead of falling back. The install itself is
// time-bounded, so an unresponsive install service surfaces as an error instead
// of hanging forever.
func installIOSApp(udid string, appPath string, isSimulator bool) error {
	if isSimulator {
		return installViaSimctl(udid, appPath)
	}
	path, err := installOnDevice(udid, appPath)
	if errors.Is(err, iosinstall.ErrTimeout) && path == iosinstall.GoIOS {
		return fmt.Errorf("app install: %w (try: xcrun devicectl device install app --device %s %s)", err, udid, appPath)
	}
	if err != nil {
		return fmt.Errorf("app install: %w", err)
	}
	logger.Debug("installed %s on %s with %s", appPath, udid, path)
	return nil
}

// installViaSimctl installs on a simulator. Wrapped in a timeout so a stuck
// simulator can't freeze the whole run.
func installViaSimctl(udid, appPath string) error {
	ctx, cancel := context.WithTimeout(context.Background(), installTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "xcrun", "simctl", "install", udid, appPath).CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		return fmt.Errorf("simctl install timed out after %v", installTimeout)
	}
	if err != nil {
		return fmt.Errorf("simctl install failed: %w\nOutput: %s", err, out)
	}
	return nil
}

// getSimulatorInfo gets information about an iOS simulator.
func getSimulatorInfo(udid string) (*simulatorInfo, error) {
	out, err := runCommand("xcrun", "simctl", "list", "devices", "-j")
	if err != nil {
		return nil, err
	}

	// Parse JSON properly
	var data struct {
		Devices map[string][]struct {
			Name  string `json:"name"`
			UDID  string `json:"udid"`
			State string `json:"state"`
		} `json:"devices"`
	}

	if err := json.Unmarshal([]byte(out), &data); err != nil {
		return nil, fmt.Errorf("failed to parse simctl output: %w", err)
	}

	// Search for the device by UDID
	for runtime, devices := range data.Devices {
		for _, device := range devices {
			if device.UDID == udid {
				// Extract iOS version from runtime string
				// Example: "com.apple.CoreSimulator.SimRuntime.iOS-26-1" -> "26.1"
				osVersion := extractIOSVersion(runtime)
				return &simulatorInfo{
					Name:      device.Name,
					OSVersion: osVersion,
					State:     device.State,
				}, nil
			}
		}
	}

	return nil, fmt.Errorf("simulator %s not found", udid)
}

// extractIOSVersion extracts the iOS version from a runtime string.
// Example: "com.apple.CoreSimulator.SimRuntime.iOS-26-1" -> "26.1"
func extractIOSVersion(runtime string) string {
	// Look for iOS version pattern
	parts := strings.Split(runtime, ".")
	if len(parts) > 0 {
		lastPart := parts[len(parts)-1]
		if strings.HasPrefix(lastPart, "iOS-") {
			version := strings.TrimPrefix(lastPart, "iOS-")
			version = strings.ReplaceAll(version, "-", ".")
			return version
		}
	}
	return runtime
}

// getIOSAppVersionAndBuild reads an installed simulator app's marketing version
// and build number — CFBundleShortVersionString and CFBundleVersion.
//
// One release version covers many CI builds, so the version alone does not say
// which binary a run used. Both live in the same Info.plist.
func getIOSAppVersionAndBuild(udid, bundleID string) (version, build string) {
	if bundleID == "" {
		return "", ""
	}

	// Get app container path
	out, err := runCommand("xcrun", "simctl", "get_app_container", udid, bundleID)
	if err != nil {
		return "", ""
	}

	appPath := strings.TrimSpace(out)
	if appPath == "" {
		return "", ""
	}

	return readBundleVersionAndBuild(appPath)
}

// readBundleVersionAndBuild reads the two version keys out of a .app bundle's
// Info.plist. Either is empty when it cannot be read, since a missing version is
// worth reporting as unknown rather than failing a run over.
func readBundleVersionAndBuild(appPath string) (version, build string) {
	plistPath := filepath.Join(appPath, "Info.plist")
	read := func(key string) string {
		out, err := runCommand("/usr/libexec/PlistBuddy", "-c", "Print "+key, plistPath)
		if err != nil {
			return ""
		}
		return strings.TrimSpace(out)
	}
	return read("CFBundleShortVersionString"), read("CFBundleVersion")
}

// autoDetectIOSDevices finds up to N available booted iOS simulators that are not in use.
// Excludes tvOS, watchOS, visionOS simulators and simulators whose WDA port is already bound.
// Returns available devices (may be fewer than count) and an error only if zero found.
func autoDetectIOSDevices(count int) ([]string, error) {
	out, err := runCommand("xcrun", "simctl", "list", "devices", "booted", "-j")
	if err != nil {
		return nil, fmt.Errorf("failed to list iOS devices: %w", err)
	}

	var data struct {
		Devices map[string][]struct {
			UDID string `json:"udid"`
		} `json:"devices"`
	}
	if err := json.Unmarshal([]byte(out), &data); err != nil {
		return nil, fmt.Errorf("failed to parse simctl output: %w", err)
	}

	var devices []string
	for runtime, devList := range data.Devices {
		// Only consider iOS simulators
		if !strings.Contains(runtime, "iOS-") {
			continue
		}
		for _, dev := range devList {
			if dev.UDID == "" {
				continue
			}
			// Skip simulators whose WDA port is already in use
			if wdaPortBusy(dev.UDID) {
				logger.Info("Skipping booted simulator %s: port %d in use", dev.UDID, wdadriver.PortFromUDID(dev.UDID))
				continue
			}
			devices = append(devices, dev.UDID)
		}
	}

	if len(devices) == 0 {
		return nil, fmt.Errorf("no available booted iOS simulators found\nHint: Start %d simulator(s) or specify devices with --device", count)
	}

	// Return up to count devices
	if len(devices) > count {
		devices = devices[:count]
	}

	return devices, nil
}

// isIOSDeviceID reports whether id is an iOS simulator or a connected
// iPhone, for a --device given without --platform. Only macOS has either.
var isIOSDeviceID = func(id string) bool {
	if runtime.GOOS != "darwin" || id == "" {
		return false
	}
	if isIOSSimulator(id) {
		return true
	}
	udids, err := listPhysicalIOSUDIDs()
	if err != nil {
		return false
	}
	for _, u := range udids {
		if strings.EqualFold(u, id) {
			return true
		}
	}
	return false
}

// listPhysicalIOSUDIDs returns the UDIDs of every physical iOS device attached
// over usbmux. Unlike findConnectedDevice it does not stop at the first one —
// the `devices` command needs the whole list.
func listPhysicalIOSUDIDs() ([]string, error) {
	list, err := goios.ListDevices()
	if err != nil {
		return nil, fmt.Errorf("failed to list devices: %w", err)
	}
	udids := make([]string, 0, len(list.DeviceList))
	for _, d := range list.DeviceList {
		if serial := d.Properties.SerialNumber; serial != "" {
			udids = append(udids, serial)
		}
	}
	return udids, nil
}

// iosDriverName returns the iOS driver a --driver value selects. Unset means
// the iOS default, devicelab; "uiautomator2" is the Android driver and on iOS
// is taken as unset too, as it always was.
func iosDriverName(driver string) string {
	d := strings.ToLower(driver)
	if d == "" || d == "uiautomator2" {
		return "devicelab"
	}
	return d
}
