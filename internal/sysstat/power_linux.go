package sysstat

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// powerSupplyDir is /sys/class/power_supply; tests replace it.
var powerSupplyDir = "/sys/class/power_supply"

func readPower() Power {
	p := Power{Percent: -1}
	supplies, _ := filepath.Glob(filepath.Join(powerSupplyDir, "*"))
	mains, mainsOnline, battery := false, false, false
	for _, s := range supplies {
		typ := readTrim(filepath.Join(s, "type"))
		switch typ {
		case "Mains", "USB", "USB_C", "USB_PD":
			if readTrim(filepath.Join(s, "online")) != "" {
				mains = true
				if readTrim(filepath.Join(s, "online")) == "1" {
					mainsOnline = true
				}
			}
		case "Battery":
			battery = true
			if n, err := strconv.Atoi(readTrim(filepath.Join(s, "capacity"))); err == nil {
				p.Percent = n
			}
		}
	}
	if !battery || !mains {
		return Power{Percent: -1} // a desktop, or nothing to tell
	}
	p.Known, p.OnBattery = true, !mainsOnline
	return p
}

func readTrim(path string) string {
	b, _ := os.ReadFile(path)
	return strings.TrimSpace(string(b))
}
