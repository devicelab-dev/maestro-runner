package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/apksim"
	"github.com/devicelab-dev/maestro-runner/pkg/core"
	"github.com/devicelab-dev/maestro-runner/pkg/device"
	devicelabdriver "github.com/devicelab-dev/maestro-runner/pkg/driver/devicelab"
	uia2driver "github.com/devicelab-dev/maestro-runner/pkg/driver/uiautomator2"
	"github.com/devicelab-dev/maestro-runner/pkg/flutter"
	"github.com/devicelab-dev/maestro-runner/pkg/logger"
	"github.com/devicelab-dev/maestro-runner/pkg/maestro"
	"github.com/devicelab-dev/maestro-runner/pkg/uiautomator2"
)

// useAndroidTCPForward decides whether to force TCP-to-TCP adb forwards
// (instead of the default Linux/Mac unix-socket forward) for Android
// drivers. Returns true when either the explicit cfg flag is set, OR
// $DEVICEFARM_DEVICE_UDID is in the environment (AWS Device Farm test
// spec sets that on every run — its adb-proxy sandbox blocks
// localfilesystem:/localabstract: forwards but allows plain tcp:,
// see issue #83).
func useAndroidTCPForward(cfg *RunConfig) bool {
	if cfg != nil && cfg.AndroidTCPForward {
		return true
	}
	if os.Getenv("DEVICEFARM_DEVICE_UDID") != "" {
		return true
	}
	return false
}

