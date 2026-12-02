package devicelab_ios_legacy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"howett.net/plist"

	"github.com/devicelab-dev/maestro-runner/pkg/simulator"
)

// SetupOptions configures runner launch.
type SetupOptions struct {
	// ArtifactsDir contains the built runner. Expected layout:
	//   <ArtifactsDir>/Build/Products/*.xctestrun
	//   <ArtifactsDir>/Build/Products/Debug-iphonesimulator/DevicelabIOSRunner.app
	//   <ArtifactsDir>/Build/Products/Debug-iphonesimulator/DevicelabIOSRunnerUITests-Runner.app
	// In dev: $HOME/.devicelab-ios-runner/derived. In shipped builds the
	// CLI will point at drivers/ios/devicelab-ios-runner under the release
	// bundle.
	ArtifactsDir string

	// SimulatorUDID is the booted iOS simulator's UDID. Required.
	SimulatorUDID string

	// HostBundleID identifies the placeholder app the runner is hosted by.
	// Default "dev.devicelab.runner". Used to verify install.
	HostBundleID string

	// Port the runner should listen on. If 0, we pick an ephemeral port.
	Port int

	// Stdout / Stderr for xcodebuild output. Default os.Stderr.
	Stdout io.Writer
	Stderr io.Writer

	// ReadyTimeout caps how long to wait for the runner to start listening.
	// Default 60s — XCUITest cold-starts the AccessibilityFramework which
	// can take 10-20s on slow machines.
	ReadyTimeout time.Duration

	// RelaunchTimeout bounds one mid-session relaunch of a dead runner
	// (stop + start + ready). It applies even when the failing call's
	// context has no deadline, because the relaunch holds the supervisor
	// and client revive locks: every other call queues behind it.
	// Default DefaultRelaunchTimeout.
	RelaunchTimeout time.Duration

	// NoSimulatorReset disables the simctl shutdown+boot Setup performs
	// between failed startup attempts. That reset unwedges CoreSimulator on
	// CI, but it reboots the simulator out from under anyone watching or
	// driving it — an embedder that shares the simulator with a user sets
	// this. Retries still happen; only the reset is skipped.
	NoSimulatorReset bool
}

// DefaultRelaunchTimeout is the RelaunchTimeout used when none is set. A warm
// relaunch (sim already booted, runner already installed) is ~10-20s; 90s
// allows a slow machine without letting one wedged xcodebuild hold every
// caller hostage for the 600s ReadyTimeout.
const DefaultRelaunchTimeout = 90 * time.Second

// RunnerHandle owns the running xcodebuild subprocess and the chosen port.
type RunnerHandle struct {
	cmd  *exec.Cmd
	port int
	host string
	// waitDone closes once the subprocess exits; waitErr holds cmd.Wait's
	// result (written before the close). The watch goroutine in startOnce
	// is the single Wait owner — Stop must select on waitDone instead of
	// calling cmd.Wait a second time.
	waitDone chan struct{}
	waitErr  error
	// stopping records that Stop was called, so the mid-session death
	// watcher can tell a requested shutdown from the runner dying on
	// its own (the distinction the flake post-mortems need).
	stopping atomic.Bool
	// sup, when set, owns restart-on-crash: the handle callers hold is the
	// ORIGINAL process, but after a relaunch the live process is a
	// different one the supervisor tracks. Stop() delegates through it so
	// shutdown always targets the process that is actually running.
	sup *Supervisor
}

// Port returns the resolved listen port.
func (h *RunnerHandle) Port() int { return h.port }

// Host returns the host the runner is reachable on (always 127.0.0.1 for
// sim; would be tunneled for real device).
func (h *RunnerHandle) Host() string { return h.host }

