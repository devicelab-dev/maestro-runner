package apksim

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/devicelab-dev/maestro-runner/pkg/apksim"
	"github.com/devicelab-dev/maestro-runner/pkg/core"
)

// LaunchApp starts appID's launcher activity with `am start -W -n` and waits
// until its window is drawn. On an error the driver goes on to its shell
// launch, where Shell reports this error again (launchFailure).
func (c *Client) LaunchApp(appID string, arguments map[string]interface{}) error {
	err := c.launch(appID, arguments)
	c.mu.Lock()
	c.launchErr = err
	c.mu.Unlock()
	return err
}

// launchFailure is why the last LaunchApp failed.
func (c *Client) launchFailure() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.launchErr != nil {
		return c.launchErr
	}
	return errUnsupported("launching through the shell")
}

func (c *Client) launch(appID string, arguments map[string]interface{}) error {
	comp, err := c.launcher(appID)
	if err != nil {
		return err
	}
	if err := c.startActivity(comp, arguments); err != nil {
		// The cached launcher may be stale (the app was updated outside the
		// runner): resolve it again and retry once if it changed.
		c.forgetLauncher(appID)
		fresh, rerr := c.launcher(appID)
		if rerr != nil || fresh == comp {
			return err
		}
		if err := c.startActivity(fresh, arguments); err != nil {
			return err
		}
	}
	c.invalidate()
	return c.waitForApp(appID)
}

// reStartFailed matches the line `am start` reports a failure on: "Error: …",
// "Error type 3", "Exception occurred…" or "java.lang.SecurityException: …".
// Other lines name the component, which may itself contain "Error".
var reStartFailed = regexp.MustCompile(`(?m)^\s*(?:Error|Exception|(?:[\w$]+\.)+[\w$]*(?:Exception|Error))(?::|\s|$)`)

func (c *Client) startActivity(comp string, arguments map[string]interface{}) error {
	cmd := "am start -W -n " + comp + intentExtras(arguments)
	out, err := c.shell.Shell(cmd)
	if err != nil {
		return fmt.Errorf("apksim: %s: %w", cmd, err)
	}
	if reStartFailed.MatchString(out) {
		return fmt.Errorf("apksim: %s: %s", cmd, strings.TrimSpace(out))
	}
	return nil
}

// waitForApp waits until appID has a drawn window on the control socket.
func (c *Client) waitForApp(appID string) error {
	deadline := time.Now().Add(launchTimeout)
	var last error
	for {
		cx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		d, err := c.sock.DumpViews(cx)
		cancel()
		switch {
		case err != nil:
			last = err
		case d.WindowsDrawn() && hasAppWindow(d, appID):
			return nil
		default:
			last = errors.New("it has no drawn window")
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("apksim: %s did not start within %s: %w", appID, launchTimeout, last)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// hasAppWindow reports whether a window of appID is up: its title, or its
// name when it has no title ("pkg/Activity/ViewRootImpl@…"), starts with
// the package.
func hasAppWindow(d *apksim.ViewDump, appID string) bool {
	for _, w := range d.Windows {
		t := w.Title
		if t == "" {
			t = w.Name
		}
		if t == appID || strings.HasPrefix(t, appID+"/") {
			return true
		}
	}
	return false
}

// intentExtras renders launch arguments as am extras, as the uiautomator2
// driver's shell launch does, in a stable order.
func intentExtras(arguments map[string]interface{}) string {
	keys := make([]string, 0, len(arguments))
	for k := range arguments {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, key := range keys {
		k := core.ShellQuote(key)
		switch v := arguments[key].(type) {
		case string:
			fmt.Fprintf(&b, " --es %s %s", k, core.ShellQuote(v))
		case int:
			fmt.Fprintf(&b, " --ei %s %d", k, v)
		case int64:
			fmt.Fprintf(&b, " --ei %s %d", k, v)
		case float64:
			if v == float64(int(v)) {
				fmt.Fprintf(&b, " --ei %s %d", k, int(v))
			} else {
				fmt.Fprintf(&b, " --ef %s %f", k, v)
			}
		case bool:
			fmt.Fprintf(&b, " --ez %s %t", k, v)
		default:
			fmt.Fprintf(&b, " --es %s %s", k, core.ShellQuote(fmt.Sprintf("%v", v)))
		}
	}
	return b.String()
}

// launcher returns appID's launcher component ("pkg/cls"), cached per app.
// apksim's package manager does not resolve launcher intents, so it is read
// from the installed APK's manifest on the host.
func (c *Client) launcher(appID string) (string, error) {
	c.mu.Lock()
	comp, ok := c.launchers[appID]
	c.mu.Unlock()
	if ok {
		return comp, nil
	}
	out, err := c.shell.Shell("pm path " + appID)
	if err != nil {
		return "", fmt.Errorf("apksim: pm path %s: %w", appID, err)
	}
	var lastErr error = fmt.Errorf("%s is not installed", appID)
	for _, line := range strings.Split(out, "\n") {
		p := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "package:"))
		if !strings.HasSuffix(p, ".apk") {
			continue
		}
		comp, err := apksim.LauncherActivity(apksim.HostPath(c.sock.Instance(), p))
		if err != nil {
			lastErr = err
			continue
		}
		c.mu.Lock()
		c.launchers[appID] = comp
		c.mu.Unlock()
		return comp, nil
	}
	return "", fmt.Errorf("apksim: no launcher activity for %s: %w", appID, lastErr)
}

// forgetLauncher drops a cached launcher.
func (c *Client) forgetLauncher(appID string) {
	c.mu.Lock()
	delete(c.launchers, appID)
	c.mu.Unlock()
}
