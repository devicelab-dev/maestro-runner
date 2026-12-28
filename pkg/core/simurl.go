package core

import "fmt"

// SimulatorOpenURLMaxBytes is how much of a URL `simctl openurl` passes on.
// It keeps only that many bytes and still exits 0, so the app is opened with a
// cut link and nothing reports it.
const SimulatorOpenURLMaxBytes = 2047

// CheckSimulatorURL refuses a URL that `simctl openurl` would cut short.
func CheckSimulatorURL(url string) error {
	if n := len(url); n > SimulatorOpenURLMaxBytes {
		return fmt.Errorf("the link is %d bytes and a simulator opens at most %d (simctl openurl cuts the rest off without an error); shorten the link, or pass the data another way", n, SimulatorOpenURLMaxBytes)
	}
	return nil
}