// Stop terminates the runner subprocess. Caller typically also issues a
// `shutdown` command first to let the runner exit cleanly; this is the
// fallback.
func (h *RunnerHandle) Stop() error {
	// When a supervisor owns this runner, the live process may be a
	// relaunched one, not h.cmd. Route through the supervisor so we stop
	// what is actually running (and mark it stopping so revive gives up).
	if h != nil && h.sup != nil {
		return h.sup.stop()
	}
	return h.stopProcess()
}

// beginStop tells the supervisor (if any) that shutdown has begun, so a
// failing call from here on gives up instead of relaunching the runner.
func (h *RunnerHandle) beginStop() {
	if h != nil && h.sup != nil {
		h.sup.stopping.Store(true)
	}
}

// stopProcess terminates this handle's own xcodebuild subprocess (SIGTERM,
// then force-kill after stopGrace). The supervisor calls it directly to avoid
// the Stop -> sup.stop -> Stop delegation loop. It returns an error only when
// the process could not be killed — it may still be running and holding the
// simulator's runner — so callers can report it instead of assuming it died.
func (h *RunnerHandle) stopProcess() error {
	if h == nil || h.cmd == nil || h.cmd.Process == nil {
		return nil
	}
	h.stopping.Store(true)
	done := h.exitChan()
	// A failed SIGTERM (other than "already exited") skips the grace wait:
	// nothing will make the process exit on its own, go straight to kill.
	if err := signalProcess(h.cmd.Process, syscall.SIGTERM); err == nil || errors.Is(err, os.ErrProcessDone) {
		select {
		case <-done:
			return nil
		case <-time.After(stopGrace):
		}
	}
	if err := killProcess(h.cmd.Process); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return fmt.Errorf("kill devicelab runner (pid %d): %w", h.cmd.Process.Pid, err)
	}
	<-done
	return nil
}

// exitChan returns a channel closed when the subprocess exits. The watch
// goroutine in startOnce owns cmd.Wait; a handle built without it owns the
// Wait here.
func (h *RunnerHandle) exitChan() <-chan struct{} {
	if h.waitDone != nil {
		return h.waitDone
	}
	ch := make(chan struct{})
	go func() { _ = h.cmd.Wait(); close(ch) }()
	return ch
}

// stopGrace is how long stopProcess waits after SIGTERM before killing.
var stopGrace = 5 * time.Second

// signalProcess and killProcess are the os.Process calls stopProcess makes;
// variables so tests can simulate a process that cannot be signalled.
var (
	signalProcess = func(p *os.Process, sig os.Signal) error { return p.Signal(sig) }
	killProcess   = func(p *os.Process) error { return p.Kill() }
)

// maxStartupAttempts caps the retry loop in Setup. On CI macos-latest
// xcodebuild test-without-building intermittently hangs after launch —
// emits a few "[MT] IDERunDestination" lines then never opens the
// runner's HTTP listener. Killing it and retrying clears the hang ~80%
// of the time, so 4 attempts (1 initial + 3 retries) reduces the
// effective startup-fail rate from the ~20% per-attempt baseline to
// (0.2)^4 ≈ 0.16% in theory. Each failed attempt waits the stall
// detection window (60s) before giving up, so 4 attempts caps the
// total startup cost at roughly 4 minutes worst case.
const maxStartupAttempts = 4

// stallDetectWindow is how long awaitReady waits with no new log output
// before declaring xcodebuild stalled. 60s is well past the normal
// startup chatter — a healthy run emits new log lines every few seconds
// (test discovery, XCTest framework init, our XCTest output) — but well
// under the 5-minute ReadyTimeout so we fail fast on real hangs.
const stallDetectWindow = 60 * time.Second

