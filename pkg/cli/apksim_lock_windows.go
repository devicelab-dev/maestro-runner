//go:build windows

package cli

// lockInstance is a no-op on Windows: apksim does not run there.
func lockInstance(string) (release func(), err error) { return func() {}, nil }
