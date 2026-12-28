package devicelab

// On apksim the agent runs inside the app's process (see pkg/device,
// apksim_inproc.go). Ending the app ends the agent, and the client's reviver
// starts it again on the next read-only call. From inside the app the agent
// can also ask the app itself whether it is idle, which replaces the timed
// waits a driver outside the app needs.

import (
	"strings"
	"time"
)

// inApksimApp reports whether the agent runs inside the app's process on
// apksim.
func (d *Driver) inApksimApp() bool {
	if d.apksimKnown {
		return d.apksimIn
	}
	if d.device == nil {
		return false
	}
	p, ok := d.device.(interface{ ApksimInProcess() bool })
	d.apksimIn, d.apksimKnown = ok && p.ApksimInProcess(), true
	return d.apksimIn
}

// apksimRestart ends the app, and the agent with it, optionally clearing the
// app's data, then waits for the agent to answer again. handled is false off
// apksim.
func (d *Driver) apksimRestart(appID string, clear bool) (handled bool, err error) {
	if !d.inApksimApp() {
		return false, nil
	}
	r, ok := d.device.(interface {
		ApksimRestartApp(appID string, clear bool) error
	})
	if !ok {
		return false, nil
	}
	if err := r.ApksimRestartApp(appID, clear); err != nil {
		return true, err
	}
	for i := 0; i < 80; i++ {
		_, err = d.client.TreeHash() // read-only: revives the agent
		if err == nil || !isConnectionError(err) {
			return true, nil // the agent answered; there may be no screen yet
		}
		time.Sleep(250 * time.Millisecond)
	}
	return true, err
}

func isConnectionError(err error) bool {
	m := strings.ToLower(err.Error())
	for _, s := range []string{"connection", "restart", "reconnect", "closed", "eof"} {
		if strings.Contains(m, s) {
			return true
		}
	}
	return false
}

// apksimFast reports whether the agent can tell from inside the app when the
// screen is idle, so fixed quiet windows are not needed. The agent says no
// for apps that draw from their own threads (React Native, Flutter).
func (d *Driver) apksimFast() bool {
	if !d.inApksimApp() {
		return false
	}
	if !d.apksimFastKnown {
		if t, ok := d.client.(interface{ TrustedIdle() bool }); ok {
			d.apksimFastValue = t.TrustedIdle()
		}
		d.apksimFastKnown = true
	}
	return d.apksimFastValue
}

// ApksimSettle waits for the app's own idle signal; false when that signal
// is not available, and the caller keeps its fixed wait.
func (d *Driver) ApksimSettle() bool {
	if !d.apksimFast() {
		return false
	}
	d.settleFor(1000, 0, "repeat")
	return true
}