// Setup launches the runner on the simulator. Returns a Client wired to
// the chosen port and a Handle for shutdown. On error, any partial state
// is rolled back. Wraps a per-attempt startOnce in a retry loop that
// detects xcodebuild stalls (no log output for stallDetectWindow) and
// kills + retries up to maxStartupAttempts times.
func Setup(ctx context.Context, opts SetupOptions) (*Client, *RunnerHandle, error) {
	if opts.ArtifactsDir == "" {
		return nil, nil, errors.New("ArtifactsDir is required")
	}
	if opts.SimulatorUDID == "" {
		return nil, nil, errors.New("SimulatorUDID is required")
	}
	if opts.HostBundleID == "" {
		opts.HostBundleID = "dev.devicelab.runner"
	}

	// Route xcodebuild output to a per-build log file so the runner's
	// `t = X.Xs Find the Window…` chatter doesn't drown the user's
	// console, AND so the retry loop can monitor the log file for
	// stall detection. Callers can override via opts.Stdout/Stderr
	// if they want it inline (e.g. for debugging) — in that case we
	// skip stall detection (caller's writers aren't easily monitorable).
	var logPath string
	if opts.Stdout == nil || opts.Stderr == nil {
		logsDir := filepath.Join(opts.ArtifactsDir, "logs")
		_ = os.MkdirAll(logsDir, 0o755)
		logPath = filepath.Join(logsDir, "runner.log")
		// Keep previous sessions' logs: they are the only post-mortem
		// evidence when a runner dies mid-session, and os.Create would
		// destroy them before anyone can read why the last exit happened.
		// Three generations, because a death is often followed by a burst
		// of short failed restarts — one slot would rotate the log that
		// explains the death away in favor of a near-empty one.
		_ = os.Rename(filepath.Join(logsDir, "runner.prev.log"), filepath.Join(logsDir, "runner.prev2.log"))
		_ = os.Rename(logPath, filepath.Join(logsDir, "runner.prev.log"))
		logFile, err := os.Create(logPath)
		if err != nil {
			// Fall back to stderr — better some output than blocking startup.
			if opts.Stdout == nil {
				opts.Stdout = os.Stderr
			}
			if opts.Stderr == nil {
				opts.Stderr = os.Stderr
			}
			logPath = ""
		} else {
			if opts.Stdout == nil {
				opts.Stdout = logFile
			}
			if opts.Stderr == nil {
				opts.Stderr = logFile
			}
		}
	}
	if opts.ReadyTimeout == 0 {
		opts.ReadyTimeout = 600 * time.Second
	}

	xctestrun, err := findXctestrun(opts.ArtifactsDir)
	if err != nil {
		return nil, nil, err
	}

	hostAppPath := filepath.Join(opts.ArtifactsDir, "Build/Products/Debug-iphonesimulator/DevicelabIOSRunner.app")
	// With the same build already on the simulator, reinstalling costs a
	// second or two on every start for nothing.
	if !hostAppInstalled(opts.SimulatorUDID, opts.HostBundleID, hostAppPath) {
		if err := simctlInstall(ctx, opts.SimulatorUDID, hostAppPath); err != nil {
			return nil, nil, fmt.Errorf("install host app: %w", err)
		}
	}

	var lastErr error
	for attempt := 1; attempt <= maxStartupAttempts; attempt++ {
		if attempt > 1 {
			announceRetry(ctx, opts, attempt, lastErr)
		}

		client, handle, err := startOnce(ctx, opts, xctestrun, logPath)
		if err == nil {
			if attempt > 1 {
				fmt.Fprintf(os.Stderr, "  ✓ Runner started on attempt %d/%d\n", attempt, maxStartupAttempts)
			}
			// Wire restart-on-crash: if the runner dies mid-session, the
			// next command relaunches it instead of the whole rest of the
			// suite failing with "connection refused".
			newSupervisor(opts, xctestrun, logPath, client, handle)
			return client, handle, nil
		}
		// Deterministic configuration failures won't be fixed by retrying —
		// report the real error immediately (#118).
		var perm *permanentStartupError
		if errors.As(err, &perm) {
			return nil, nil, fmt.Errorf("runner failed to start: %w", err)
		}
		lastErr = err
	}
	return nil, nil, fmt.Errorf(
		"runner not ready after %d attempts: %w",
		maxStartupAttempts, lastErr,
	)
}

