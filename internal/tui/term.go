// Package tui is dreambridge's terminal interface: a setup menu that picks a
// model, and a live dashboard. It uses only ANSI escape codes, so it needs no
// third-party terminal library.
package tui

import "os"

// IsTerminal reports whether f is an interactive terminal (not a pipe or file).
func IsTerminal(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

// Supported reports whether the dashboard can draw on f: f must be a
// terminal that understands ANSI escape codes.
func Supported(f *os.File) bool {
	return IsTerminal(f) && os.Getenv("TERM") != "dumb" && enableANSI(f)
}
