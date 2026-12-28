// Package apksim talks to apksim (`android apksim` in the Android CLI), which
// runs an Android app natively on the host instead of in an emulator. Its adbd
// only supports a subset of shell commands, so UI automation goes through the
// per-instance control socket instead.
package apksim

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// PropKey is the system property that apksim sets to "1". The tool still uses
// its former name, droidsim, in its properties.
const PropKey = "ro.droidsim"

// ErrNotRunning is returned when the instance's control socket is missing:
// it only exists while an app runs.
var ErrNotRunning = errors.New("apksim: no app running (control socket missing)")

// Shell runs one adb shell command on a device.
type Shell interface {
	Shell(cmd string) (string, error)
}

// IsApksim reports whether the device behind sh is an apksim instance.
func IsApksim(sh Shell) bool {
	out, err := sh.Shell("getprop " + PropKey)
	return err == nil && strings.TrimSpace(out) == "1"
}

// Display is the parsed `display` reply.
type Display struct {
	Width      int `json:"width"`
	Height     int `json:"height"`
	DensityDpi int `json:"densityDpi"`
	Rotation   int `json:"rotation"`
}

// DefaultCmdTimeout bounds one control-socket command.
const DefaultCmdTimeout = 15 * time.Second

const dialTimeout = 2 * time.Second

// Client talks to one instance's control socket.
type Client struct {
	instance string
	// SocketPath is the control socket; derived from the instance name.
	SocketPath string
}

// NewClient returns a client for the named instance.
func NewClient(instance string) *Client {
	return &Client{instance: instance, SocketPath: filepath.Join(RunDir(), instance, "control.sock")}
}

// Instance returns the instance name the client was created for.
func (c *Client) Instance() string { return c.instance }

// RunDir is the root of the per-instance directories, ~/.apksim/run unless
// $APKSIM_RUN_DIR overrides it. An instance's control socket is
// <RunDir>/<instance>/control.sock.
func RunDir() string {
	if v := strings.TrimSpace(os.Getenv("APKSIM_RUN_DIR")); v != "" {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = os.Getenv("HOME")
	}
	return filepath.Join(home, ".apksim", "run")
}

// SocketExists reports whether the control socket file exists (no round trip).
func (c *Client) SocketExists() bool {
	_, err := os.Stat(c.SocketPath)
	return err == nil
}

// Cmd sends one command line and returns the payload.
func (c *Client) Cmd(ctx context.Context, line string) ([]byte, error) {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, DefaultCmdTimeout)
		defer cancel()
	}
	if _, err := os.Stat(c.SocketPath); err != nil {
		return nil, ErrNotRunning
	}
	dialer := net.Dialer{Timeout: dialTimeout}
	conn, err := dialer.DialContext(ctx, "unix", c.SocketPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ECONNREFUSED) {
			return nil, ErrNotRunning
		}
		return nil, fmt.Errorf("apksim: dial %s: %w", c.SocketPath, err)
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	if _, err := io.WriteString(conn, strings.TrimRight(line, "\n")+"\n"); err != nil {
		return nil, fmt.Errorf("apksim: write %q: %w", firstWord(line), err)
	}
	if uc, ok := conn.(*net.UnixConn); ok {
		_ = uc.CloseWrite()
	}
	payload, err := readReply(bufio.NewReader(conn))
	if err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("apksim: %s: %w", firstWord(line), ctx.Err())
		}
		return nil, fmt.Errorf("apksim: %s: %w", firstWord(line), err)
	}
	return payload, nil
}

// maxReplyLen caps the length an OK reply may announce, so a corrupt header
// cannot make the client allocate gigabytes.
const maxReplyLen = 64 << 20

// readReply parses `OK <len>\n<payload>` or `ERR <msg>\n`.
func readReply(r *bufio.Reader) ([]byte, error) {
	head, err := r.ReadString('\n')
	if err != nil && head == "" {
		return nil, fmt.Errorf("empty reply: %w", err)
	}
	head = strings.TrimRight(head, "\r\n")
	switch {
	case strings.HasPrefix(head, "ERR"):
		msg := strings.TrimSpace(strings.TrimPrefix(head, "ERR"))
		if rest, _ := io.ReadAll(r); len(rest) > 0 {
			msg = strings.TrimSpace(msg + " " + string(rest))
		}
		return nil, errors.New(msg)
	case strings.HasPrefix(head, "OK"):
		n, convErr := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(head, "OK")))
		if convErr != nil || n < 0 {
			// No length: take everything that follows.
			return io.ReadAll(r)
		}
		if n > maxReplyLen {
			return nil, fmt.Errorf("reply length %d exceeds %d bytes", n, maxReplyLen)
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, fmt.Errorf("short reply (%d bytes expected): %w", n, err)
		}
		return buf, nil
	default:
		return nil, fmt.Errorf("unexpected reply %q", truncate(head, 80))
	}
}

func firstWord(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, " \t"); i > 0 {
		return s[:i]
	}
	return s
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// DumpViews returns the view hierarchy of the running app.
func (c *Client) DumpViews(ctx context.Context) (*ViewDump, error) {
	data, err := c.Cmd(ctx, "dump-views")
	if err != nil {
		return nil, err
	}
	return ParseViewDump(data)
}

