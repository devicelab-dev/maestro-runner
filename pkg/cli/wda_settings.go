package cli

import (
	"fmt"
	"strconv"
	"strings"
)

// parseWDASettings reads the --wda-setting values, each name=value. A value
// that reads as true, false or a number is sent as one, since WebDriverAgent
// tells them from strings.
func parseWDASettings(values []string) (map[string]interface{}, error) {
	if len(values) == 0 {
		return nil, nil
	}
	settings := make(map[string]interface{}, len(values))
	for _, v := range values {
		name, value, ok := strings.Cut(v, "=")
		name = strings.TrimSpace(name)
		if !ok || name == "" {
			return nil, fmt.Errorf("--wda-setting %q: want name=value", v)
		}
		if name == "snapshotMaxDepth" {
			// The driver lowers and restores this one around every gesture.
			return nil, fmt.Errorf("--wda-setting snapshotMaxDepth: set MAESTRO_WDA_SNAPSHOT_MAX_DEPTH instead")
		}
		switch {
		case value == "true" || value == "false":
			settings[name] = value == "true"
		default:
			if n, err := strconv.Atoi(value); err == nil {
				settings[name] = n
			} else if f, err := strconv.ParseFloat(value, 64); err == nil {
				settings[name] = f
			} else {
				settings[name] = value
			}
		}
	}
	return settings, nil
}
