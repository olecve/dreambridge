package main

import (
	"os"
	"os/exec"
	"runtime"
)

// openFolder shows a folder in Finder, Explorer or the Linux file manager,
// creating it first if needed.
func openFolder(path string) error {
	if err := os.MkdirAll(path, 0o755); err != nil {
		return err
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", path)
	case "windows":
		cmd = exec.Command("explorer", path)
	default:
		cmd = exec.Command("xdg-open", path)
	}
	// Explorer returns exit code 1 even on success, so only start errors count.
	if err := cmd.Start(); err != nil {
		return err
	}
	// Reap the launcher when it exits, so no finished process is left behind.
	go func() { _ = cmd.Wait() }()
	return nil
}