// CreateAndroidDriver creates an Android driver based on cfg.Driver type.
// Exported for library use.
func CreateAndroidDriver(cfg *RunConfig) (core.Driver, func(), error) {
	requestedDriver := strings.ToLower(cfg.Driver)
	driverType := requestedDriver
	if driverType == "" {
		// DeviceLab is the default Android driver: on the TestHive suites it
		// matched UIAutomator2 on pass rate and ran ~1.5-2x faster. Pass
		// --driver uiautomator2 to use the older path.
		driverType = "devicelab"
	}

	// 1. Connect to device
	deviceID := getFirstDevice(cfg)
	if deviceID != "" {
		printSetupStep(fmt.Sprintf("Connecting to device %s...", deviceID))
		logger.Info("Connecting to Android device: %s", deviceID)
	} else {
		printSetupStep("Connecting to device...")
		logger.Info("Auto-detecting Android device...")
	}
	dev, err := device.New(deviceID)
	if err != nil {
		logger.Error("Failed to connect to device: %v", err)

		// Enhance NoDevicesError with actual command context
		var noDevErr *device.NoDevicesError
		if errors.As(err, &noDevErr) {
			enhanceNoDevicesError(noDevErr, cfg)
		}

		return nil, nil, fmt.Errorf("connect to device: %w", err)
	}

	// Get device info for reporting
	info, err := dev.Info()
	if err != nil {
		logger.Error("Failed to get device info: %v", err)
		return nil, nil, fmt.Errorf("get device info: %w", err)
	}
	logger.Info("Device info: %s %s, SDK %s, Serial %s, Emulator: %v",
		info.Brand, info.Model, info.SDK, info.Serial, info.IsEmulator)
	printSetupSuccess(fmt.Sprintf("Connected to %s %s (SDK %s)", info.Brand, info.Model, info.SDK))
	if driverType, err = resolveApksimDriver(requestedDriver, driverType, info.IsApksim); err != nil {
		return nil, nil, err
	}

	// 2. Check if device is already in use
	// Do this BEFORE starting servers which would kill the other instance's server
	var (
		apksimSock     *apksim.Client // apksim, control-socket driver only
		apksimInstance string         // apksim, DeviceLab agent inside the app
		releaseClaim   func()         // apksim only: the driver cleanup's, or ours on failure
	)
	switch driverType {
	case "uiautomator2":
		socketPath := dev.DefaultSocketPath()
		if device.IsOwnerAlive(socketPath) {
			return nil, nil, fmt.Errorf("device %s is already in use\n"+
				"Another maestro-runner instance may be using this device.\n"+
				"Socket: %s\n"+
				"Hint: Wait for it to finish or use a different device", dev.Serial(), socketPath)
		}
	case "devicelab":
		if info.IsApksim {
			// The agent runs inside the app and has no socket on the device;
			// the instance is claimed as for the control-socket driver.
			if apksimInstance, err = apksim.InstanceFor(dev); err != nil {
				return nil, nil, err
			}
			if releaseClaim, err = claimApksimInstance(dev.Serial(), apksimInstance); err != nil {
				return nil, nil, err
			}
			defer func() {
				if releaseClaim != nil {
					releaseClaim()
				}
			}()
			break
		}
		socketPath := dev.DeviceLabDriverSocketPath()
		if device.IsOwnerAlive(socketPath) {
			return nil, nil, fmt.Errorf("device %s is already in use by DeviceLab driver\n"+
				"Another maestro-runner instance may be using this device.\n"+
				"Socket: %s\n"+
				"Hint: Wait for it to finish or use a different device", dev.Serial(), socketPath)
		}
	case apksimDriverName:
		instance, err := apksim.InstanceFor(dev)
		if err != nil {
			return nil, nil, err
		}
		if releaseClaim, err = claimApksimInstance(dev.Serial(), instance); err != nil {
			return nil, nil, err
		}
		apksimSock = apksim.NewClient(instance)
		defer func() {
			if releaseClaim != nil {
				releaseClaim()
			}
		}()
	}

	// 3. Install app if specified
	if cfg.AppFile != "" && !cfg.NoAppInstall {
		printSetupStep(fmt.Sprintf("Installing app: %s", cfg.AppFile))
		logger.Info("Installing app: %s", cfg.AppFile)
		if apksimSock != nil {
			stopApksimApp(apksimSock, cfg.AppID)
		}
		if apksimInstance != "" {
			stopApksimApp(apksim.NewClient(apksimInstance), cfg.AppID)
		}
		if err := dev.Install(cfg.AppFile); err != nil {
			logger.Error("App installation failed: %v", err)
			return nil, nil, fmt.Errorf("install app: %w", err)
		}
		logger.Info("App installed successfully")
		printSetupSuccess("App installed")
	}

	// 4. Create driver based on type
	var driver core.Driver
	var cleanup func()

	switch driverType {
	case "uiautomator2":
		driver, cleanup, err = createUIAutomator2Driver(cfg, dev, info)
	case "devicelab":
		if apksimInstance != "" {
			if err = prepareApksimAgent(cfg, dev, apksimInstance); err != nil {
				return nil, nil, err
			}
		}
		driver, cleanup, err = createDeviceLabDriver(cfg, dev, info)
		if apksimInstance != "" {
			if err != nil {
				dev.StopApksimSpare()
			} else {
				inner := cleanup
				cleanup = func() {
					inner()
					dev.StopApksimSpare()
				}
			}
		}
	case apksimDriverName:
		driver, cleanup, err = createApksimDriver(cfg, dev, apksimSock, info)
	case "appium":
		return createAppiumDriver(cfg)
	default:
		return nil, nil, fmt.Errorf("unsupported driver: %s (use uiautomator2, devicelab, apksim, or appium)", driverType)
	}
	if err != nil {
		return nil, nil, err
	}

	if releaseClaim != nil {
		stop, release := cleanup, releaseClaim
		cleanup = func() {
			stop()
			release()
		}
		releaseClaim = nil
	}

	// 5. Wrap driver with Flutter VM Service fallback (lazy connection). Not on
	// apksim: the fallback forwards a port to the app's VM service.
	if !cfg.NoFlutterFallback && !info.IsApksim {
		socketPath := fmt.Sprintf("/tmp/%s-flutter.sock", dev.Serial())
		fw := flutter.Wrap(driver, nil, dev, cfg.AppID, socketPath)
		driver = fw
		origCleanup := cleanup
		cleanup = func() {
			if fd, ok := fw.(*flutter.FlutterDriver); ok {
				fd.Close()
			}
			origCleanup()
		}
	}

	if cfg.ShareHierarchy {
		stopShare := shareHierarchy(dev.Serial(), driver)
		innerCleanup := cleanup
		cleanup = func() {
			stopShare()
			innerCleanup()
		}
	}

	return driver, cleanup, nil
}

