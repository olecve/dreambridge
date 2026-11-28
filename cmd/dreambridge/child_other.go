//go:build !windows && !linux

package main

import "os/exec"

// macOS has no way to tie a child's life to its parent without cgo. A
// leftover sd-server is detected by its busy port when dreambridge starts
// another one (see freeSDURL).
func prepareChild(*exec.Cmd) {}

func ownChild(*exec.Cmd) (func(), error) { return func() {}, nil }
