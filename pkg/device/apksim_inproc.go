package device

// On apksim an instance runs one process: the app, or an instrumentation,
// never both, so the usual DeviceLab agent (its own process, next to the app)
// cannot run there. The agent is started as an instrumentation that targets
// the app instead, which loads it into the app's process. Ending the app
// ends the agent, and apksim serves the agent's port on this machine.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/apksim"
	"github.com/devicelab-dev/maestro-runner/pkg/logger"
)

// ApksimAgentAPK is the bundled agent built for apksim (see pkg/apksim).
const ApksimAgentAPK = "devicelab-android-driver-apksim.apk"

const apksimAgentComponent = DeviceLabDriverServer + "/" + DeviceLabDriverServer + ".DeviceLabDriverRunner"

// apksimAgent is the in-app agent of one apksim instance.
type apksimAgent struct {
	instance string

	mu   sync.Mutex
	cmd  *exec.Cmd
	out  *lockedBuffer
	done chan struct{} // closed when `am instrument` returns
}

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// UseApksimAgent makes the DeviceLab driver calls of this device start and
// stop the in-app agent of the named apksim instance.
func (d *AndroidDevice) UseApksimAgent(instance string) {
	d.apksimAgent = &apksimAgent{instance: instance}
}

// ApksimInProcess reports whether the DeviceLab agent of this device runs
// inside the app's process on apksim.
func (d *AndroidDevice) ApksimInProcess() bool { return d.apksimAgent != nil }

func apksimAgentMarker(instance string) string {
	return filepath.Join(apksim.RunDir(), instance, "maestro-runner-agent")
}

// InstallApksimAgent installs the bundled apksim agent, pointed at appID. The
// instance keeps a note of what it holds, so an unchanged agent for the same
// app is not installed again.
func (d *AndroidDevice) InstallApksimAgent(apksDir, appID string) error {
	a := d.apksimAgent
	if a == nil {
		return fmt.Errorf("apksim agent: the device is not set up for it")
	}
	if appID == "" {
		return fmt.Errorf("apksim: the DeviceLab driver runs inside the app, so it needs the app id before it starts\n" +
			"Hint: set appId in the flow, or pass --driver uiautomator2 to drive apksim from outside the app")
	}
	if !d.IsInstalled(appID) {
		return fmt.Errorf("apksim: %s is not installed on %s\n"+
			"Hint: pass --app-file app.apk, or install it with adb first", appID, d.serial)
	}
	src, err := findAPK(apksDir, ApksimAgentAPK)
	if err != nil {
		return fmt.Errorf("apksim agent: %w", err)
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return fmt.Errorf("apksim agent: %w", err)
	}
	sum := sha256.Sum256(data)
	want := hex.EncodeToString(sum[:8]) + " " + appID
	marker := apksimAgentMarker(a.instance)
	if have, err := os.ReadFile(marker); err == nil && strings.TrimSpace(string(have)) == want && d.IsInstalled(DeviceLabDriverServer) {
		return nil
	}

	tmp, err := os.CreateTemp("", "maestro-runner-apksim-agent-*.apk")
	if err != nil {
		return fmt.Errorf("apksim agent: %w", err)
	}
	tmp.Close()
	defer os.Remove(tmp.Name())
	if err := apksim.RetargetAgent(src, tmp.Name(), appID); err != nil {
		return err
	}
	a.stop()
	// Every retargeted copy has its own signing key, and an update with
	// another key is refused: remove the old copy first.
	_ = d.Uninstall(DeviceLabDriverServer)
	if err := d.Install(tmp.Name()); err != nil {
		return fmt.Errorf("install the apksim agent: %w", err)
	}
	if err := os.WriteFile(marker, []byte(want+"\n"), 0o644); err != nil {
		logger.Warn("apksim agent: could not write %s: %v", marker, err)
	}
	return nil
}

func freeLocalPort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

func (d *AndroidDevice) startApksimAgent(cfg DeviceLabDriverConfig) error {
	a := d.apksimAgent
	a.stop()
	token, err := newDriverToken()
	if err != nil {
		return err
	}
	port, err := freeLocalPort()
	if err != nil {
		return fmt.Errorf("apksim agent: no free port: %w", err)
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}

	out := &lockedBuffer{}
	cmd := exec.Command(d.adbPath, "-s", d.serial, "shell", "am", "instrument", "-w",
		"-e", "token", token, "-e", "port", fmt.Sprint(port), apksimAgentComponent)
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start the apksim agent: %w", err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	a.mu.Lock()
	a.cmd, a.out, a.done = cmd, out, done
	a.mu.Unlock()

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if checkDeviceLabHealthViaTCP(port, token) {
			d.driverToken, d.driverSocketPath, d.driverLocalPort = token, "", port
			return nil
		}
		select {
		case <-done:
			a.stop()
			return fmt.Errorf("the apksim agent stopped before it answered: %s", lastLines(out.String(), 6))
		case <-time.After(10 * time.Millisecond):
		}
	}
	a.stop()
	return fmt.Errorf("the apksim agent did not answer on port %d within %v: %s", port, timeout, lastLines(out.String(), 6))
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	if len(lines) == 1 && lines[0] == "" {
		return "(no output)"
	}
	return strings.Join(lines, " | ")
}

// stop ends the instance's engine (the app and the agent in it) and waits
// for `am instrument` to return.
func (a *apksimAgent) stop() {
	killApksimEngine(a.instance)
	a.mu.Lock()
	cmd, done := a.cmd, a.done
	a.cmd, a.done = nil, nil
	a.mu.Unlock()
	if cmd == nil {
		return
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-done
	}
}

// killApksimEngine ends the engine process of an instance. apksim's own stop
// goes through the control socket, which does not exist while an
// instrumentation runs.
func killApksimEngine(instance string) {
	if instance == "" {
		return
	}
	pattern := "apksim_engine --config .*/run/" + regexp.QuoteMeta(instance) + "/"
	if exec.Command("pgrep", "-f", pattern).Run() != nil {
		return // nothing running
	}
	_ = exec.Command("pkill", "-9", "-f", pattern).Run()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && exec.Command("pgrep", "-f", pattern).Run() == nil {
		time.Sleep(5 * time.Millisecond)
	}
}

func (d *AndroidDevice) stopApksimAgent() error {
	d.apksimAgent.stop()
	d.driverToken, d.driverLocalPort = "", 0
	return nil
}

// ApksimRestartApp ends the app's process, and the agent in it, optionally
// clearing the app's data. The agent starts again with the next
// StartDeviceLabDriver, which the client's reviver calls.
func (d *AndroidDevice) ApksimRestartApp(appID string, clear bool) error {
	if d.apksimAgent == nil {
		return fmt.Errorf("apksim agent: the device is not set up for it")
	}
	d.apksimAgent.stop()
	if clear {
		if out, err := d.Shell("pm clear " + appID); err != nil {
			return fmt.Errorf("pm clear %s: %w %s", appID, err, strings.TrimSpace(out))
		}
	}
	return nil
}
