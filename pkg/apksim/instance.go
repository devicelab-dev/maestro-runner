package apksim

import (
	"fmt"
	"os"
	"strings"
)

// instancePropKey is the system property that names the instance (under the
// tool's former name, as PropKey).
const instancePropKey = "ro.droidsim.instance"

// envInstance names the instance when the device does not report one. The
// device's own property wins, so with several devices (--parallel) each still
// drives its own instance.
const envInstance = "MAESTRO_APKSIM_INSTANCE"

// InstanceFor returns the instance name of the apksim device behind sh: the
// device's property, else $MAESTRO_APKSIM_INSTANCE. apksim reports none when
// its adbd was started without --instance; each app then has its own
// instance, so there is no single one to drive.
func InstanceFor(sh Shell) (string, error) {
	if out, err := sh.Shell("getprop " + instancePropKey); err == nil {
		if v := strings.TrimSpace(out); v != "" && !strings.ContainsAny(v, " /\n") {
			return v, nil
		}
	}
	if v := strings.TrimSpace(os.Getenv(envInstance)); v != "" {
		return v, nil
	}
	return "", fmt.Errorf("apksim: the device does not report its instance (getprop %s is empty)\n"+
		"Hint: start it with `ANDROID_CLI_APKSIM=1 android apksim -- adbd --instance NAME`, or set %s", instancePropKey, envInstance)
}
