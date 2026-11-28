package sysstat

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadPowerLinux(t *testing.T) {
	dir := t.TempDir()
	old := powerSupplyDir
	powerSupplyDir = dir
	defer func() { powerSupplyDir = old }()
	write := func(supply, file, value string) {
		os.MkdirAll(filepath.Join(dir, supply), 0o755)
		os.WriteFile(filepath.Join(dir, supply, file), []byte(value+"\n"), 0o644)
	}
	if p := readPower(); p.Known {
		t.Fatalf("no supplies: %+v", p)
	}
	write("AC", "type", "Mains")
	write("AC", "online", "0")
	write("BAT0", "type", "Battery")
	write("BAT0", "capacity", "42")
	if p := readPower(); !p.Known || !p.OnBattery || p.Percent != 42 {
		t.Fatalf("on battery: %+v", p)
	}
	write("AC", "online", "1")
	if p := readPower(); !p.Known || p.OnBattery {
		t.Fatalf("on AC: %+v", p)
	}
}
