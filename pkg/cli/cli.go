// Package cli provides the command-line interface for maestro-runner.
package cli

import (
	"fmt"
	"os"
	"runtime"

	"github.com/urfave/cli/v2"
)

// Build info — set at build time via -ldflags.
var (
	Version   = "dev"
	Commit    = "unknown"
	BuildDate = "unknown"
)

// GlobalFlags are available to all commands.
var GlobalFlags = []cli.Flag{
	&cli.StringFlag{
		Name:    "platform",
		Aliases: []string{"p"},
		Usage:   "Platform to run on (ios, android, web)",
		EnvVars: []string{"MAESTRO_PLATFORM"},
	},
	&cli.StringFlag{
		Name:    "device",
		Aliases: []string{"udid"},
		Usage:   "Device ID to run on (can be comma-separated)",
		EnvVars: []string{"MAESTRO_DEVICE"},
	},
	&cli.StringFlag{
		Name:    "driver",
		Aliases: []string{"d"},
		Usage:   "Driver to use. Android: devicelab (default) or uiautomator2 or appium, on apksim devicelab runs inside the app and uiautomator2 from outside (experimental); iOS: devicelab (default) or wda or appium (devicelab-legacy: the previous devicelab runner, kept for comparison); web: cdp. Leave unset to take each platform's default.",
		// Empty means "not chosen" — each platform then picks its default
		// (Android: devicelab, iOS: devicelab, web: cdp). Do not set a value here, or
		// it would leak in as an explicit choice on every platform.
		Value:   "",
		EnvVars: []string{"MAESTRO_DRIVER"},
	},
	&cli.StringFlag{
		Name:    "appium-url",
		Usage:   "Appium server URL (for appium driver)",
		Value:   "http://127.0.0.1:4723",
		EnvVars: []string{"APPIUM_URL"},
	},
	&cli.StringFlag{
		Name:    "appium-session-file",
		Usage:   "Write live Appium session info (sessionId, appiumUrl per device) to this JSON file for external tools to attach. Empty = disabled.",
		EnvVars: []string{"MAESTRO_APPIUM_SESSION_FILE"},
	},
	&cli.StringFlag{
		Name:    "caps",
		Usage:   "Path to Appium capabilities JSON file",
		EnvVars: []string{"APPIUM_CAPS"},
	},
	&cli.BoolFlag{
		Name:    "verbose",
		Usage:   "Enable verbose logging",
		EnvVars: []string{"MAESTRO_VERBOSE"},
	},
	&cli.StringFlag{
		Name:    "app-file",
		Usage:   "App binary (.apk, .app, .ipa) to install before testing. May be a local path or an http(s) URL; a URL is downloaded and cached under ~/.maestro-runner/app-cache, and a .zip is unpacked to the .app/.ipa inside.",
		EnvVars: []string{"MAESTRO_APP_FILE"},
	},
	&cli.StringFlag{
		Name:    "app-file-sha256",
		Usage:   "Expected SHA-256 (hex) of a downloaded --app-file; the download is rejected if it does not match. Also makes the cache content-addressed, so a changed artifact is refetched.",
		EnvVars: []string{"MAESTRO_APP_FILE_SHA256"},
	},
	&cli.BoolFlag{
		Name:  "no-ansi",
		Usage: "Disable ANSI colors",
	},
	&cli.BoolFlag{
		Name:    "no-app-install",
		Usage:   "Skip app installation even if --app-file is provided",
		EnvVars: []string{"MAESTRO_NO_APP_INSTALL"},
	},
	&cli.BoolFlag{
		Name:    "no-driver-install",
		Usage:   "Skip driver installation (UIAutomator2, WDA, DeviceLab)",
		EnvVars: []string{"MAESTRO_NO_DRIVER_INSTALL"},
	},
	&cli.StringFlag{
		Name:    "team-id",
		Aliases: []string{"apple-team-id"},
		Usage:   "Apple Development Team ID for WDA code signing (iOS)",
		EnvVars: []string{"MAESTRO_TEAM_ID", "DEVELOPMENT_TEAM"},
	},
	&cli.StringFlag{
		Name:    "wda-bundle-id",
		Usage:   "Custom WDA bundle identifier for code signing (iOS)",
		EnvVars: []string{"MAESTRO_WDA_BUNDLE_ID"},
	},
	&cli.StringFlag{
		Name:    "wda-url",
		Usage:   "URL of a WebDriverAgent that is already running for the --device, such as http://127.0.0.1:8100: drive it instead of building and starting one, and leave it running (iOS, --driver wda)",
		EnvVars: []string{"MAESTRO_WDA_URL"},
	},
	&cli.GenericFlag{
		Name:  "launch-env",
		Usage: "Environment variable as NAME=value for every launch the runner makes (launchApp and the start of a session, not openLink); repeatable. A launchApp's own environment wins for the same name (iOS, --driver wda)",
		Value: &envValues{},
	},
	&cli.GenericFlag{
		Name:  "wda-setting",
		Usage: "WebDriverAgent setting as name=value for every session, such as defaultActiveApplication=com.example.other; repeatable. It takes precedence over the value the driver sends (iOS, --driver wda)",
		Value: &envValues{},
	},
	&cli.BoolFlag{
		Name:    "reuse-wda",
		Usage:   "Leave WebDriverAgent running when the run ends, and drive the one an earlier run left on the same device when it is the same build and ready, with a new session, instead of starting one (iOS, --driver wda)",
		EnvVars: []string{"MAESTRO_REUSE_WDA"},
	},
	&cli.StringFlag{
		Name:    "start-emulator",
		Usage:   "Start Android emulator with AVD name (e.g., Pixel_7_API_33)",
		EnvVars: []string{"MAESTRO_START_EMULATOR"},
	},
	&cli.StringFlag{
		Name:    "start-simulator",
		Usage:   "Start iOS simulator by name or UDID (e.g., 'iPhone 15 Pro')",
		EnvVars: []string{"MAESTRO_START_SIMULATOR"},
	},
	&cli.BoolFlag{
		Name:    "auto-start-emulator",
		Usage:   "Auto-start an emulator/simulator if no devices found",
		EnvVars: []string{"MAESTRO_AUTO_START_EMULATOR"},
	},
	&cli.BoolFlag{
		Name:    "shutdown-after",
		Value:   true,
		Usage:   "Shutdown emulators/simulators started by maestro-runner after tests",
		EnvVars: []string{"MAESTRO_SHUTDOWN_AFTER"},
	},
	&cli.IntFlag{
		Name:  "boot-timeout",
		Value: 180,
		Usage: "Device boot timeout in seconds",
	},
	&cli.IntFlag{
		Name:    "driver-start-timeout",
		Value:   0,
		Usage:   "Override driver start timeout in seconds (0 = use driver default — 30s for UIAutomator2 / DeviceLab Android, 90s for WDA iOS). Bump to 120+ for slow cloud farms (AWS Device Farm, low-end shared devices) where APK install + dex2oat takes >30s.",
		EnvVars: []string{"MAESTRO_DRIVER_START_TIMEOUT"},
	},
	&cli.IntFlag{
		Name:    "new-command-timeout",
		Value:   0,
		Usage:   "Set appium:newCommandTimeout (seconds) for the Appium session when it is not already set in --caps. 0 = leave unset (honor the caps-file value, else the Appium server default). Raise this for cloud farms where --parallel pre-creates sessions that sit idle during setup and would otherwise be reaped.",
		EnvVars: []string{"MAESTRO_NEW_COMMAND_TIMEOUT"},
	},

	// Maestro's driver connection options; maestro-runner manages its own
	// driver, so they are accepted and ignored.
	&cli.StringFlag{Name: "host", Hidden: true},
	&cli.StringFlag{Name: "port", Hidden: true},
	&cli.StringFlag{Name: "driver-host-port", Hidden: true},
}