// createUIAutomator2Driver creates a direct UIAutomator2 driver (no Appium server needed).
func createUIAutomator2Driver(cfg *RunConfig, dev *device.AndroidDevice, info device.DeviceInfo) (core.Driver, func(), error) {
	// 1. Check/install UIAutomator2 APKs
	if !cfg.NoDriverInstall && !dev.IsInstalled(device.UIAutomator2Server) {
		printSetupStep("Installing UIAutomator2 APKs...")
		apksDir, err := getDriversDir("android")
		if err != nil {
			return nil, nil, fmt.Errorf("failed to locate drivers directory: %w", err)
		}
		if err := dev.InstallUIAutomator2(apksDir); err != nil {
			return nil, nil, fmt.Errorf("install UIAutomator2: %w", err)
		}
		printSetupSuccess("UIAutomator2 installed")
	}

	// 2. Start UIAutomator2 server
	printSetupStep("Starting UIAutomator2 server...")
	logger.Info("Starting UIAutomator2 server on device %s", dev.Serial())
	uia2Cfg := device.DefaultUIAutomator2Config()
	if cfg.DriverStartTimeout > 0 {
		uia2Cfg.Timeout = time.Duration(cfg.DriverStartTimeout) * time.Second
		logger.Info("Overriding UIAutomator2 start timeout to %v (--driver-start-timeout)", uia2Cfg.Timeout)
	}
	if useAndroidTCPForward(cfg) {
		uia2Cfg.TCPForward = true
		logger.Info("Android: using TCP-to-TCP adb forward (AWS DF / --android-tcp-forward)")
	}
	if err := dev.StartUIAutomator2(uia2Cfg); err != nil {
		logger.Error("Failed to start UIAutomator2: %v", err)
		return nil, nil, fmt.Errorf("start UIAutomator2: %w", err)
	}

	// Debug: Print socket/port info
	if dev.SocketPath() != "" {
		fmt.Printf("  → Socket: %s\n", dev.SocketPath())
	} else if dev.LocalPort() != 0 {
		fmt.Printf("  → Port: %d\n", dev.LocalPort())
	}

	// Verify server is actually responding
	if !dev.IsUIAutomator2Running() {
		return nil, nil, fmt.Errorf("UIAutomator2 server not responding after start")
	}
	printSetupSuccess("UIAutomator2 server started")

	// 3. Create client
	var client *uiautomator2.Client
	if dev.SocketPath() != "" {
		client = uiautomator2.NewClient(dev.SocketPath())
	} else {
		client = uiautomator2.NewClientTCP(dev.LocalPort())
	}

	// Set log path to report folder
	if cfg.OutputDir != "" {
		client.SetLogPath(filepath.Join(cfg.OutputDir, "client.log"))
	}

	// 4. Create session
	printSetupStep("Creating session...")
	logger.Info("Creating UIAutomator2 session with capabilities: Platform=Android, Device=%s", info.Model)
	caps := uiautomator2.Capabilities{
		PlatformName: "Android",
		DeviceName:   info.Model,
	}
	if err := client.CreateSession(caps); err != nil {
		logger.Error("Failed to create session: %v", err)
		if stopErr := dev.StopUIAutomator2(); stopErr != nil {
			logger.Warn("failed to stop UIAutomator2 after session failure: %v", stopErr)
		}
		return nil, nil, fmt.Errorf("create session: %w", err)
	}
	logger.Info("Session created successfully: %s", client.SessionID())
	printSetupSuccess("Session created")

	// Set waitForIdle timeout - configurable via --wait-for-idle-timeout or config.yaml
	// Default is 5000ms which balances speed and reliability
	// Set to 0 to disable (faster but may miss animations)
	//
	// enableMultiWindows=true makes the server's page source and element search
	// span ALL accessibility windows, not just the focused one. Without it,
	// content in a separate window — AlertDialogs, permission prompts, and
	// Material ExposedDropdownMenu / Spinner popups (ListPopupWindow) — is
	// invisible, so tapOn an item reports "no such element" even though it is on
	// screen (issue #93). Stock Maestro's instrumentation always traverses all
	// windows; this aligns the uiautomator2 driver with that behavior.
	if err := client.SetAppiumSettings(map[string]interface{}{
		"waitForIdleTimeout": cfg.WaitForIdleTimeout,
		"enableMultiWindows": true,
	}); err != nil {
		fmt.Printf("  %s⚠%s Warning: failed to set appium settings: %v\n", color(colorYellow), color(colorReset), err)
	}

	// Enable server-side element polling (implicitWait=100ms).
	// Each FindElement call polls on-device for up to 100ms before returning,
	// catching elements that appear mid-animation without extra round-trips.
	if err := client.SetImplicitWait(100 * time.Millisecond); err != nil {
		fmt.Printf("  %s⚠%s Warning: failed to set implicit wait: %v\n", color(colorYellow), color(colorReset), err)
	}

	// 5. Query app version and build number from device if appId is known
	appVersion, appBuild := "", ""
	if cfg.AppID != "" {
		appVersion, appBuild = dev.GetAppVersionAndBuild(cfg.AppID)
	}

	// 6. Get screen size
	var screenW, screenH int
	devInfo, err := client.GetDeviceInfo()
	if err == nil && devInfo.RealDisplaySize != "" {
		parts := strings.Split(devInfo.RealDisplaySize, "x")
		if len(parts) == 2 {
			screenW, _ = strconv.Atoi(parts[0])
			screenH, _ = strconv.Atoi(parts[1])
		}
	}
	if screenW == 0 || screenH == 0 {
		// Fallback: wm size
		if output, err := dev.Shell("wm size"); err == nil {
			output = strings.TrimSpace(output)
			if idx := strings.LastIndex(output, ":"); idx != -1 {
				output = strings.TrimSpace(output[idx+1:])
			}
			parts := strings.Split(output, "x")
			if len(parts) == 2 {
				screenW, _ = strconv.Atoi(strings.TrimSpace(parts[0]))
				screenH, _ = strconv.Atoi(strings.TrimSpace(parts[1]))
			}
		}
	}

	// 7. Create driver
	platformInfo := &core.PlatformInfo{
		Platform:     "android",
		DeviceID:     info.Serial,
		DeviceName:   fmt.Sprintf("%s %s", info.Brand, info.Model),
		OSVersion:    info.SDK,
		IsSimulator:  info.IsEmulator,
		ScreenWidth:  screenW,
		ScreenHeight: screenH,
		AppID:        cfg.AppID,
		AppVersion:   appVersion,
		AppBuild:     appBuild,
	}
	driver := uia2driver.New(client, platformInfo, dev)
	driver.SetLocationProvisioner(func() error {
		apksDir, err := getDriversDir("android")
		if err != nil {
			return err
		}
		return dev.InstallAppiumSettings(apksDir)
	})
	// Typing frequency is applied centrally by the executor (flow_runner) to
	// every driver that supports it, honouring --typing-frequency and a flow's
	// typingFrequency:. No per-driver wiring is needed here.

	// Cleanup function (silent)
	cleanup := func() {
		driver.StopMockLocation()
		if err := client.Close(); err != nil {
			logger.Debug("failed to close client during cleanup: %v", err)
		}
		if err := dev.StopUIAutomator2(); err != nil {
			logger.Warn("failed to stop UIAutomator2 during cleanup: %v", err)
		}
	}

	return driver, cleanup, nil
}

