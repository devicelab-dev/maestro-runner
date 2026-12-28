package apksim

import (
	"errors"

	"github.com/devicelab-dev/maestro-runner/pkg/apksim"
	"github.com/devicelab-dev/maestro-runner/pkg/core"
	uia2driver "github.com/devicelab-dev/maestro-runner/pkg/driver/uiautomator2"
)

// Driver is the uiautomator2 Driver running on apksim.
type Driver struct {
	*uia2driver.Driver
}

// New returns a driver whose client is the control socket of sock's instance
// and whose shell is the apksim shim over raw, the device's adb shell.
func New(sock *apksim.Client, raw apksim.Shell, info *core.PlatformInfo) *Driver {
	client := NewClient(sock, raw)
	return &Driver{Driver: uia2driver.New(client, info, NewShell(raw, client))}
}

// DriverName is the driver's name in reports.
func (d *Driver) DriverName() string { return "apksim" }

// StartScreenRecording implements core.ScreenRecorder: apksim has no
// screenrecord, so the flow runs without a recording.
func (d *Driver) StartScreenRecording() error {
	return errors.New("the apksim driver does not support screen recording")
}