// resetSim is resetSimulator; a variable so tests can observe resets
// without touching a real simulator.
var resetSim = resetSimulator

// announceRetry reports the failed attempt (console + runner log) and, unless
// opts.NoSimulatorReset, resets the simulator before the next attempt.
func announceRetry(ctx context.Context, opts SetupOptions, attempt int, lastErr error) {
	banner := fmt.Sprintf(
		"  ⚠ devicelab runner startup failed on attempt %d/%d: %v",
		attempt-1, maxStartupAttempts, lastErr,
	)
	fmt.Fprintln(os.Stderr, banner)
	fmt.Fprintf(os.Stderr, "  ↻ Retrying (attempt %d/%d)...\n", attempt, maxStartupAttempts)
	// Mirror into the runner log so the artifact captures the full retry
	// history (skipped when output already goes to stderr).
	if opts.Stdout != os.Stderr {
		fmt.Fprintln(opts.Stdout, banner)
		fmt.Fprintf(opts.Stdout, "=== attempt %d/%d ===\n", attempt, maxStartupAttempts)
	}
	if opts.NoSimulatorReset {
		return
	}
	// Killing xcodebuild alone doesn't unwedge a stuck CoreSimulator
	// daemon — if the sim itself is in a bad state, every retry hits the
	// same wall. A shutdown+boot cycle on the same UDID clears
	// CoreSimulator process state without losing installed apps.
	// Best-effort: the next attempt reveals whether the sim is usable.
	if rerr := resetSim(ctx, opts.SimulatorUDID, opts.Stdout); rerr != nil {
		fmt.Fprintf(os.Stderr, "  ⚠ simctl reset failed: %v (continuing anyway)\n", rerr)
	}
}

// startOnce performs one attempt at launching xcodebuild + waiting for
// the runner's HTTP listener. On stall (no log output for
// stallDetectWindow) it kills xcodebuild and returns an error tagged
// for retry. On other errors it also kills + returns. Caller (Setup)
// owns the retry decision.
func startOnce(ctx context.Context, opts SetupOptions, xctestrun, logPath string) (*Client, *RunnerHandle, error) {
	// Fresh port per attempt — the previous attempt's killed XCTest may
	// still hold the old port in TIME_WAIT on the simulator side.
	port, err := pickEphemeralPort()
	if err != nil {
		return nil, nil, fmt.Errorf("pick port: %w", err)
	}
	simXctestrun, err := xctestrunForSimulator(xctestrun, opts.SimulatorUDID)
	if err != nil {
		return nil, nil, fmt.Errorf("prepare xctestrun: %w", err)
	}
	if err := injectPortIntoXctestrun(simXctestrun, port); err != nil {
		return nil, nil, fmt.Errorf("inject port: %w", err)
	}
	if err := setCaptureSettings(simXctestrun); err != nil {
		return nil, nil, fmt.Errorf("prepare xctestrun: %w", err)
	}

	// Pin arch in the destination string. On Xcode 26 + iOS 26 simulators,
	// xcodebuild's destination resolver returns BOTH arm64 and x86_64
	// entries for the same UDID and warns "Using the first of multiple
	// matching destinations". When the resolver picks ambiguously it can
	// hang for minutes — observed as ~40% startup-fail rate on CI before
	// this pin (same root cause as the WDA fix in 822a511). Xcode before 26
	// rejects arch= here, so the pin is gated on the version.
	destination := simulatorDestination(opts.SimulatorUDID, runtime.GOARCH, xcodeMajorVersion())
	cmd := exec.Command("xcodebuild", testWithoutBuildingArgs(simXctestrun, destination, xcodeMajorVersion())...)
	cmd.Stdout = opts.Stdout
	cmd.Stderr = opts.Stderr
	setProcessGroup(cmd)

	if err := cmd.Start(); err != nil {
		return nil, nil, fmt.Errorf("start xcodebuild: %w", err)
	}

	// Watch for xcodebuild exiting before the runner is ready. A fast
	// failure (bad -destination, missing runtime, …) previously looked
	// identical to a hang: the log stopped growing and the stall detector
	// misreported it 60s later, burning blind retries (#118). This
	// goroutine is the single cmd.Wait owner — Stop selects on waitDone.
	handle := &RunnerHandle{cmd: cmd, port: port, host: "127.0.0.1", waitDone: make(chan struct{})}
	go func() {
		handle.waitErr = cmd.Wait()
		close(handle.waitDone)
	}()

	client := NewClient(handle.host, port)

	if err := awaitReady(ctx, client, opts.ReadyTimeout, logPath, handle); err != nil {
		_ = handle.Stop()
		return nil, nil, err
	}

	// Pre-warm XCTest's accessibility framework + screenshot path so the
	// first test step doesn't pay the cold-start cost (typically ~1-2s
	// for the first descendants() walk and the first XCUIScreen capture).
	// Best-effort: ignore errors, the actual test will surface real ones.
	warmCtx, warmCancel := context.WithTimeout(ctx, 5*time.Second)
	_, _ = client.Call(warmCtx, Command{Command: CmdScreenshot})
	_, _ = client.Call(warmCtx, Command{Command: CmdSnapshot})
	warmCancel()

	announceMidSessionDeath(handle, opts.SimulatorUDID, logPath)
	return client, handle, nil
}