// noAndroidDevicesMessage explains what to do about having no usable device.
// The iOS path has carried a Hint line for a while; this brings Android to
// parity, and names the case the bare message used to hide — every attached
// device already being driven by another run.
func noAndroidDevicesMessage(busy, notReady int) string {
	switch {
	case busy > 0:
		return fmt.Sprintf("no available Android devices: all %d attached device(s) are already in use by another maestro-runner\n"+
			"Hint: wait for the other run to finish, attach another device, or target one explicitly with --device <serial>", busy)
	case notReady > 0:
		return fmt.Sprintf("no available Android devices: %d attached device(s) are offline or unauthorized\n"+
			"Hint: unlock the device and accept the USB debugging prompt, then check `adb devices`", notReady)
	default:
		return "no available Android devices found\n" +
			"Hint: connect a device with USB debugging on, start an emulator, or pass --auto-start-emulator.\n" +
			"      `maestro-runner devices` lists what this machine can see."
	}
}

// adbQueryTimeout bounds the adb calls made before a device is picked. A
// stuck adb server would otherwise hang the run before it starts.
var adbQueryTimeout = 30 * time.Second

// adbQuery runs a short adb command and returns its stdout, killing adb if
// it runs past adbQueryTimeout.
func adbQuery(args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), adbQueryTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "adb", args...)
	cmd.WaitDelay = time.Second // don't wait on a child that kept the pipe
	out, err := cmd.Output()
	if ctx.Err() == context.DeadlineExceeded {
		return out, fmt.Errorf("adb %s timed out after %s", strings.Join(args, " "), adbQueryTimeout)
	}
	return out, err
}

