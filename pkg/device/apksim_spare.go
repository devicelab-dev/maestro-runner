package device

// A warm spare for the in-app agent on apksim. Clearing an app's state there
// means ending the instance's process, clearing the data and starting the
// agent again. With a spare, a second instance holds the same app with clean
// data and its agent already running: a clear switches to it at once, and
// the instance left behind is cleared and started again in the background,
// to be the spare for the next clear.

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/apksim"
	"github.com/devicelab-dev/maestro-runner/pkg/logger"
)

const apksimSpareSuffix = "-spare"

// apksimSpare holds the instance standing by, or being made ready.
type apksimSpare struct {
	adbPath string
	timeout time.Duration

	adbd     *exec.Cmd // the instance this runner started
	adbdPort int
	created  string // its instance name

	mu    sync.Mutex
	agent *apksimAgent  // nil while none stands by
	ready chan struct{} // closed when the reset in progress has finished
}

// take returns the agent standing by and leaves the spare empty, or nil when
// none is ready within a short wait.
func (s *apksimSpare) take() *apksimAgent {
	s.mu.Lock()
	ready := s.ready
	s.mu.Unlock()
	if ready != nil {
		select {
		case <-ready:
		case <-time.After(10 * time.Second):
			return nil
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.agent
	if a == nil || !a.healthy() {
		return nil
	}
	s.agent = nil
	return a
}

// reset clears the app's data on the instance a left and starts its agent
// again, in the background. It stands by when that is done.
func (s *apksimSpare) reset(a *apksimAgent, appID string) {
	ready := make(chan struct{})
	s.mu.Lock()
	s.ready = ready
	s.mu.Unlock()
	go func() {
		defer close(ready)
		if out, err := exec.Command(s.adbPath, "-s", a.serial, "shell", "pm", "clear", appID).CombinedOutput(); err != nil {
			logger.Warn("apksim spare: pm clear on %s: %v %s", a.serial, err, strings.TrimSpace(string(out)))
			return
		}
		if err := a.start(s.timeout); err != nil {
			logger.Warn("apksim spare: %s is not standing by: %v", a.instance, err)
			return
		}
		s.mu.Lock()
		s.agent = a
		s.mu.Unlock()
	}()
}

// apksimAdbdCommand returns the command line that started the adbd of the
// named instance, as `ps` lists it: the Android CLI's, so that a second
// instance can be started the same way (same profile, same options).
func apksimAdbdCommand(psOutput, instance string) []string {
	for _, line := range strings.Split(psOutput, "\n") {
		f := strings.Fields(line)
		at := -1
		for i := range f {
			if f[i] == "--" && i > 0 && f[i-1] == "apksim" && i+1 < len(f) && f[i+1] == "adbd" {
				at = i
			}
		}
		if at < 0 {
			continue
		}
		for i := at; i+1 < len(f); i++ {
			if f[i] == "--instance" && f[i+1] == instance {
				return f
			}
		}
	}
	return nil
}

// withInstance returns args with the values of --port and --instance replaced.
func withInstance(args []string, port int, instance string) []string {
	out := append([]string(nil), args...)
	hasPort := false
	for i := 0; i+1 < len(out); i++ {
		switch out[i] {
		case "--port":
			out[i+1] = fmt.Sprint(port)
			hasPort = true
		case "--instance":
			out[i+1] = instance
		}
	}
	if !hasPort {
		out = append(out, "--port", fmt.Sprint(port))
	}
	return out
}

// installedAPKs returns the host files of the APKs appID is installed from
// on this apksim instance.
func (d *AndroidDevice) installedAPKs(instance, appID string) ([]string, error) {
	out, err := d.Shell("pm path " + appID)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, line := range strings.Split(out, "\n") {
		if p := strings.TrimPrefix(strings.TrimSpace(line), "package:"); p != "" && p != strings.TrimSpace(line) {
			files = append(files, apksim.HostPath(instance, p))
		}
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("pm path %s lists no APK", appID)
	}
	return files, nil
}

// StartApksimSpare starts a second apksim instance like this device's own,
// installs the app and the agent on it and starts the agent, so that it
// stands by with clean data. StopApksimSpare ends it.
func (d *AndroidDevice) StartApksimSpare(apksDir, appID string, timeout time.Duration) error {
	a := d.apksimAgent
	if a == nil {
		return fmt.Errorf("apksim spare: the device is not set up for the in-app agent")
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ps, err := exec.Command("ps", "-axww", "-o", "command").Output()
	if err != nil {
		return fmt.Errorf("apksim spare: list processes: %w", err)
	}
	args := apksimAdbdCommand(string(ps), a.instance)
	if args == nil {
		return fmt.Errorf("apksim spare: could not find how instance %s was started (no `android apksim -- adbd --instance %s` process)", a.instance, a.instance)
	}
	apks, err := d.installedAPKs(a.instance, appID)
	if err != nil {
		return fmt.Errorf("apksim spare: %w", err)
	}
	agentAPK, _, err := apksimAgentFor(apksDir, appID)
	if err != nil {
		return err
	}
	defer os.Remove(agentAPK)

	port, err := freeLocalPort()
	if err != nil {
		return fmt.Errorf("apksim spare: no free port: %w", err)
	}
	name := a.instance + apksimSpareSuffix
	killApksimEngine(name)
	if err := os.RemoveAll(filepath.Join(apksim.RunDir(), name)); err != nil {
		return fmt.Errorf("apksim spare: %w", err)
	}
	args = withInstance(args, port, name)
	adbd := exec.Command(args[0], args[1:]...)
	adbd.Env = append(os.Environ(), "ANDROID_CLI_APKSIM=1")
	var adbdOut bytes.Buffer
	adbd.Stdout, adbd.Stderr = &adbdOut, &adbdOut
	if err := adbd.Start(); err != nil {
		return fmt.Errorf("apksim spare: start the instance: %w", err)
	}
	go func() { _ = adbd.Wait() }()

	sp := &apksimSpare{adbPath: d.adbPath, timeout: timeout, adbd: adbd, adbdPort: port, created: name}
	d.apksimSpare = sp
	serial := fmt.Sprintf("127.0.0.1:%d", port)
	peer := &AndroidDevice{serial: serial, adbPath: d.adbPath}
	up := false
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		_ = exec.Command(d.adbPath, "connect", serial).Run()
		if apksim.IsApksim(peer) {
			up = true
			break
		}
	}
	if !up {
		d.StopApksimSpare()
		return fmt.Errorf("apksim spare: instance %s did not come up within %v", name, timeout)
	}
	install := append([]string{"install-multiple", "-r", "-g"}, apks...)
	if len(apks) == 1 {
		install = []string{"install", "-r", "-g", apks[0]}
	}
	if _, err := peer.adbRun(adbTransferTimeout, install...); err != nil {
		d.StopApksimSpare()
		return fmt.Errorf("apksim spare: install %s: %w", appID, err)
	}
	if err := peer.Install(agentAPK); err != nil {
		d.StopApksimSpare()
		return fmt.Errorf("apksim spare: install the agent: %w", err)
	}
	agent := &apksimAgent{instance: name, serial: serial, adbPath: d.adbPath}
	if err := agent.start(timeout); err != nil {
		d.StopApksimSpare()
		return fmt.Errorf("apksim spare: %w", err)
	}
	sp.mu.Lock()
	sp.agent = agent
	sp.mu.Unlock()
	return nil
}

// StopApksimSpare ends the spare instance this runner started, whichever of
// the two instances the device drives by now, and removes its data.
func (d *AndroidDevice) StopApksimSpare() {
	sp := d.apksimSpare
	if sp == nil {
		return
	}
	d.apksimSpare = nil
	sp.mu.Lock()
	ready := sp.ready
	sp.mu.Unlock()
	if ready != nil {
		select {
		case <-ready:
		case <-time.After(10 * time.Second):
		}
	}
	killApksimEngine(sp.created)
	if sp.adbd != nil && sp.adbd.Process != nil {
		// The Android CLI starts apksim's adbd as a child; end both.
		_ = exec.Command("pkill", "-9", "-f", fmt.Sprintf("adbd --port %d ", sp.adbdPort)).Run()
		_ = sp.adbd.Process.Kill()
	}
	_ = exec.Command(sp.adbPath, "disconnect", fmt.Sprintf("127.0.0.1:%d", sp.adbdPort)).Run()
	if err := os.RemoveAll(filepath.Join(apksim.RunDir(), sp.created)); err != nil {
		logger.Warn("apksim spare: remove %s: %v", sp.created, err)
	}
}