// announceMidSessionDeath logs when xcodebuild exits after the runner was
// declared ready without Stop being requested. Such deaths otherwise
// surface only as "connection refused" on some later command, with no
// pointer to the evidence (the runner log's final lines say why it died).
func announceMidSessionDeath(handle *RunnerHandle, udid, logPath string) {
	go func() {
		<-handle.waitDone
		if handle.stopping.Load() {
			return
		}
		fmt.Fprintf(os.Stderr,
			"  ⚠ devicelab runner exited mid-session (udid=%s, err=%v) — post-mortem in %s\n",
			udid, handle.waitErr, logPath)
	}()
}

// findXctestrun locates the .xctestrun file under <artifactsDir>/Build/Products/.
// Filename varies with arch + iOS version, so we glob.
func findXctestrun(artifactsDir string) (string, error) {
	pattern := filepath.Join(artifactsDir, "Build/Products/*.xctestrun")
	matches, err := filepath.Glob(pattern)
	if err != nil {
		return "", err
	}
	for _, m := range matches {
		if !strings.HasPrefix(filepath.Base(m), simXctestrunPrefix) {
			return m, nil
		}
	}
	return "", fmt.Errorf("no .xctestrun found under %s", pattern)
}

// simXctestrunPrefix names the per-simulator copies of the built xctestrun.
const simXctestrunPrefix = "dlrun-"

