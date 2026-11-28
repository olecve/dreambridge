package tui

import "os"

// IsTerminal reports whether f is an interactive terminal (not a pipe or file).
func IsTerminal(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}