// Execute runs the CLI.
func Execute() {
	// Merge global flags and test command flags for root-level execution
	allFlags := append(GlobalFlags, testCommand.Flags...)

	cli.VersionPrinter = func(c *cli.Context) {
		fmt.Printf("maestro-runner %s\n", c.App.Version)
		fmt.Printf("  Commit:  %s\n", Commit)
		fmt.Printf("  Built:   %s\n", BuildDate)
		fmt.Printf("  Go:      %s\n", runtime.Version())
		fmt.Printf("  OS/Arch: %s/%s\n", runtime.GOOS, runtime.GOARCH)
	}

	app := &cli.App{
		Name:      "maestro-runner",
		Usage:     "Maestro test runner for mobile and web apps",
		Version:   Version,
		ArgsUsage: "<flow-file-or-folder>...",
		Description: `Maestro Runner executes Maestro flow files for automated testing
of iOS, Android, and web applications.

Examples:
  # Run with default UIAutomator2 driver
  maestro-runner test flow.yaml
  maestro-runner test flows/ -e USER=test

  # Run with Appium driver
  maestro-runner --driver appium test flow.yaml
  maestro-runner --driver appium --caps caps.json test flow.yaml

  # Run on cloud providers
  maestro-runner --driver appium --appium-url "https://your-cloud-hub/wd/hub" --caps caps.json test flow.yaml

  # Run in parallel on multiple devices
  maestro-runner --platform android test --parallel 2 flows/`,
		Flags:  allFlags,
		Action: testCommand.Action,
		// Keep test command for backward compatibility
		Commands: []*cli.Command{
			testCommand,
			wdaCommand,
			hierarchyCommand,
			lintCommand,
			devicesCommand,
			doctorCommand,
			screenshotCommand,
			skillsCommand,
		},
	}

	if err := app.Run(normalizeArgs(os.Args, GlobalFlags, testCommand.Flags, app.Commands)); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		os.Exit(1)
	}
}
