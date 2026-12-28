package core

import (
	"strings"
	"testing"
)

func TestCheckSimulatorURL(t *testing.T) {
	const prefix = "myapp://open?q="
	fits := prefix + strings.Repeat("a", SimulatorOpenURLMaxBytes-len(prefix))
	if err := CheckSimulatorURL(fits); err != nil {
		t.Errorf("%d bytes refused: %v", len(fits), err)
	}
	err := CheckSimulatorURL(fits + "a")
	if err == nil || !strings.Contains(err.Error(), "2048 bytes") || !strings.Contains(err.Error(), "2047") {
		t.Errorf("2048 bytes: got %v, want a refusal that gives both sizes", err)
	}
	// Bytes, not characters: é is two.
	if CheckSimulatorURL(prefix+strings.Repeat("é", 1020)) == nil {
		t.Error("2055 bytes in 1035 characters passed")
	}
}