// autoDetectAndroidDevices finds up to N available Android devices that are not in use.
// Skips devices whose UIAutomator2 socket is already bound by another maestro-runner instance.
// Returns available devices (may be fewer than count) and an error only if zero found.
func autoDetectAndroidDevices(count int) ([]string, error) {
	// Use adb devices to list all connected devices
	out, err := adbQuery("devices")
	if err != nil {
		return nil, fmt.Errorf("failed to list Android devices: %w", err)
	}

	// Parse output to find device serials
	var devices []string
	// Tracked so the failure can distinguish "nothing is plugged in" from
	// "everything plugged in is already driven by another run" — the fixes are
	// completely different, and the old message covered both.
	var busy, notReady int
	lines := strings.Split(string(out), "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "List of devices") || strings.HasPrefix(line, "*") {
			continue
		}
		// Line format: "serial\tdevice"
		parts := strings.Fields(line)
		if len(parts) < 2 {
			continue
		}
		if parts[1] != "device" {
			// offline / unauthorized — attached, but not usable yet.
			notReady++
			continue
		}
		serial := parts[0]
		// Skip devices whose socket is already in use
		socketPath := fmt.Sprintf("/tmp/uia2-%s.sock", serial)
		if isSocketInUse(socketPath) {
			logger.Info("Skipping device %s: socket %s in use", serial, socketPath)
			busy++
			continue
		}
		devices = append(devices, serial)
	}

	if len(devices) == 0 {
		return nil, errors.New(noAndroidDevicesMessage(busy, notReady))
	}

	// Return up to count devices
	if len(devices) > count {
		devices = devices[:count]
	}

	return devices, nil
}

