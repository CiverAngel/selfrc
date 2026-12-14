//go:build !android && !ios

package core

// Desktop systems find the default route themselves (tests, go vet).
func setDefaultRoute(string) {}