// xctestrunForSimulator copies the built xctestrun for one simulator, next
// to the original because its paths are relative to its own directory.
// Parallel runs share one build; editing the shared file for each run's port
// let one run launch its runner on another's port.
func xctestrunForSimulator(xctestrun, udid string) (string, error) {
	data, err := os.ReadFile(xctestrun)
	if err != nil {
		return "", err
	}
	path := filepath.Join(filepath.Dir(xctestrun), simXctestrunPrefix+udid+"-"+filepath.Base(xctestrun))
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// testWithoutBuildingArgs are xcodebuild's arguments to start the runner.
// Diagnostics collection is off from Xcode 15, where the flag exists: on
// every exit xcodebuild otherwise gathers logs and crash reports for tens of
// seconds, which delays each runner restart.
func testWithoutBuildingArgs(xctestrun, destination string, xcodeMajor int) []string {
	args := []string{"test-without-building", "-xctestrun", xctestrun, "-destination", destination}
	if xcodeMajor >= 15 {
		args = append(args, "-collect-test-diagnostics", "never")
	}
	return args
}

// simulatorDestination is the -destination for the runner's simulator. The
// arch pin is for Xcode 26's resolver, which lists a simulator under both
// arm64 and x86_64; Xcode before 26 fails on arch= in a simulator destination
// and has no such ambiguity, so it gets the id alone. An unread version (0)
// keeps the pin.
func simulatorDestination(udid, goarch string, xcodeMajor int) string {
	if xcodeMajor > 0 && xcodeMajor < 26 {
		return fmt.Sprintf("platform=iOS Simulator,id=%s", udid)
	}
	return fmt.Sprintf("platform=iOS Simulator,arch=%s,id=%s", simulator.XcodebuildArch(goarch), udid)
}

var (
	xcodeMajorOnce sync.Once
	xcodeMajor     int
)

// xcodeMajorVersion is the selected Xcode's major version, 0 if unknown.
func xcodeMajorVersion() int {
	xcodeMajorOnce.Do(func() {
		out, err := exec.Command("xcodebuild", "-version").Output()
		if err == nil {
			xcodeMajor = parseXcodeMajor(string(out))
		}
	})
	return xcodeMajor
}

var xcodeVersionPattern = regexp.MustCompile(`Xcode (\d+)`)

func parseXcodeMajor(versionOutput string) int {
	m := xcodeVersionPattern.FindStringSubmatch(versionOutput)
	if len(m) != 2 {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// injectPortIntoXctestrun edits the xctestrun's nested
// :TestConfigurations:0:TestTargets:0:EnvironmentVariables:DEVICELAB_IOS_RUNNER_PORT
// path so the runner picks up our chosen port at launch.
func injectPortIntoXctestrun(path string, port int) error {
	const key = ":TestConfigurations:0:TestTargets:0:EnvironmentVariables:DEVICELAB_IOS_RUNNER_PORT"
	// Try Add first; if already present, fall through to Set.
	add := exec.Command("/usr/libexec/PlistBuddy",
		"-c", fmt.Sprintf("Add %s string %d", key, port),
		path,
	)
	if err := add.Run(); err == nil {
		return nil
	}
	set := exec.Command("/usr/libexec/PlistBuddy",
		"-c", fmt.Sprintf("Set %s %d", key, port),
		path,
	)
	if out, err := set.CombinedOutput(); err != nil {
		return fmt.Errorf("PlistBuddy set: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// captureSettings are written into the xctestrun the runner starts from. The
// runner is one UI test that never ends on its own, so with Xcode's defaults
// (a screen recording of the test, attachments kept until the test succeeds)
// the recording is never cleaned up and piles up as the test's data.
// Screenshots instead of a recording, and no kept attachments, stop that.
var captureSettings = map[string]string{
	"PreferredScreenCaptureFormat": "screenshots",
	"SystemAttachmentLifetime":     "keepNever",
	"UserAttachmentLifetime":       "keepNever",
}

// setCaptureSettings sets captureSettings in every test target of the
// xctestrun at path.
func setCaptureSettings(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc map[string]interface{}
	format, err := plist.Unmarshal(raw, &doc)
	if err != nil {
		return fmt.Errorf("bad xctestrun: %w", err)
	}
	targets := 0
	configs, _ := doc["TestConfigurations"].([]interface{})
	for _, c := range configs {
		config, _ := c.(map[string]interface{})
		list, _ := config["TestTargets"].([]interface{})
		for _, t := range list {
			target, ok := t.(map[string]interface{})
			if !ok {
				continue
			}
			targets++
			for key, value := range captureSettings {
				target[key] = value
			}
		}
	}
	if targets == 0 {
		return fmt.Errorf("xctestrun has no test target")
	}
	out, err := plist.MarshalIndent(doc, format, "\t")
	if err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o644)
}

// resetSimulator shuts down then boots the given simulator. Used between
// retry attempts when xcodebuild stalls — a sim-daemon stuck in a bad
// state survives a plain xcodebuild kill, but a shutdown+boot cycle
// resets it without losing installed apps (those live in the data
// container, not the sim runtime state).
//
// Best-effort: returns an error if either step fails but doesn't fight
// the caller — the next startup attempt will reveal whether the sim is
// usable again.
func resetSimulator(ctx context.Context, udid string, logOut io.Writer) error {
	if logOut != nil {
		fmt.Fprintf(logOut, "  ⟳ Resetting simulator %s...\n", udid)
	}
	shutdownCmd := exec.CommandContext(ctx, "xcrun", "simctl", "shutdown", udid)
	if out, err := shutdownCmd.CombinedOutput(); err != nil {
		msg := strings.ToLower(strings.TrimSpace(string(out)))
		// "current state shutdown" / "unable to lookup in current state:
		// shutdown" is fine — already off, nothing to do.
		if !strings.Contains(msg, "shutdown") && !strings.Contains(msg, "current state:") {
			return fmt.Errorf("simctl shutdown: %w (%s)", err, msg)
		}
	}
	bootCmd := exec.CommandContext(ctx, "xcrun", "simctl", "boot", udid)
	if out, err := bootCmd.CombinedOutput(); err != nil {
		msg := strings.ToLower(strings.TrimSpace(string(out)))
		// "Booted" / "current state: booted" is fine — already on.
		if !strings.Contains(msg, "booted") && !strings.Contains(msg, "current state:") {
			return fmt.Errorf("simctl boot: %w (%s)", err, msg)
		}
	}
	// Wait for the sim to be fully ready. `bootstatus -b` blocks until
	// boot completes. Cap at 60s — a healthy sim boots in 5-15s.
	bootCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	_ = exec.CommandContext(bootCtx, "xcrun", "simctl", "bootstatus", udid, "-b").Run()
	return nil
}

// hostAppInstalled reports whether the simulator already has this build of
// the host app, compared by bundleStamp.
func hostAppInstalled(udid, bundleID, appPath string) bool {
	built := bundleStamp(appPath)
	if built == "" {
		return false
	}
	out, err := simctlCommand("get_app_container", udid, bundleID, "app").Output()
	if err != nil {
		return false
	}
	return bundleStamp(strings.TrimSpace(string(out))) == built
}

// simctlInstall calls `xcrun simctl install <udid> <appPath>`. Reinstalls
// if the app is already present; simctl handles that gracefully.
func simctlInstall(ctx context.Context, udid, appPath string) error {
	if _, err := os.Stat(appPath); err != nil {
		return fmt.Errorf("app not found: %s", appPath)
	}
	cmd := exec.CommandContext(ctx, "xcrun", "simctl", "install", udid, appPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("simctl install: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// awaitReady polls the runner with `uptime` until it answers or the
// deadline passes. Backoff is short (200ms) since the runner usually comes
// up within 10-15s of cold start. agent-device's transport doesn't expose
// a separate /health endpoint, so we use the lightest real command.
//
// In parallel it watches the runner.log file for stall detection. xcodebuild
// emits steady output during a healthy startup (test discovery, framework
// init, our XCTest output). When it hangs the log goes silent. If we see
// no log growth for stallDetectWindow, return errStalled — the caller (Setup)
// kills xcodebuild and retries. Passing logPath="" disables stall detection
// (used when callers route output to their own writers).
func awaitReady(parent context.Context, c *Client, timeout time.Duration, logPath string, handle *RunnerHandle) error {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	deadline := time.Now().Add(timeout)
	stallCheckEnabled := logPath != ""
	var lastLogSize int64 = -1
	lastLogActivity := time.Now()

	var exited <-chan struct{}
	if handle != nil {
		exited = handle.waitDone
	}

	for {
		// xcodebuild exiting before the runner answered is a fast,
		// deterministic failure — report the real error from the log
		// instead of misdiagnosing the ensuing silence as a stall (#118).
		select {
		case <-exited:
			return exitedBeforeReadyError(logPath, handle.waitErr)
		default:
		}

		probeCtx, probeCancel := context.WithTimeout(ctx, 2*time.Second)
		err := c.Ping(probeCtx)
		probeCancel()
		if err == nil {
			return nil
		}

		// Stall detection: if the log file isn't growing, xcodebuild is
		// hung (most commonly waiting on something Xcode 26 + iOS 26 sim
		// doesn't resolve). Bail early so the caller can kill + retry
		// instead of waiting the full ReadyTimeout.
		if stallCheckEnabled {
			if fi, statErr := os.Stat(logPath); statErr == nil {
				if fi.Size() != lastLogSize {
					lastLogSize = fi.Size()
					lastLogActivity = time.Now()
				} else if time.Since(lastLogActivity) > stallDetectWindow {
					return fmt.Errorf(
						"xcodebuild stalled (no log output for %v):\n%s\n\nFull log: %s",
						stallDetectWindow.Round(time.Second), tailLog(logPath, 20), logPath,
					)
				}
			}
		}

		if time.Now().After(deadline) {
			return fmt.Errorf("timeout after %s: last error: %v", timeout, err)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// permanentStartupError marks startup failures that retrying cannot fix
// (bad -destination, missing simulator runtime, …). Setup stops the retry
// loop as soon as it sees one instead of burning further attempts (#118).
type permanentStartupError struct{ err error }

func (e *permanentStartupError) Error() string { return e.err.Error() }
func (e *permanentStartupError) Unwrap() error { return e.err }

// exitedBeforeReadyError builds the error for an xcodebuild process that
// exited before the runner answered. A `xcodebuild: error:` line in the log
// is a deterministic configuration failure and is marked permanent.
func exitedBeforeReadyError(logPath string, waitErr error) error {
	status := "exited unexpectedly (status 0)"
	if waitErr != nil {
		status = fmt.Sprintf("exited: %v", waitErr)
	}
	if logPath != "" {
		content, _ := os.ReadFile(logPath)
		for _, line := range strings.Split(string(content), "\n") {
			if strings.Contains(line, "xcodebuild: error:") {
				return &permanentStartupError{fmt.Errorf(
					"%s\n\nFull log: %s", strings.TrimSpace(line), logPath,
				)}
			}
		}
		return fmt.Errorf(
			"xcodebuild %s before the runner became ready:\n%s\n\nFull log: %s",
			status, tailLog(logPath, 20), logPath,
		)
	}
	return fmt.Errorf("xcodebuild %s before the runner became ready", status)
}

// tailLog returns the last n lines of the file at path.
func tailLog(path string, n int) string {
	content, err := os.ReadFile(path)
	if err != nil {
		return fmt.Sprintf("(could not read log: %s)", err)
	}
	lines := strings.Split(string(content), "\n")
	if len(lines) <= n {
		return string(content)
	}
	return strings.Join(lines[len(lines)-n:], "\n")
}

// pickEphemeralPort asks the OS for a free port, closes the socket, and
// returns the port number. There is a small race where the OS could
// reassign the same port before xcodebuild claims it, but in practice this
// is fine because the runner is the only thing competing for ephemeral
// ports in this process and xcodebuild claims it within seconds.
func pickEphemeralPort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// GracefulShutdown sends a `shutdown` command to the runner, then waits for
// the subprocess to exit. Falls back to SIGTERM after 5s. The supervisor is
// marked stopping first: if the runner is already dead, the shutdown call's
// transport error must not relaunch it just to stop it again.
func GracefulShutdown(ctx context.Context, c *Client, h *RunnerHandle) error {
	h.beginStop()
	if c != nil {
		_, _ = c.Call(ctx, Command{Command: CmdShutdown})
	}
	return h.Stop()
}