// createDeviceLabDriver creates a DeviceLab Android Driver (WebSocket-based).
// Uses the same uiautomator2.Driver but with a WebSocket transport instead of HTTP.
func createDeviceLabDriver(cfg *RunConfig, dev *device.AndroidDevice, info device.DeviceInfo) (core.Driver, func(), error) {
	// 1. Check/install DeviceLab driver APKs (always check for updates). On
	// apksim the agent for the app is already installed (prepareApksimAgent).
	if !cfg.NoDriverInstall && !dev.ApksimInProcess() {
		apksDir, err := getDriversDir("android")
		if err != nil {
			return nil, nil, fmt.Errorf("failed to locate drivers directory: %w", err)
		}
		if err := dev.InstallDeviceLabDriver(apksDir); err != nil {
			return nil, nil, fmt.Errorf("install DeviceLab driver: %w", err)
		}
	}

	// 2. Start DeviceLab Android Driver
	printSetupStep("Starting DeviceLab driver...")
	logger.Info("Starting DeviceLab driver on device %s", dev.Serial())
	driverCfg := device.DefaultDeviceLabDriverConfig()
	if cfg.DriverStartTimeout > 0 {
		driverCfg.Timeout = time.Duration(cfg.DriverStartTimeout) * time.Second
		logger.Info("Overriding DeviceLab driver start timeout to %v (--driver-start-timeout)", driverCfg.Timeout)
	}
	if useAndroidTCPForward(cfg) {
		driverCfg.TCPForward = true
		logger.Info("Android: using TCP-to-TCP adb forward (AWS DF / --android-tcp-forward)")
	}
	if err := dev.StartDeviceLabDriver(driverCfg); err != nil {
		logger.Error("Failed to start DeviceLab driver: %v", err)
		return nil, nil, fmt.Errorf("start DeviceLab driver: %w", err)
	}

	if dev.DeviceLabDriverSocket() != "" {
		fmt.Printf("  → Socket: %s\n", dev.DeviceLabDriverSocket())
	} else if dev.DeviceLabDriverLocalPort() != 0 {
		fmt.Printf("  → Port: %d\n", dev.DeviceLabDriverLocalPort())
	}

	if !dev.IsDeviceLabDriverRunning() {
		return nil, nil, fmt.Errorf("DeviceLab driver not responding after start")
	}
	printSetupSuccess("DeviceLab driver started")

	// 3. Create WebSocket client
	var wsClient *maestro.Client
	if dev.DeviceLabDriverSocket() != "" {
		wsClient = maestro.NewClient(dev.DeviceLabDriverSocket())
	} else {
		wsClient = maestro.NewClientTCP(dev.DeviceLabDriverLocalPort())
	}

	wsClient.SetToken(dev.DeviceLabDriverToken())
	if cfg.OutputDir != "" {
		wsClient.SetLogPath(filepath.Join(cfg.OutputDir, "client.log"))
	}

	printSetupStep("Connecting WebSocket...")
	if err := wsClient.Connect(); err != nil {
		logger.Error("Failed to connect WebSocket: %v", err)
		if stopErr := dev.StopDeviceLabDriver(); stopErr != nil {
			logger.Warn("failed to stop DeviceLab driver after connect failure: %v", stopErr)
		}
		return nil, nil, fmt.Errorf("connect WebSocket: %w", err)
	}
	printSetupSuccess("WebSocket connected")

	// 4. Create adapter and session
	adapter := maestro.NewAdapter(wsClient)

	printSetupStep("Creating session...")
	logger.Info("Creating DeviceLab driver session")
	session, err := adapter.CreateSession()
	if err != nil {
		logger.Error("Failed to create session: %v", err)
		wsClient.Close()
		if stopErr := dev.StopDeviceLabDriver(); stopErr != nil {
			logger.Warn("failed to stop DeviceLab driver after session failure: %v", stopErr)
		}
		return nil, nil, fmt.Errorf("create session: %w", err)
	}
	logger.Info("Session created: %s (agent build %s)", session.SessionID, orUnknown(session.AgentBuild))
	if strings.HasSuffix(session.AgentBuild, "-dirty") {
		logger.Warn("the DeviceLab agent on the device was built from uncommitted source (%s)", session.AgentBuild)
	}
	printSetupSuccess("Session created")

	// Set waitForIdle timeout. MAESTRO_DEVICELAB_SETTLE_DIAG=1 also turns on
	// the agent's settle diagnostics (logcat, tag DeviceLabBridge).
	settings := map[string]interface{}{"waitForIdleTimeout": cfg.WaitForIdleTimeout}
	if os.Getenv("MAESTRO_DEVICELAB_SETTLE_DIAG") != "" {
		settings["settleDiagnostics"] = true
	}
	if cfg.ApksimFastIdle && dev.ApksimInProcess() {
		settings["inAppIdleIgnoresAnimations"] = true
	}
	if err := adapter.SetAppiumSettings(settings); err != nil {
		fmt.Printf("  %s⚠%s Warning: failed to set driver settings: %v\n", color(colorYellow), color(colorReset), err)
	}

	// Enable server-side element polling (implicitWait=100ms).
	// Each FindElement call polls on-device for up to 100ms before returning,
	// catching elements that appear mid-animation without extra round-trips.
	if err := adapter.SetImplicitWait(100 * time.Millisecond); err != nil {
		fmt.Printf("  %s⚠%s Warning: failed to set implicit wait: %v\n", color(colorYellow), color(colorReset), err)
	}

	// An agent that dies mid-run (its connection drops) is restarted, as the
	// iOS agent is; before, every later step of every later flow failed.
	wsClient.SetReviver(func() error {
		logger.Warn("DeviceLab agent connection on %s dropped; restarting the agent", dev.Serial())
		if err := dev.StopDeviceLabDriver(); err != nil {
			logger.Warn("stop DeviceLab driver before restart: %v", err)
		}
		if err := dev.StartDeviceLabDriver(driverCfg); err != nil {
			return fmt.Errorf("restart DeviceLab driver: %w", err)
		}
		if dev.DeviceLabDriverSocket() == "" {
			wsClient.SetTCPPort(dev.DeviceLabDriverLocalPort())
		}
		wsClient.SetToken(dev.DeviceLabDriverToken())
		if err := wsClient.Connect(); err != nil {
			return fmt.Errorf("reconnect WebSocket: %w", err)
		}
		if _, err := adapter.CreateSession(); err != nil {
			return fmt.Errorf("recreate session: %w", err)
		}
		if err := adapter.SetAppiumSettings(settings); err != nil {
			logger.Warn("reapply driver settings after restart: %v", err)
		}
		if err := adapter.SetImplicitWait(100 * time.Millisecond); err != nil {
			logger.Warn("reapply implicit wait after restart: %v", err)
		}
		logger.Info("DeviceLab agent on %s restarted", dev.Serial())
		return nil
	})

	// 5. Query app version and build number
	appVersion, appBuild := "", ""
	if cfg.AppID != "" {
		appVersion, appBuild = dev.GetAppVersionAndBuild(cfg.AppID)
	}

	// 6. Get screen size from session device info
	var screenW, screenH int
	if session.DeviceInfo.DisplaySize != "" {
		parts := strings.Split(session.DeviceInfo.DisplaySize, "x")
		if len(parts) == 2 {
			screenW, _ = strconv.Atoi(parts[0])
			screenH, _ = strconv.Atoi(parts[1])
		}
	}
	if screenW == 0 || screenH == 0 {
		// Fallback: wm size
		if output, err := dev.Shell("wm size"); err == nil {
			output = strings.TrimSpace(output)
			if idx := strings.LastIndex(output, ":"); idx != -1 {
				output = strings.TrimSpace(output[idx+1:])
			}
			parts := strings.Split(output, "x")
			if len(parts) == 2 {
				screenW, _ = strconv.Atoi(strings.TrimSpace(parts[0]))
				screenH, _ = strconv.Atoi(strings.TrimSpace(parts[1]))
			}
		}
	}

	// 7. Create driver (DeviceLab-specific driver with RPC support)
	platformInfo := &core.PlatformInfo{
		Platform:     "android",
		DeviceID:     info.Serial,
		DeviceName:   fmt.Sprintf("%s %s", info.Brand, info.Model),
		OSVersion:    info.SDK,
		IsSimulator:  info.IsEmulator,
		ScreenWidth:  screenW,
		ScreenHeight: screenH,
		AppID:        cfg.AppID,
		AppVersion:   appVersion,
		AppBuild:     appBuild,
	}
	driver := devicelabdriver.New(adapter, platformInfo, dev)

	// Wire background CDP socket monitor (push events from Java driver, polls /proc/net/unix every 100ms)
	cdpTracker := maestro.NewCDPTracker(wsClient)
	driver.SetCDPStateFunc(func() *core.CDPInfo {
		state := cdpTracker.Latest()
		if state == nil {
			return nil
		}
		return &core.CDPInfo{
			Available: state.Available,
			Socket:    state.Socket,
		}
	})

	// Enable WebView CDP element finding via ADB socket forwarding
	driver.SetWebViewForwarder(dev)

	cleanup := func() {
		driver.Close()
		if err := adapter.DeleteSession(); err != nil {
			logger.Debug("failed to delete session during cleanup: %v", err)
		}
		if err := wsClient.Close(); err != nil {
			logger.Debug("failed to close WebSocket client during cleanup: %v", err)
		}
		if err := dev.StopDeviceLabDriver(); err != nil {
			logger.Warn("failed to stop DeviceLab driver during cleanup: %v", err)
		}
	}

	return driver, cleanup, nil
}

// orUnknown names a value an older component does not report.
func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}