// Screenshot returns a PNG of the screen.
func (c *Client) Screenshot(ctx context.Context) ([]byte, error) {
	data, err := c.Cmd(ctx, "screenshot")
	if err != nil {
		return nil, err
	}
	if !bytes.HasPrefix(data, []byte("\x89PNG")) {
		return nil, fmt.Errorf("apksim: screenshot: not a PNG (%d bytes)", len(data))
	}
	return data, nil
}

// Display returns the screen geometry.
func (c *Client) Display(ctx context.Context) (*Display, error) {
	data, err := c.Cmd(ctx, "display")
	if err != nil {
		return nil, err
	}
	var d Display
	if err := json.Unmarshal(data, &d); err != nil {
		return nil, fmt.Errorf("apksim: display: %w", err)
	}
	return &d, nil
}

// Text types text into the focused field (IME commitText).
func (c *Client) Text(ctx context.Context, s string) error {
	q, err := json.Marshal(s)
	if err != nil {
		return err
	}
	_, err = c.Cmd(ctx, "input text "+string(q))
	return err
}

// Rotate sets the screen rotation in degrees (0, 90, 180, 270).
func (c *Client) Rotate(ctx context.Context, deg int) error {
	switch deg {
	case 0, 90, 180, 270:
	default:
		return fmt.Errorf("apksim: rotate: %d is not 0, 90, 180 or 270", deg)
	}
	_, err := c.Cmd(ctx, fmt.Sprintf("rotate %d", deg))
	return err
}

// unknownAppGrace is how long ForceStop waits for an app of unknown package.
const unknownAppGrace = time.Second

// ForceStop stops the app with the given package ("" stops whichever runs) and
// waits until it exited. Nothing running, or another app, is success.
func (c *Client) ForceStop(ctx context.Context, pkg string) error {
	running, known := c.running(ctx, pkg)
	if !running {
		return nil
	}
	line := "quit"
	if pkg != "" {
		line = "am force-stop " + pkg
	}
	if _, err := c.Cmd(ctx, line); err != nil && !errors.Is(err, ErrNotRunning) {
		return err
	}
	if known {
		return c.waitGone(ctx)
	}
	// An app without a window may be another one. The socket accepts a
	// force-stop for any package, so an app that stays up is not pkg.
	gctx, cancel := context.WithTimeout(ctx, unknownAppGrace)
	defer cancel()
	if err := c.waitGone(gctx); err != nil && ctx.Err() != nil {
		return err
	}
	return nil
}

// waitGone waits until the control socket is gone, or stale (left behind by a
// hard crash, so connecting is refused).
func (c *Client) waitGone(ctx context.Context) error {
	for c.alive(ctx) {
		select {
		case <-ctx.Done():
			return fmt.Errorf("apksim: app still running: %w", ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
	return nil
}

// alive reports whether the socket exists and accepts a connection. Errors
// other than "not running" count as alive: the app may just be busy.
func (c *Client) alive(ctx context.Context) bool {
	if !c.SocketExists() {
		return false
	}
	pctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	_, err := c.Cmd(pctx, "ping")
	return !errors.Is(err, ErrNotRunning)
}

// RunningPackages returns the packages of the app's windows (one app runs per
// instance; an app with no window open yields none). Nothing running, or a
// stale socket, returns nil and ErrNotRunning.
func (c *Client) RunningPackages(ctx context.Context) ([]string, error) {
	data, err := c.Cmd(ctx, "windows")
	if err != nil {
		return nil, err
	}
	var w struct {
		Windows []struct {
			Title    string `json:"title"`
			Activity string `json:"activity"`
		} `json:"windows"`
	}
	if err := json.Unmarshal(data, &w); err != nil {
		return nil, fmt.Errorf("apksim: windows: %w", err)
	}
	var out []string
	seen := map[string]bool{}
	for _, win := range w.Windows {
		name := win.Activity
		if name == "" {
			name = win.Title
		}
		i := strings.Index(name, "/")
		if i <= 0 || seen[name[:i]] {
			continue
		}
		seen[name[:i]] = true
		out = append(out, name[:i])
	}
	return out, nil
}

// IsRunning reports whether pkg runs on the instance. When the app runs but
// shows no window its package is unknown, and any pkg counts as running.
func (c *Client) IsRunning(ctx context.Context, pkg string) bool {
	running, _ := c.running(ctx, pkg)
	return running
}

// running reports whether pkg ("" for any app) runs. known is false when an app
// runs but shows no window, so it may be another one.
func (c *Client) running(ctx context.Context, pkg string) (running, known bool) {
	if !c.SocketExists() {
		return false, true
	}
	pkgs, err := c.RunningPackages(ctx)
	if errors.Is(err, ErrNotRunning) {
		return false, true
	}
	if err != nil || pkg == "" { // an app that does not answer may be pkg
		return true, true
	}
	if len(pkgs) == 0 {
		return true, false
	}
	return slices.Contains(pkgs, pkg), true
}

// SetLocation sets the fake LocationManager fix.
func (c *Client) SetLocation(ctx context.Context, lat, lon float64) error {
	_, err := c.Cmd(ctx, "location set "+strconv.FormatFloat(lat, 'f', -1, 64)+" "+strconv.FormatFloat(lon, 'f', -1, 64))
	return err
}

// Night switches dark mode on or off.
func (c *Client) Night(ctx context.Context, on bool) error {
	arg := "no"
	if on {
		arg = "yes"
	}
	_, err := c.Cmd(ctx, "night "+arg)
	return err
}
