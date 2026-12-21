package cli

import (
	"fmt"
	"strings"
)

// parseLaunchEnv reads the --launch-env values, each NAME=value. The value is
// taken as it is, commas and further = signs included.
func parseLaunchEnv(values []string) (map[string]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	env := make(map[string]string, len(values))
	for _, v := range values {
		name, value, ok := strings.Cut(v, "=")
		if !ok || name == "" {
			return nil, fmt.Errorf("--launch-env %q: want NAME=value", v)
		}
		env[name] = value
	}
	return env, nil
}
